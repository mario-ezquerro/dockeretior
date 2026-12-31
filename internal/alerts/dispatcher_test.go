package alerts

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mario-ezquerro/dockeretior/internal/autodoctor"
)

func TestFormatAlertMessage(t *testing.T) {
	cases := []struct {
		sev  autodoctor.Severity
		icon string
	}{
		{autodoctor.SeverityCritical, "🚨"},
		{autodoctor.SeverityWarning, "⚠️"},
		{autodoctor.SeverityInfo, "ℹ️"},
		{autodoctor.SeverityOK, "✅"},
	}
	for _, tc := range cases {
		payload := AlertPayload{
			ServerName:     "production-01",
			Title:          "Test issue",
			Target:         "api",
			Severity:       tc.sev,
			RootCause:      "Cause",
			Recommendation: "Fix",
			Timestamp:      time.Date(2026, 10, 1, 14, 0, 0, 0, time.UTC),
		}
		msg := FormatAlertMessage("production-01", payload)
		if !strings.HasPrefix(msg, tc.icon+" Dockeretior Alert") {
			t.Errorf("expected prefix %q for severity %s, got %q", tc.icon, tc.sev, msg)
		}
	}
}

func TestWebhookAndTelegramDispatch(t *testing.T) {
	var webhookBody, telegramBody string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.HasPrefix(r.URL.Path, "/bot") {
			telegramBody = string(body)
		} else {
			webhookBody = string(body)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	origBase := telegramAPIBase
	telegramAPIBase = ts.URL
	defer func() { telegramAPIBase = origBase }()

	cfg := AlertConfig{
		Enabled:          true,
		ServerName:       "test-node",
		WebhookURL:       ts.URL + "/hook",
		TelegramBotToken: "123:ABC",
		TelegramChatID:   "999",
	}

	payload := AlertPayload{
		ServerName:     "test-node",
		Title:          "Disk Full Warning",
		Target:         "Docker Storage",
		Severity:       autodoctor.SeverityWarning,
		RootCause:      "Over 90% full",
		Recommendation: "Prune unused images",
		Timestamp:      time.Now(),
	}

	if err := DispatchAlert(context.Background(), cfg, payload); err != nil {
		t.Fatalf("unexpected error dispatching alert: %v", err)
	}
	if !strings.Contains(webhookBody, "Disk Full Warning") {
		t.Errorf("expected webhook body to contain title, got: %s", webhookBody)
	}
	if !strings.Contains(telegramBody, "chat_id=999") {
		t.Errorf("expected telegram form body with chat_id, got: %s", telegramBody)
	}
}

func TestDispatchHTTPErrorIncludesBody(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("upstream down"))
	}))
	defer ts.Close()

	cfg := AlertConfig{Enabled: true, ServerName: "node", WebhookURL: ts.URL}
	err := DispatchAlert(context.Background(), cfg, AlertPayload{Title: "x", Severity: autodoctor.SeverityCritical, Timestamp: time.Now()})
	if err == nil || !strings.Contains(err.Error(), "502") || !strings.Contains(err.Error(), "upstream down") {
		t.Errorf("expected HTTP 502 error with body snippet, got: %v", err)
	}
}

func TestDispatchReportCooldown(t *testing.T) {
	hits := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	statePath := filepath.Join(t.TempDir(), "alerts_state.json")
	cfg := AlertConfig{Enabled: true, ServerName: "node", WebhookURL: ts.URL}
	rep := &autodoctor.HealthReport{
		Issues: []autodoctor.Issue{
			{ID: "crit-1", Severity: autodoctor.SeverityCritical, Title: "OOM", Target: "api"},
			{ID: "warn-1", Severity: autodoctor.SeverityWarning, Title: "Port", Target: "db"},
		},
	}

	sent, err := DispatchReport(context.Background(), cfg, rep, statePath, time.Hour)
	if err != nil || sent != 1 || hits != 1 {
		t.Fatalf("first dispatch: sent=%d hits=%d err=%v", sent, hits, err)
	}

	// Second call inside cooldown must NOT resend
	sent, err = DispatchReport(context.Background(), cfg, rep, statePath, time.Hour)
	if err != nil || sent != 0 || hits != 1 {
		t.Fatalf("second dispatch inside cooldown: sent=%d hits=%d err=%v", sent, hits, err)
	}

	info, err := os.Stat(statePath)
	if err != nil {
		t.Fatalf("stat statePath failed: %v", err)
	}
	if info.Mode().Perm() != 0600 {
		t.Errorf("expected state file perm 0600, got %o", info.Mode().Perm())
	}
}

func TestConfigLoadAndSavePermissions(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "test_alerts.json")

	cfg := AlertConfig{
		Enabled:          true,
		ServerName:       "custom-server-01",
		WebhookURL:       "https://hooks.slack.com/services/test",
		TelegramBotToken: "123456:ABC-DEF",
		TelegramChatID:   "-100123456789",
	}

	if err := SaveAlertConfig(cfg, cfgPath); err != nil {
		t.Fatalf("failed to save config: %v", err)
	}

	info, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatalf("stat failed: %v", err)
	}
	if info.Mode().Perm() != 0600 {
		t.Errorf("expected config file mode 0600, got %o", info.Mode().Perm())
	}
	if err := os.Chmod(cfgPath, 0644); err != nil {
		t.Fatal(err)
	}

	loaded := LoadAlertConfig(cfgPath)
	info, err = os.Stat(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Errorf("expected loaded config mode 0600, got %o", info.Mode().Perm())
	}
	if !loaded.Enabled || loaded.ServerName != "custom-server-01" || loaded.TelegramChatID != "-100123456789" {
		t.Errorf("loaded config mismatch: %+v", loaded)
	}
}
