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

func TestProbeDockeretiorDistinguishesForeignService(t *testing.T) {
	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("other app\n"))
	}))
	defer foreign.Close()
	foreignAddr := strings.TrimPrefix(foreign.URL, "http://")
	if !ProbeHealth(context.Background(), foreignAddr) {
		t.Errorf("expected generic ProbeHealth to return true for foreign 200 OK")
	}
	if ProbeDockeretior(context.Background(), foreignAddr) {
		t.Errorf("expected ProbeDockeretior to return false for foreign service")
	}

	own := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Dockeretior-Version", "1.5.1")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	}))
	defer own.Close()
	ownAddr := strings.TrimPrefix(own.URL, "http://")
	if !ProbeDockeretior(context.Background(), ownAddr) {
		t.Errorf("expected ProbeDockeretior to return true for dockeretior server")
	}
}

func TestSetListenAddrAndEnvUpdate(t *testing.T) {
	tmp := t.TempDir()
	envPath := filepath.Join(tmp, "dockeretior.env")
	cfgPath := filepath.Join(tmp, "daemon.json")
	if err := os.WriteFile(envPath, []byte("DOCKERETIOR_METRICS_ADDR=:8080\nDOCKERETIOR_SCRAPE_INTERVAL=15s\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if got := readSysconfigListenAddr(envPath); got != ":8080" {
		t.Fatalf("expected :8080 from env file, got %q", got)
	}
	updated := updateEnvFileAddr("DOCKERETIOR_METRICS_ADDR=:8080\nDOCKERETIOR_SCRAPE_INTERVAL=15s\n", ":9100")
	if !strings.Contains(updated, "DOCKERETIOR_METRICS_ADDR=:9100") || !strings.Contains(updated, "DOCKERETIOR_SCRAPE_INTERVAL=15s") {
		t.Fatalf("unexpected updated env file:\n%s", updated)
	}

	m := &SystemManager{
		cfgPath: cfgPath,
		pidPath: filepath.Join(tmp, "daemon.pid"),
		logPath: filepath.Join(tmp, "daemon.log"),
		envPath: envPath,
		cfg:     DefaultConfig(),
	}
	msg, err := m.SetListenAddr(context.Background(), "9191")
	if err != nil {
		t.Fatalf("SetListenAddr failed: %v", err)
	}
	if !strings.Contains(msg, ":9191") {
		t.Errorf("unexpected message: %q", msg)
	}
	loaded := LoadConfig(cfgPath)
	if loaded.ListenAddr != ":9191" {
		t.Errorf("expected persisted ListenAddr=:9191, got %q", loaded.ListenAddr)
	}
}

func TestProbeDockeretiorInfoAndAuthPreview(t *testing.T) {
	// HTTP server with Basic Auth headers
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Dockeretior-Version", "1.6.1")
		w.Header().Set("X-Dockeretior-Auth", "basic")
		w.Header().Set("X-Dockeretior-TLS", "off")
		if r.URL.Path == "/healthz" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok\n"))
			return
		}
		if r.URL.Path == "/metrics" {
			w.Header().Set("WWW-Authenticate", `Basic realm="dockeretior"`)
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("Unauthorized\n"))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer ts.Close()

	addr := strings.TrimPrefix(ts.URL, "http://")
	info := ProbeDockeretiorInfo(context.Background(), addr)
	if !info.IsOurs || !info.HealthOK || !info.AuthEnabled || info.TLSEnabled {
		t.Fatalf("unexpected HTTP ProbeInfo: %+v", info)
	}
	preview, err := FetchMetricsPreview(context.Background(), addr, 20)
	if err != nil {
		t.Fatalf("expected nil error on 401 preview, got %v", err)
	}
	if !strings.Contains(preview, "Basic Auth activo") || strings.Contains(preview, "/metrics/metrics") {
		t.Errorf("unexpected 401 preview:\n%s", preview)
	}

	// Self-signed HTTPS server with Basic Auth headers
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Dockeretior-Version", "1.6.1")
		w.Header().Set("X-Dockeretior-Auth", "basic")
		w.Header().Set("X-Dockeretior-TLS", "on")
		if r.URL.Path == "/healthz" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok\n"))
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer tlsSrv.Close()

	tlsAddr := strings.TrimPrefix(tlsSrv.URL, "https://")
	tlsInfo := ProbeDockeretiorInfo(context.Background(), tlsAddr)
	if !tlsInfo.IsOurs || !tlsInfo.HealthOK || !tlsInfo.AuthEnabled || !tlsInfo.TLSEnabled {
		t.Fatalf("unexpected HTTPS ProbeInfo: %+v", tlsInfo)
	}
	tlsPreview, err := FetchMetricsPreview(context.Background(), tlsAddr, 20)
	if err != nil {
		t.Fatalf("expected nil error on HTTPS 401 preview, got %v", err)
	}
	if !strings.Contains(tlsPreview, "curl -k") || !strings.Contains(tlsPreview, "https://") {
		t.Errorf("expected https curl -k hint in TLS 401 preview:\n%s", tlsPreview)
	}
}
