// Package config loads the agent configuration from the environment.
package config

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config is the local agent configuration.
type Config struct {
	Speedtest Speedtest

	CoreURL     *url.URL
	PairingCode string
	DataDir     string
	// HostName defaults to the host name of SPEEDTEST_URL.
	HostName          string
	BufferMaxBytes    int64
	LogLevel          slog.Level
	LogFormat         string
	HeartbeatInterval time.Duration
}

// Speedtest is how to reach and judge a Speedtest Tracker. TLS certificates are
// always verified.
type Speedtest struct {
	URL          *url.URL
	Token        Secret
	PollInterval time.Duration
	// The thresholds are off when zero.
	MinDownloadMbps float64
	MinUploadMbps   float64
	MaxPingMs       float64
	// StaleAfter is derived from the result history when zero.
	StaleAfter time.Duration
}

// Secret never prints itself.
type Secret string

func (Secret) String() string { return "[redacted]" }

// GoString keeps %#v from printing the value.
func (Secret) GoString() string { return "[redacted]" }

// LogValue keeps slog from printing the value.
func (Secret) LogValue() slog.Value { return slog.StringValue("[redacted]") }

// MarshalText keeps encoders from writing the value.
func (Secret) MarshalText() ([]byte, error) { return []byte("[redacted]"), nil }

const maxTokenFile = 4 << 10

func lookup(getenv func(string) string) func(string, string) string {
	return func(key, fallback string) string {
		if v := getenv(key); v != "" {
			return v
		}
		return fallback
	}
}

// Load reads the configuration using getenv, usually os.Getenv.
func Load(getenv func(string) string) (Config, error) {
	def := lookup(getenv)
	c := Config{
		PairingCode:       strings.ToUpper(strings.TrimSpace(getenv("PATROLON_PAIRING_CODE"))),
		DataDir:           def("PATROLON_DATA_DIR", "/var/lib/patrolon"),
		HostName:          getenv("PATROLON_HOST_NAME"),
		BufferMaxBytes:    32 << 20,
		LogFormat:         def("PATROLON_LOG_FORMAT", "json"),
		HeartbeatInterval: 15 * time.Second,
	}
	var err error
	if c.Speedtest, err = loadSpeedtest(getenv); err != nil {
		return Config{}, err
	}

	raw := getenv("PATROLON_CORE_URL")
	if raw == "" {
		return Config{}, errors.New("PATROLON_CORE_URL is required")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		// The value is not echoed: it may carry credentials.
		return Config{}, errors.New("PATROLON_CORE_URL: want http(s)://host without credentials or query")
	}
	// Plain HTTP exposes the access token and all data to the network, so it
	// needs an explicit yes unless it stays on this machine.
	if u.Scheme == "http" && !Loopback(u.Hostname()) && getenv("PATROLON_ALLOW_HTTP") != "true" {
		return Config{}, errors.New("PATROLON_CORE_URL: http to another machine is not encrypted; use https or set PATROLON_ALLOW_HTTP=true")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	c.CoreURL = u

	if v := getenv("PATROLON_LOG_LEVEL"); v != "" {
		if err := c.LogLevel.UnmarshalText([]byte(v)); err != nil {
			return Config{}, fmt.Errorf("PATROLON_LOG_LEVEL: %w", err)
		}
	}
	if c.LogFormat != "json" && c.LogFormat != "text" {
		return Config{}, fmt.Errorf("PATROLON_LOG_FORMAT: want json or text, got %q", c.LogFormat)
	}
	if v := getenv("PATROLON_BUFFER_MAX_BYTES"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 1<<20 {
			return Config{}, fmt.Errorf("PATROLON_BUFFER_MAX_BYTES: want at least 1048576, got %q", v)
		}
		c.BufferMaxBytes = n
	}
	return c, nil
}

func loadSpeedtest(getenv func(string) string) (Speedtest, error) {
	t := Speedtest{PollInterval: 15 * time.Minute}
	var err error
	if t.URL, err = httpURL("SPEEDTEST_URL", getenv("SPEEDTEST_URL")); err != nil {
		return Speedtest{}, err
	}
	t.URL.Path = strings.TrimRight(t.URL.Path, "/")
	t.URL.RawPath = ""
	if t.Token, err = token(getenv); err != nil {
		return Speedtest{}, err
	}
	if v := getenv("SPEEDTEST_POLL_INTERVAL"); v != "" {
		got, err := time.ParseDuration(v)
		if err != nil || got < time.Minute || got > 24*time.Hour {
			return Speedtest{}, fmt.Errorf("SPEEDTEST_POLL_INTERVAL: want a duration from 1m to 24h, got %q", v)
		}
		t.PollInterval = got
	}
	if v := getenv("SPEEDTEST_STALE_AFTER"); v != "" {
		got, err := time.ParseDuration(v)
		if err != nil || got <= 0 {
			return Speedtest{}, fmt.Errorf("SPEEDTEST_STALE_AFTER: want a positive duration, got %q", v)
		}
		t.StaleAfter = got
	}
	for _, f := range []struct {
		key string
		dst *float64
	}{
		{"SPEEDTEST_MIN_DOWNLOAD_MBPS", &t.MinDownloadMbps},
		{"SPEEDTEST_MIN_UPLOAD_MBPS", &t.MinUploadMbps},
		{"SPEEDTEST_MAX_PING_MS", &t.MaxPingMs},
	} {
		v := getenv(f.key)
		if v == "" {
			continue
		}
		got, err := strconv.ParseFloat(v, 64)
		if err != nil || !(got > 0) || math.IsInf(got, 1) {
			return Speedtest{}, fmt.Errorf("%s: want a positive number, got %q", f.key, v)
		}
		*f.dst = got
	}
	return t, nil
}

func httpURL(key, raw string) (*url.URL, error) {
	if raw == "" {
		return nil, fmt.Errorf("%s is required", key)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		// The value is not echoed: it may carry credentials.
		return nil, fmt.Errorf("%s: want http(s)://host[:port][/path] without credentials or query", key)
	}
	return u, nil
}

// token prefers the file, which does not show up in the environment.
func token(getenv func(string) string) (Secret, error) {
	value := getenv("SPEEDTEST_TOKEN")
	if path := getenv("SPEEDTEST_TOKEN_FILE"); path != "" {
		f, err := os.Open(path) //nolint:gosec // configured token file
		if err != nil {
			return "", fmt.Errorf("SPEEDTEST_TOKEN_FILE: %w", err)
		}
		defer func() { _ = f.Close() }()
		data, err := io.ReadAll(io.LimitReader(f, maxTokenFile+1))
		if err != nil {
			return "", fmt.Errorf("SPEEDTEST_TOKEN_FILE: %w", err)
		}
		if len(data) > maxTokenFile {
			return "", errors.New("SPEEDTEST_TOKEN_FILE: file is too large for a token")
		}
		value = string(data)
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return "", errors.New("SPEEDTEST_TOKEN_FILE or SPEEDTEST_TOKEN is required")
	}
	// The value is not echoed.
	if strings.ContainsFunc(value, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return "", errors.New("the Speedtest Tracker token contains spaces or control characters")
	}
	return Secret(value), nil
}

// Loopback reports whether host names this machine.
func Loopback(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || (ip != nil && ip.IsLoopback())
}
