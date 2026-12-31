package alerts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mario-ezquerro/dockeretior/internal/autodoctor"
)

const (
	defaultAlertCooldown = 30 * time.Minute
	alertStateRetention  = 24 * time.Hour
	maxErrorBodyBytes    = 512
)

var (
	httpClient      = &http.Client{Timeout: 10 * time.Second}
	telegramAPIBase = "https://api.telegram.org"
)

// AlertConfig stores notification endpoints and credentials.
type AlertConfig struct {
	Enabled          bool   `json:"enabled"`
	ServerName       string `json:"server_name"`
	WebhookURL       string `json:"webhook_url,omitempty"`
	TelegramBotToken string `json:"telegram_bot_token,omitempty"`
	TelegramChatID   string `json:"telegram_chat_id,omitempty"`
}

// AlertPayload defines the structured notification.
type AlertPayload struct {
	ServerName     string              `json:"server_name"`
	Title          string              `json:"title"`
	Target         string              `json:"target"`
	Severity       autodoctor.Severity `json:"severity"`
	RootCause      string              `json:"root_cause"`
	Recommendation string              `json:"recommendation"`
	Timestamp      time.Time           `json:"timestamp"`
}

func configDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}
	dir := filepath.Join(home, ".dockeretior")
	_ = os.MkdirAll(dir, 0700)
	_ = os.Chmod(dir, 0700)
	return dir
}

// DefaultAlertConfigPath returns the config file path.
func DefaultAlertConfigPath() string {
	return filepath.Join(configDir(), "alerts.json")
}

// DefaultAlertStatePath returns the deduplication/cooldown state file path.
func DefaultAlertStatePath() string {
	return filepath.Join(configDir(), "alerts_state.json")
}

// LoadAlertConfig loads notification settings or returns defaults.
func LoadAlertConfig(customPath string) AlertConfig {
	path := customPath
	if path == "" {
		path = DefaultAlertConfigPath()
	}

	hostname, _ := os.Hostname()
	if hostname == "" {
		hostname = "docker-host"
	}

	cfg := AlertConfig{
		Enabled:    false,
		ServerName: hostname,
	}

	data, err := os.ReadFile(path)
	if err == nil {
		_ = json.Unmarshal(data, &cfg)
		_ = os.Chmod(path, 0600)
	}

	return cfg
}

// SaveAlertConfig writes the configuration atomically to disk with 0600 permissions.
func SaveAlertConfig(cfg AlertConfig, customPath string) error {
	path := customPath
	if path == "" {
		path = DefaultAlertConfigPath()
	}

	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, data, 0600)
}

func writeFileAtomic(targetPath string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, ".dockeretior_alerts_*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// DispatchAlert sends an alert to configured Webhooks and Telegram.
func DispatchAlert(ctx context.Context, cfg AlertConfig, payload AlertPayload) error {
	if !cfg.Enabled {
		return nil
	}

	msg := FormatAlertMessage(cfg.ServerName, payload)

	var errs []error

	// 1. Send to Webhook (Slack / Discord / generic HTTP POST)
	if cfg.WebhookURL != "" {
		if err := sendWebhook(ctx, cfg.WebhookURL, msg, payload); err != nil {
			errs = append(errs, fmt.Errorf("webhook: %w", err))
		}
	}

	// 2. Send to Telegram
	if cfg.TelegramBotToken != "" && cfg.TelegramChatID != "" {
		if err := sendTelegram(ctx, cfg.TelegramBotToken, cfg.TelegramChatID, msg); err != nil {
			errs = append(errs, fmt.Errorf("telegram: %w", err))
		}
	}

	return errors.Join(errs...)
}

// DispatchReport sends critical issues from an AutoDoctor HealthReport with per-issue cooldown deduplication.
func DispatchReport(ctx context.Context, cfg AlertConfig, report *autodoctor.HealthReport, statePath string, cooldown time.Duration) (int, error) {
	if !cfg.Enabled || report == nil {
		return 0, nil
	}
	if cfg.WebhookURL == "" && (cfg.TelegramBotToken == "" || cfg.TelegramChatID == "") {
		return 0, nil
	}
	if cooldown <= 0 {
		cooldown = defaultAlertCooldown
	}
	if statePath == "" {
		statePath = DefaultAlertStatePath()
	}

	lastSent := make(map[string]time.Time)
	if data, err := os.ReadFile(statePath); err == nil {
		_ = json.Unmarshal(data, &lastSent)
	}

	now := time.Now()
	var sent int
	var errs []error

	for _, iss := range report.Issues {
		if iss.Severity != autodoctor.SeverityCritical {
			continue
		}
		if ts, ok := lastSent[iss.ID]; ok && now.Sub(ts) < cooldown {
			continue
		}

		payload := AlertPayload{
			ServerName:     cfg.ServerName,
			Title:          iss.Title,
			Target:         iss.Target,
			Severity:       iss.Severity,
			RootCause:      iss.RootCause,
			Recommendation: iss.Recommendation,
			Timestamp:      iss.Timestamp,
		}
		if payload.Timestamp.IsZero() {
			payload.Timestamp = now
		}

		if err := DispatchAlert(ctx, cfg, payload); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", iss.ID, err))
			continue
		}

		lastSent[iss.ID] = now
		sent++
	}

	// Prune stale deduplication entries older than 24h
	for id, ts := range lastSent {
		if now.Sub(ts) > alertStateRetention {
			delete(lastSent, id)
		}
	}

	if stateData, err := json.MarshalIndent(lastSent, "", "  "); err == nil {
		if err := writeFileAtomic(statePath, stateData, 0600); err != nil {
			errs = append(errs, fmt.Errorf("save alert state: %w", err))
		}
	}

	return sent, errors.Join(errs...)
}

// FormatAlertMessage formats the alert into clean text with severity-appropriate icon.
func FormatAlertMessage(serverName string, payload AlertPayload) string {
	icon := "🚨"
	switch payload.Severity {
	case autodoctor.SeverityCritical:
		icon = "🚨"
	case autodoctor.SeverityWarning:
		icon = "⚠️"
	case autodoctor.SeverityInfo:
		icon = "ℹ️"
	case autodoctor.SeverityOK:
		icon = "✅"
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("%s Dockeretior Alert\n", icon))
	sb.WriteString(fmt.Sprintf("Host       : %s\n", serverName))
	sb.WriteString(fmt.Sprintf("Target     : %s\n", payload.Target))
	sb.WriteString(fmt.Sprintf("Severidad  : %s\n", payload.Severity))
	sb.WriteString(fmt.Sprintf("Problema   : %s\n", payload.Title))
	sb.WriteString(fmt.Sprintf("Causa Raíz : %s\n", payload.RootCause))
	sb.WriteString(fmt.Sprintf("Solución   : %s\n", payload.Recommendation))
	sb.WriteString(fmt.Sprintf("Fecha      : %s\n", payload.Timestamp.Format("2006-01-02 15:04:05")))

	return sb.String()
}

func readErrorSnippet(r io.Reader) string {
	data, _ := io.ReadAll(io.LimitReader(r, maxErrorBodyBytes))
	return strings.TrimSpace(string(data))
}

func sendWebhook(ctx context.Context, webhookURL string, text string, payload AlertPayload) error {
	bodyMap := map[string]any{
		"text":     text,
		"content":  text, // For Discord compatibility
		"server":   payload.ServerName,
		"severity": string(payload.Severity),
		"target":   payload.Target,
	}

	jsonData, err := json.Marshal(bodyMap)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, webhookURL, bytes.NewBuffer(jsonData))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()

	if resp.StatusCode >= 400 {
		snippet := readErrorSnippet(resp.Body)
		if snippet != "" {
			return fmt.Errorf("webhook responded with HTTP %d: %s", resp.StatusCode, snippet)
		}
		return fmt.Errorf("webhook responded with HTTP %d", resp.StatusCode)
	}

	return nil
}

func sendTelegram(ctx context.Context, token, chatID, text string) error {
	apiURL := fmt.Sprintf("%s/bot%s/sendMessage", strings.TrimRight(telegramAPIBase, "/"), token)
	form := url.Values{}
	form.Set("chat_id", chatID)
	form.Set("text", text)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()

	if resp.StatusCode >= 400 {
		snippet := readErrorSnippet(resp.Body)
		if snippet != "" {
			return fmt.Errorf("telegram API responded with HTTP %d: %s", resp.StatusCode, snippet)
		}
		return fmt.Errorf("telegram API responded with HTTP %d", resp.StatusCode)
	}

	return nil
}
