// Package speedtesttest is a made up Speedtest Tracker for tests and demos.
package speedtesttest

import (
	"encoding/json"
	"net/http"
	"slices"
	"sync"
	"time"
)

// Token is the only token the server accepts.
const Token = "fake-token"

// Private is in every result and must never leave the agent.
const Private = "private-value"

// Server serves the results given to it, newest first.
type Server struct {
	mu      sync.Mutex
	results []map[string]any
}

// New returns a server with a test every six hours, the newest an hour ago, and
// one failed test in the history.
func New() *Server {
	s := &Server{}
	now := time.Now().UTC().Truncate(time.Second)
	for i := 1; i <= 25; i++ {
		at := now.Add(-time.Duration(25-i)*6*time.Hour - time.Hour)
		if i == 20 {
			s.Add(Failed(i, at))
			continue
		}
		s.Add(Completed(i, at, float64(900+i%7*10)*1e6, float64(90+i%5)*1e6, 8+float64(i%4)))
	}
	return s
}

// Completed is a successful result; the speeds are in bits per second.
func Completed(id int, at time.Time, download, upload, ping float64) map[string]any {
	return map[string]any{
		"id": id, "ping": ping,
		"download": download / 8, "upload": upload / 8,
		"download_bits": download, "upload_bits": upload,
		"healthy": nil, "status": "completed", "scheduled": true,
		"created_at": at.UTC().Format(time.DateTime),
		"data": map[string]any{
			"timestamp":  at.UTC().Format(time.RFC3339),
			"ping":       map[string]any{"jitter": 1.5, "latency": ping},
			"packetLoss": 0,
			"isp":        "Example ISP",
			"server":     map[string]any{"name": "Example Net", "location": "Springfield", "host": Private, "ip": Private},
			"interface":  map[string]any{"externalIp": Private, "macAddr": Private, "internalIp": Private, "name": Private},
			"result":     map[string]any{"url": Private},
		},
	}
}

// Failed is a test that did not complete.
func Failed(id int, at time.Time) map[string]any {
	return map[string]any{
		"id": id, "ping": nil, "download": nil, "upload": nil, "healthy": nil,
		"status": "failed", "scheduled": true, "created_at": at.UTC().Format(time.DateTime),
		"data": map[string]any{"level": "error", "message": Private},
	}
}

// Add appends a newer result.
func (s *Server) Add(result map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.results = append(s.results, result)
}

// Reset drops every result.
func (s *Server) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.results = nil
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Header.Get("Authorization") != "Bearer "+Token {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodGet || r.URL.Path != "/api/v1/results" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	page := slices.Clone(s.results)
	slices.Reverse(page)
	if len(page) > 25 {
		page = page[:25]
	}
	if page == nil {
		page = []map[string]any{}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"data": page, "meta": map[string]any{"total": len(s.results)}})
}
