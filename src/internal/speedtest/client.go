// Package speedtest reads the API of Speedtest Tracker.
package speedtest

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/patrolon/patrolon-agent-speedtest/src/internal/config"
)

// A page of results is far smaller than this.
const maxBytes = 4 << 20

var errTooLarge = errors.New("response is too large")

// Client sends GET requests to the configured host and nothing else.
type Client struct {
	cfg  config.Speedtest
	http *http.Client
}

// New returns a client that verifies certificates and follows no redirects.
func New(cfg config.Speedtest) *Client {
	transport := &http.Transport{
		// No proxy: it would see the token of a plain HTTP endpoint.
		TLSClientConfig:   &tls.Config{MinVersion: tls.VersionTLS12},
		ForceAttemptHTTP2: true,
	}
	return &Client{cfg: cfg, http: &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// Close drops idle connections.
func (c *Client) Close() { c.http.CloseIdleConnections() }

// Result is one test. Only what is reported is decoded: addresses, interface,
// server host and result link are never read. A nil value was not measured.
type Result struct {
	ID      int64
	Status  string
	Healthy *bool
	// At is zero when the answer carries no usable time.
	At time.Time

	DownloadBps *float64 // bits per second
	UploadBps   *float64 // bits per second
	LatencyMs   *float64
	JitterMs    *float64
	PacketLoss  *float64 // percent

	ISP            string
	ServerName     string
	ServerLocation string
}

// StatusCompleted is the status of a successful test.
const StatusCompleted = "completed"

// Pending reports whether the test has no outcome to judge: it is still
// running, or it was not run at all.
func (r Result) Pending() bool {
	switch r.Status {
	case "waiting", "started", "running", "checking", "benchmarking", "skipped", "":
		return true
	}
	return false
}

type wireResult struct {
	ID           int64    `json:"id"`
	Ping         *float64 `json:"ping"`
	Download     *float64 `json:"download"` // bytes per second
	Upload       *float64 `json:"upload"`
	DownloadBits *float64 `json:"download_bits"`
	UploadBits   *float64 `json:"upload_bits"`
	Healthy      *bool    `json:"healthy"`
	Status       string   `json:"status"`
	CreatedAt    string   `json:"created_at"`
	// Data is free form: a failed test stores something else in it.
	Data json.RawMessage `json:"data"`
}

type wireData struct {
	Timestamp string `json:"timestamp"`
	Ping      struct {
		Jitter  *float64 `json:"jitter"`
		Latency *float64 `json:"latency"`
	} `json:"ping"`
	PacketLoss *float64 `json:"packetLoss"`
	ISP        any      `json:"isp"`
	Server     struct {
		Name     any `json:"name"`
		Location any `json:"location"`
	} `json:"server"`
}

// Results lists the newest results, the first page only.
func (c *Client) Results(ctx context.Context) ([]Result, error) {
	u := c.cfg.URL.JoinPath("api", "v1", "results")
	u.RawQuery = url.Values{"sort": {"-created_at"}}.Encode()
	data, err := c.get(ctx, u)
	if err != nil {
		return nil, err
	}
	var page struct {
		Data []wireResult `json:"data"`
	}
	if err := json.Unmarshal(data, &page); err != nil {
		return nil, fmt.Errorf("%s: %w", u.Path, err)
	}
	if page.Data == nil {
		return nil, fmt.Errorf("%s: no data in the answer", u.Path)
	}
	out := make([]Result, 0, len(page.Data))
	for _, w := range page.Data {
		out = append(out, w.result())
	}
	return out, nil
}

func (w wireResult) result() Result {
	var d wireData
	// What has an unexpected shape counts as not measured.
	_ = json.Unmarshal(w.Data, &d)
	text := func(v any) string { s, _ := v.(string); return s }
	r := Result{
		ID: w.ID, Status: w.Status, Healthy: w.Healthy,
		DownloadBps: bits(w.DownloadBits, w.Download),
		UploadBps:   bits(w.UploadBits, w.Upload),
		LatencyMs:   positive(w.Ping),
		JitterMs:    positive(d.Ping.Jitter),
		PacketLoss:  positive(d.PacketLoss),
		ISP:         text(d.ISP), ServerName: text(d.Server.Name), ServerLocation: text(d.Server.Location),
	}
	if r.LatencyMs == nil {
		r.LatencyMs = positive(d.Ping.Latency)
	}
	if at, err := time.Parse(time.RFC3339, d.Timestamp); err == nil {
		r.At = at.UTC()
	} else if at, err := time.ParseInLocation(time.DateTime, w.CreatedAt, time.UTC); err == nil {
		r.At = at
	} else if at, err := time.Parse(time.RFC3339, w.CreatedAt); err == nil {
		r.At = at.UTC()
	}
	return r
}

// positive drops negative values.
func positive(v *float64) *float64 {
	if v == nil || *v < 0 {
		return nil
	}
	return v
}

func bits(inBits, inBytes *float64) *float64 {
	if inBits == nil && inBytes != nil {
		v := *inBytes * 8
		inBits = &v
	}
	return positive(inBits)
}

func (c *Client) get(ctx context.Context, u *url.URL) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+string(c.cfg.Token))
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: status %d", u.Path, res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", u.Path, err)
	}
	if len(data) > maxBytes {
		return nil, fmt.Errorf("GET %s: %w", u.Path, errTooLarge)
	}
	return data, nil
}
