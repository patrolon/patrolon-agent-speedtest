package collector

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/patrolon/patrolon-protocol/domain"

	"github.com/patrolon/patrolon-agent-speedtest/src/internal/config"
	"github.com/patrolon/patrolon-agent-speedtest/src/internal/speedtest/speedtesttest"
)

var start = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

func newCollector(t *testing.T, h http.Handler, clock *time.Time) *Speedtest {
	t.Helper()
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	u, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	c := &Speedtest{
		Config:    config.Speedtest{URL: u, Token: speedtesttest.Token},
		HostName:  "home",
		CachePath: filepath.Join(t.TempDir(), "inventory.json"),
		Log:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now:       func() time.Time { return *clock },
	}
	t.Cleanup(c.Close)
	return c
}

func collectOnce(t *testing.T, c *Speedtest) (system, test domain.Resource, samples []domain.MetricSample) {
	t.Helper()
	b, err := c.Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), speedtesttest.Private) {
		t.Errorf("private value sent: %s", data)
	}
	if len(b.Resources) > 1 {
		test = b.Resources[1]
	}
	return b.Resources[0], test, b.Samples
}

// source has a test every six hours, the newest at start.
func source() *speedtesttest.Server {
	s := speedtesttest.New()
	s.Reset()
	for i := 1; i <= 3; i++ {
		s.Add(speedtesttest.Completed(i, start.Add(time.Duration(i-3)*6*time.Hour), 500e6, 50e6, 10))
	}
	return s
}

func TestStatusAndSamples(t *testing.T) {
	s := source()
	clock := start.Add(time.Minute)
	c := newCollector(t, s, &clock)

	system, test, samples := collectOnce(t, c)
	if system.Status != domain.StatusHealthy || system.Name != "home" {
		t.Errorf("system %+v", system)
	}
	a := test.Attributes
	if test.Status != domain.StatusHealthy || test.ExternalID != "speedtest" || test.Name != "Speedtest" ||
		a["downloadBitsPerSec"] != "500000000" || a["uploadBitsPerSec"] != "50000000" || a["latencyMs"] != "10" ||
		a["jitterMs"] != "1.5" || a["packetLossPercent"] != "0" || a["isp"] != "Example ISP" ||
		a["serverName"] != "Example Net" || a["serverLocation"] != "Springfield" ||
		a["testedAt"] != "2026-03-01T12:00:00Z" || a["reason"] != "" {
		t.Errorf("speedtest %+v", test)
	}
	if len(samples) != 3 || !samples[0].At.Equal(start.Add(-12*time.Hour)) || !samples[2].At.Equal(start) ||
		samples[0].EntityID != "speedtest" || samples[0].Values["downloadBitsPerSec"] != 500e6 {
		t.Errorf("history %+v", samples)
	}
	if _, _, again := collectOnce(t, c); len(again) != 0 {
		t.Errorf("sent twice %+v", again)
	}

	// The sent results are remembered across restarts.
	restarted := &Speedtest{Config: c.Config, CachePath: c.CachePath, Log: c.Log, Now: c.Now}
	defer restarted.Close()
	if _, _, again := collectOnce(t, restarted); len(again) != 0 {
		t.Errorf("sent again after restart %+v", again)
	}

	s.Add(speedtesttest.Failed(4, start.Add(time.Hour)))
	clock = start.Add(2 * time.Hour)
	system, test, samples = collectOnce(t, c)
	if system.Status != domain.StatusHealthy || test.Status != domain.StatusDown || test.Attributes["reason"] != "failed" ||
		test.Attributes["downloadBitsPerSec"] != "500000000" || test.Attributes["testedAt"] != "2026-03-01T13:00:00Z" || len(samples) != 0 {
		t.Errorf("failed %+v %v", test, samples)
	}
	// Failed and stale: failed wins.
	clock = start.Add(100 * time.Hour)
	if _, test, _ = collectOnce(t, c); test.Attributes["reason"] != "failed" {
		t.Errorf("priority %+v", test)
	}

	// Running tests have no outcome yet.
	s.Reset()
	s.Add(speedtesttest.Completed(5, start, 500e6, 50e6, 10))
	running := speedtesttest.Failed(6, start.Add(time.Hour))
	running["status"] = "running"
	s.Add(running)
	clock = start.Add(2 * time.Hour)
	if _, test, samples = collectOnce(t, c); test.Status != domain.StatusHealthy || len(samples) != 1 {
		t.Errorf("running %+v %v", test, samples)
	}

	// A new database starts the ids again.
	s.Reset()
	s.Add(speedtesttest.Completed(1, start.Add(3*time.Hour), 500e6, 50e6, 10))
	if _, _, samples = collectOnce(t, c); len(samples) != 1 {
		t.Errorf("after reset %v", samples)
	}
}

func TestSlow(t *testing.T) {
	for name, set := range map[string]func(*config.Speedtest, map[string]any){
		"tracker":  func(_ *config.Speedtest, r map[string]any) { r["healthy"] = false },
		"download": func(c *config.Speedtest, _ map[string]any) { c.MinDownloadMbps = 501 },
		"upload":   func(c *config.Speedtest, _ map[string]any) { c.MinUploadMbps = 51 },
		"ping":     func(c *config.Speedtest, _ map[string]any) { c.MaxPingMs = 9 },
	} {
		s := speedtesttest.New()
		s.Reset()
		r := speedtesttest.Completed(1, start, 500e6, 50e6, 10)
		clock := start
		c := newCollector(t, s, &clock)
		set(&c.Config, r)
		s.Add(r)
		if _, test, _ := collectOnce(t, c); test.Status != domain.StatusDegraded || test.Attributes["reason"] != "slow" {
			t.Errorf("%s: %+v", name, test)
		}
	}
}

func TestStale(t *testing.T) {
	clock := start.Add(13 * time.Hour)
	c := newCollector(t, source(), &clock)
	c.Config.MinDownloadMbps = 1000
	if _, test, _ := collectOnce(t, c); test.Attributes["reason"] != "slow" {
		t.Errorf("within twice six hours and one: %+v", test)
	}
	clock = clock.Add(time.Second)
	if _, test, _ := collectOnce(t, c); test.Status != domain.StatusDegraded || test.Attributes["reason"] != "stale" {
		t.Errorf("stale %+v", test)
	}
	c.Config.StaleAfter = 48 * time.Hour
	if _, test, _ := collectOnce(t, c); test.Attributes["reason"] != "slow" {
		t.Errorf("configured %+v", test)
	}
}

func TestNoResults(t *testing.T) {
	s := speedtesttest.New()
	s.Reset()
	clock := start
	system, test, samples := collectOnce(t, newCollector(t, s, &clock))
	if system.Status != domain.StatusHealthy || test.Status != domain.StatusUnknown || len(samples) != 0 {
		t.Errorf("%+v %+v", system, test)
	}
}

func TestUnreadableKeepsLastKnown(t *testing.T) {
	s := source()
	status := 0
	elsewhere := 0
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere++ }))
	defer other.Close()
	clock := start
	c := newCollector(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch status {
		case 0:
			s.ServeHTTP(w, r)
		case http.StatusFound:
			http.Redirect(w, r, other.URL, status)
		case http.StatusOK:
			_, _ = w.Write([]byte(`{"data":[],"x":"` + strings.Repeat("a", 5<<20) + `"}`))
		default:
			w.WriteHeader(status)
		}
	}), &clock)
	_, before, _ := collectOnce(t, c)
	for _, status = range []int{http.StatusFound, http.StatusOK, http.StatusUnauthorized, http.StatusInternalServerError} {
		system, test, samples := collectOnce(t, c)
		if system.Status != domain.StatusDown || test.Status != before.Status ||
			test.Attributes["testedAt"] != before.Attributes["testedAt"] || len(samples) != 0 {
			t.Errorf("%d: %+v %+v", status, system, test)
		}
	}
	if elsewhere != 0 {
		t.Error("redirect followed")
	}
}

func TestTLSIsVerified(t *testing.T) {
	s := httptest.NewTLSServer(speedtesttest.New())
	defer s.Close()
	u, err := url.Parse(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	c := &Speedtest{Config: config.Speedtest{URL: u, Token: speedtesttest.Token}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	defer c.Close()
	if system, test, _ := collectOnce(t, c); system.Status != domain.StatusDown || test.Kind != "" {
		t.Errorf("untrusted certificate accepted: %+v", test)
	}
}
