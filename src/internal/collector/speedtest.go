package collector

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"slices"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/patrolon/patrolon-protocol/domain"

	"github.com/patrolon/patrolon-agent-speedtest/src/internal/buffer"
	"github.com/patrolon/patrolon-agent-speedtest/src/internal/config"
	"github.com/patrolon/patrolon-agent-speedtest/src/internal/speedtest"
)

// pollBudget is well under the time Run gives a collection, so that a silent
// Speedtest Tracker is still reported as down.
const pollBudget = 15 * time.Second

// Longest ISP or server text sent to Core.
const maxText = 200

// Without two results there is no interval to learn, so a daily test is
// assumed; learned limits are never shorter than minStale.
const (
	unknownStale = 25 * time.Hour
	minStale     = 2 * time.Hour
)

// Speedtest reads the results. While they cannot be read the last known
// resource is kept, as Core removes whatever a snapshot leaves out.
type Speedtest struct {
	Config config.Speedtest
	// HostName overrides the host name of the API URL.
	HostName string
	// CachePath keeps the last resource and the newest sampled result across
	// restarts.
	CachePath string
	Log       *slog.Logger
	// Now is time.Now unless a test sets it.
	Now func() time.Time
	// Budget is the longest one poll may take; 15 seconds when zero.
	Budget time.Duration

	client *speedtest.Client
	loaded bool
	last   state
	saved  []byte
}

type state struct {
	Resource *domain.Resource `json:"resource,omitempty"`
	// SampleID and SampleAt mark the newest result sent as a metric sample.
	SampleID int64     `json:"sampleId"`
	SampleAt time.Time `json:"sampleAt"`
}

// Name implements Collector.
func (*Speedtest) Name() string { return "speedtest" }

// Host is the name of the monitored Speedtest Tracker.
func (s *Speedtest) Host() string { return cmp.Or(s.HostName, s.Config.URL.Hostname()) }

// Close drops the connections.
func (s *Speedtest) Close() {
	if s.client != nil {
		s.client.Close()
	}
}

func (s *Speedtest) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Collect implements Collector. An unreadable Speedtest Tracker is part of the
// result, not an error.
func (s *Speedtest) Collect(ctx context.Context) (Batch, error) {
	s.load()
	if s.client == nil {
		s.client = speedtest.New(s.Config)
	}
	pollCtx, cancel := context.WithTimeout(ctx, cmp.Or(s.Budget, pollBudget))
	defer cancel()
	results, err := s.client.Results(pollCtx)
	// Only a shutdown, or a caller that gave up, leaves nothing to report.
	if ctx.Err() != nil {
		return Batch{}, ctx.Err()
	}

	status := domain.StatusHealthy
	var samples []domain.MetricSample
	if err != nil {
		status = domain.StatusDown
		s.Log.Warn("Speedtest Tracker read failed", "error", err)
	} else {
		final := finished(results)
		s.update(final)
		samples = s.samples(final)
		s.Log.Debug("Speedtest Tracker read", "results", len(results), "new", len(samples))
	}

	resources := []domain.Resource{{
		Kind: domain.KindSystem, ExternalID: domain.SystemExternalID,
		Name: s.Host(), Status: status, Attributes: map[string]string{},
	}}
	if s.last.Resource != nil {
		resources = append(resources, *s.last.Resource)
	}
	s.save()
	return Batch{Resources: resources, Samples: samples}, nil
}

// finished keeps the results with an outcome and a time, newest first.
func finished(results []speedtest.Result) []speedtest.Result {
	out := slices.DeleteFunc(slices.Clone(results), func(r speedtest.Result) bool { return r.Pending() || r.At.IsZero() })
	slices.SortStableFunc(out, func(a, b speedtest.Result) int {
		return cmp.Or(b.At.Compare(a.At), cmp.Compare(b.ID, a.ID))
	})
	return out
}

// update rebuilds the speedtest resource. With no result at all, what is known
// stays.
func (s *Speedtest) update(final []speedtest.Result) {
	if len(final) == 0 {
		if s.last.Resource == nil {
			s.last.Resource = resource(domain.StatusUnknown, map[string]string{})
		}
		return
	}
	latest := final[0]

	// The values are those of the newest successful test.
	attrs := map[string]string{}
	if i := slices.IndexFunc(final, func(r speedtest.Result) bool { return r.Status == speedtest.StatusCompleted }); i >= 0 {
		attrs = values(final[i])
	} else if s.last.Resource != nil {
		attrs = maps.Clone(s.last.Resource.Attributes)
		delete(attrs, domain.SpeedtestReason)
	}
	attrs[domain.SpeedtestTestedAt] = latest.At.Format(time.RFC3339)

	status, reason := domain.StatusHealthy, ""
	switch {
	case latest.Status != speedtest.StatusCompleted:
		status, reason = domain.StatusDown, domain.SpeedtestReasonFailed
	case s.now().Sub(latest.At) > s.staleAfter(final):
		status, reason = domain.StatusDegraded, domain.SpeedtestReasonStale
	case s.slow(latest):
		status, reason = domain.StatusDegraded, domain.SpeedtestReasonSlow
	}
	if reason != "" {
		attrs[domain.SpeedtestReason] = reason
	}
	s.last.Resource = resource(status, attrs)
}

func resource(status domain.Status, attrs map[string]string) *domain.Resource {
	return &domain.Resource{
		Kind: domain.KindSpeedtest, ExternalID: domain.SpeedtestExternalID,
		Name: "Speedtest", Status: status, Attributes: attrs,
	}
}

func values(r speedtest.Result) map[string]string {
	out := map[string]string{}
	number := func(key string, v *float64) {
		if v != nil {
			out[key] = strconv.FormatFloat(*v, 'f', -1, 64)
		}
	}
	number(domain.SpeedtestDownloadBps, r.DownloadBps)
	number(domain.SpeedtestUploadBps, r.UploadBps)
	number(domain.SpeedtestLatencyMs, r.LatencyMs)
	number(domain.SpeedtestJitterMs, r.JitterMs)
	number(domain.SpeedtestPacketLoss, r.PacketLoss)
	for key, v := range map[string]string{
		domain.SpeedtestISP:            r.ISP,
		domain.SpeedtestServerName:     r.ServerName,
		domain.SpeedtestServerLocation: r.ServerLocation,
	} {
		if v != "" {
			out[key] = clip(v, maxText)
		}
	}
	return out
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// slow reports a test that Speedtest Tracker, or a local threshold, rejects.
func (s *Speedtest) slow(r speedtest.Result) bool {
	below := func(v *float64, mbps float64) bool { return mbps > 0 && v != nil && *v < mbps*1e6 }
	return r.Healthy != nil && !*r.Healthy ||
		below(r.DownloadBps, s.Config.MinDownloadMbps) ||
		below(r.UploadBps, s.Config.MinUploadMbps) ||
		s.Config.MaxPingMs > 0 && r.LatencyMs != nil && *r.LatencyMs > s.Config.MaxPingMs
}

// staleAfter is the configured limit, or twice the median interval between the
// results plus an hour. final is sorted newest first.
func (s *Speedtest) staleAfter(final []speedtest.Result) time.Duration {
	if s.Config.StaleAfter > 0 {
		return s.Config.StaleAfter
	}
	if len(final) < 2 {
		return unknownStale
	}
	gaps := make([]time.Duration, len(final)-1)
	for i := range gaps {
		gaps[i] = final[i].At.Sub(final[i+1].At)
	}
	slices.Sort(gaps)
	median := (gaps[(len(gaps)-1)/2] + gaps[len(gaps)/2]) / 2
	return max(2*median+time.Hour, minStale)
}

// samples returns one sample, dated with the test, for every successful result
// not sent before. A later time with a lower id means the tracker started over.
func (s *Speedtest) samples(final []speedtest.Result) []domain.MetricSample {
	var out []domain.MetricSample
	id, at := s.last.SampleID, s.last.SampleAt
	for _, r := range slices.Backward(final) {
		if r.Status != speedtest.StatusCompleted || (r.ID <= s.last.SampleID && !r.At.After(s.last.SampleAt)) {
			continue
		}
		id, at = r.ID, r.At
		m := map[string]float64{}
		for key, v := range map[string]*float64{
			domain.MetricDownloadBitsPerSec: r.DownloadBps,
			domain.MetricUploadBitsPerSec:   r.UploadBps,
			domain.MetricLatencyMs:          r.LatencyMs,
			domain.MetricJitterMs:           r.JitterMs,
			domain.MetricPacketLossPercent:  r.PacketLoss,
		} {
			if v != nil {
				m[key] = *v
			}
		}
		if len(m) > 0 {
			out = append(out, domain.MetricSample{EntityID: domain.SpeedtestExternalID, At: r.At, Values: m})
		}
	}
	s.last.SampleID, s.last.SampleAt = id, at
	return out
}

func (s *Speedtest) load() {
	if s.loaded {
		return
	}
	s.loaded = true
	if s.CachePath == "" {
		return
	}
	data, err := os.ReadFile(s.CachePath)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err == nil {
		err = json.Unmarshal(data, &s.last)
	}
	if err != nil {
		s.Log.Warn("last inventory is unreadable", "error", err)
		s.last = state{}
		return
	}
	s.saved = data
}

func (s *Speedtest) save() {
	if s.CachePath == "" {
		return
	}
	data, err := json.Marshal(s.last)
	if err == nil && !bytes.Equal(data, s.saved) {
		if err = buffer.WriteFile(s.CachePath, data); err == nil {
			s.saved = data
		}
	}
	if err != nil {
		s.Log.Error("save last inventory", "error", err)
	}
}
