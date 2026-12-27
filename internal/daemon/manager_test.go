package daemon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRenderSystemdUnit(t *testing.T) {
	cfg := Config{
		ListenAddr:     ":8080",
		ScrapeInterval: "10s",
		AuditInterval:  "30s",
		OTLPEndpoint:   "http://127.0.0.1:4318/v1/metrics",
	}

	sysUnit := RenderSystemdUnit("/usr/bin/dockeretior", cfg, false)
	if !strings.Contains(sysUnit, "WantedBy=multi-user.target") || !strings.Contains(sysUnit, "EnvironmentFile=-/etc/sysconfig/dockeretior") {
		t.Errorf("unexpected system unit:\n%s", sysUnit)
	}
	if !strings.Contains(sysUnit, "--otlp-endpoint http://127.0.0.1:4318/v1/metrics") {
		t.Errorf("expected OTLP flag in unit:\n%s", sysUnit)
	}

	userUnit := RenderSystemdUnit("/home/me/dockeretior", cfg, true)
	if !strings.Contains(userUnit, "WantedBy=default.target") || strings.Contains(userUnit, "EnvironmentFile=") {
		t.Errorf("unexpected user unit:\n%s", userUnit)
	}
}

func TestConfigSaveLoadPermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "daemon.json")
	cfg := Config{ListenAddr: "127.0.0.1:18080", ScrapeInterval: "5s", AuditInterval: "30s", AutoStart: true}
	if err := SaveConfig(cfg, path); err != nil {
		t.Fatalf("SaveConfig failed: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Errorf("expected 0600 perms, got %o", info.Mode().Perm())
	}
	loaded := LoadConfig(path)
	if loaded.ListenAddr != cfg.ListenAddr || !loaded.AutoStart {
		t.Errorf("loaded config mismatch: %+v", loaded)
	}
}

func TestProbeHealthAndMetricsPreview(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok\n"))
		case "/metrics":
			_, _ = w.Write([]byte("# HELP up test\nup 1\nnode_load1 0.5\n"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()

	addr := strings.TrimPrefix(ts.URL, "http://")
	if !ProbeHealth(context.Background(), addr) {
		t.Fatalf("expected ProbeHealth to succeed for %s", addr)
	}
	preview, err := FetchMetricsPreview(context.Background(), addr, 2)
	if err != nil {
		t.Fatalf("FetchMetricsPreview failed: %v", err)
	}
	lines := strings.Split(preview, "\n")
	if len(lines) != 2 || !strings.Contains(preview, "up 1") {
		t.Errorf("unexpected preview: %q", preview)
	}
}

func TestNormalizeLocalBaseURL(t *testing.T) {
	cases := map[string]string{
		":8080":          "http://127.0.0.1:8080",
		"0.0.0.0:9090":   "http://127.0.0.1:9090",
		"127.0.0.1:8080": "http://127.0.0.1:8080",
		"[::]:8080":      "http://127.0.0.1:8080",
	}
	for in, want := range cases {
		if got := normalizeLocalBaseURL(in); got != want {
			t.Errorf("normalizeLocalBaseURL(%q) = %q, want %q", in, got, want)
		}
	}
}
