package config

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func load(extra map[string]string) (Config, error) {
	env := map[string]string{
		"SPEEDTEST_URL": "http://speedtest/", "SPEEDTEST_TOKEN": "env-token",
		"PATROLON_CORE_URL": "https://core.example",
	}
	maps.Copy(env, extra)
	return Load(func(k string) string { return env[k] })
}

func TestDefaults(t *testing.T) {
	c, err := load(nil)
	if err != nil {
		t.Fatal(err)
	}
	s := c.Speedtest
	if s.URL.String() != "http://speedtest" || s.Token != "env-token" || s.PollInterval != 15*time.Minute ||
		s.StaleAfter != 0 || s.MinDownloadMbps != 0 || s.MinUploadMbps != 0 || s.MaxPingMs != 0 {
		t.Errorf("%+v", s.PollInterval)
	}
}

func TestSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte("file-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := load(map[string]string{
		"SPEEDTEST_TOKEN_FILE": path, "SPEEDTEST_POLL_INTERVAL": "1h", "SPEEDTEST_STALE_AFTER": "30h",
		"SPEEDTEST_MIN_DOWNLOAD_MBPS": "100", "SPEEDTEST_MIN_UPLOAD_MBPS": "10.5", "SPEEDTEST_MAX_PING_MS": "40",
	})
	if err != nil {
		t.Fatal(err)
	}
	s := c.Speedtest
	if s.Token != "file-token" || s.PollInterval != time.Hour || s.StaleAfter != 30*time.Hour ||
		s.MinDownloadMbps != 100 || s.MinUploadMbps != 10.5 || s.MaxPingMs != 40 {
		t.Errorf("%+v", s)
	}
	encoded, err := json.Marshal(c.Speedtest.Token)
	if err != nil {
		t.Fatal(err)
	}
	if out := fmt.Sprintf("%v %+v %#v %s", c, c, c, encoded); strings.Contains(out, "file-token") {
		t.Errorf("token printed: %s", out)
	}
}

func TestRefused(t *testing.T) {
	for key, values := range map[string][]string{
		"SPEEDTEST_URL":               {"", "speedtest", "http://u:p@speedtest", "http://speedtest?a=1"},
		"SPEEDTEST_TOKEN":             {"", " ", "a b"},
		"SPEEDTEST_TOKEN_FILE":        {"/does/not/exist"},
		"SPEEDTEST_POLL_INTERVAL":     {"59s", "25h", "often"},
		"SPEEDTEST_STALE_AFTER":       {"0s", "-1h", "x"},
		"SPEEDTEST_MIN_DOWNLOAD_MBPS": {"0", "-1", "NaN", "Inf", "fast"},
		"PATROLON_CORE_URL":           {"", "http://core.example"},
	} {
		for _, v := range values {
			if _, err := load(map[string]string{key: v}); err == nil {
				t.Errorf("%s=%q accepted", key, v)
			}
		}
	}
}
