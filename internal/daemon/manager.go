package daemon

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/mario-ezquerro/dockeretior/internal/telemetry"
)

const (
	// ServiceName is the canonical systemd unit name.
	ServiceName = "dockeretior.service"
	// SystemUnitPath is the standard RPM/Fedora/RHEL systemd unit location.
	SystemUnitPath = "/usr/lib/systemd/system/dockeretior.service"
	// LocalSystemUnitPath is the administrator-installed systemd unit location.
	LocalSystemUnitPath = "/etc/systemd/system/dockeretior.service"
	// SystemEnvPath is the standard sysconfig environment file read by systemd.
	SystemEnvPath = "/etc/sysconfig/dockeretior"
	// SystemRuntimeAddrPath stores the live bound address under systemd RuntimeDirectory.
	SystemRuntimeAddrPath = "/run/dockeretior/listen_addr"
)

// Backend identifies how the telemetry daemon lifecycle is managed.
type Backend string

const (
	BackendSystemdSystem Backend = "systemd (system)"
	BackendSystemdUser   Backend = "systemd (user)"
	BackendProcess       Backend = "proceso local"
)

// Config holds persistent daemon configuration stored at ~/.dockeretior/daemon.json.
type Config struct {
	ListenAddr     string `json:"listen_addr"`
	OTLPEndpoint   string `json:"otlp_endpoint,omitempty"`
	ScrapeInterval string `json:"scrape_interval"`
	AuditInterval  string `json:"audit_interval"`
	AutoStart      bool   `json:"auto_start"`
}

// DefaultConfig returns sensible cAdvisor-compatible daemon defaults.
func DefaultConfig() Config {
	return Config{
		ListenAddr:     ":8080",
		ScrapeInterval: "15s",
		AuditInterval:  "60s",
		AutoStart:      false,
	}
}

// Status summarizes the live state of the OpenTelemetry daemon.
type Status struct {
	Backend        Backend
	UnitInstalled  bool
	UnitPath       string
	Active         bool
	ActiveState    string
	Enabled        bool
	EnabledState   string
	PID            int
	ListenAddr     string
	ConfiguredAddr string
	PortOccupied   bool
	SuggestedAddr  string
	MetricsURL     string
	HealthOK       bool
	AuthEnabled    bool
	AuthUsers      int
	TLSEnabled     bool
	WebConfigPath  string
	AuthNote       string
	RawStatus      string
	RecentLogs     string
	Summary        string
}

// Controller defines lifecycle operations exposed to the TUI and CLI.
type Controller interface {
	Status(ctx context.Context) Status
	Start(ctx context.Context) (string, error)
	Stop(ctx context.Context) (string, error)
	Restart(ctx context.Context) (string, error)
	Enable(ctx context.Context) (string, error)
	Disable(ctx context.Context) (string, error)
	Install(ctx context.Context) (string, error)
	Uninstall(ctx context.Context) (string, error)
	SetListenAddr(ctx context.Context, rawAddr string) (string, error)
	Logs(ctx context.Context, lines int) (string, error)
	MetricsPreview(ctx context.Context, maxLines int) (string, error)
	Config() Config
}

func configDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}
	dir := filepath.Join(home, ".dockeretior")
	_ = os.MkdirAll(dir, 0700)
	return dir
}

// DefaultConfigPath returns ~/.dockeretior/daemon.json.
func DefaultConfigPath() string {
	return filepath.Join(configDir(), "daemon.json")
}

// DefaultPIDPath returns ~/.dockeretior/daemon.pid.
func DefaultPIDPath() string {
	return filepath.Join(configDir(), "daemon.pid")
}

// DefaultLogPath returns ~/.dockeretior/daemon.log.
func DefaultLogPath() string {
	return filepath.Join(configDir(), "daemon.log")
}

// DefaultAddrPath returns ~/.dockeretior/daemon.addr.
func DefaultAddrPath() string {
	return filepath.Join(configDir(), "daemon.addr")
}

// RuntimeAddrPaths returns candidate runtime address files written by the active daemon.
func RuntimeAddrPaths() []string {
	return []string{SystemRuntimeAddrPath, DefaultAddrPath()}
}

// WriteRuntimeAddr records the live bound telemetry address so CLI/TUI discover auto-fallback ports.
func WriteRuntimeAddr(addr string) []string {
	var written []string
	data := []byte(strings.TrimSpace(addr) + "\n")

	if info, err := os.Stat(filepath.Dir(SystemRuntimeAddrPath)); err == nil && info.IsDir() {
		if err := os.WriteFile(SystemRuntimeAddrPath, data, 0644); err == nil {
			written = append(written, SystemRuntimeAddrPath)
		}
	}
	userPath := DefaultAddrPath()
	if err := os.WriteFile(userPath, data, 0600); err == nil {
		written = append(written, userPath)
	}
	return written
}

// ClearRuntimeAddr removes previously written runtime address files.
func ClearRuntimeAddr(paths ...string) {
	for _, p := range paths {
		if p != "" {
			_ = os.Remove(p)
		}
	}
}

// ReadRuntimeAddr returns the first valid listen address found in RuntimeAddrPaths.
func ReadRuntimeAddr() string {
	for _, p := range RuntimeAddrPaths() {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		raw := strings.TrimSpace(string(data))
		if norm, err := telemetry.NormalizeListenAddr(raw); err == nil {
			return norm
		}
	}
	return ""
}

// UserUnitPath returns ~/.config/systemd/user/dockeretior.service.
func UserUnitPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}
	return filepath.Join(home, ".config", "systemd", "user", ServiceName)
}

// LoadConfig loads daemon config from customPath (or DefaultConfigPath).
func LoadConfig(customPath string) Config {
	path := customPath
	if path == "" {
		path = DefaultConfigPath()
	}
	cfg := DefaultConfig()
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &cfg)
	}
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = ":8080"
	}
	if cfg.ScrapeInterval == "" {
		cfg.ScrapeInterval = "15s"
	}
	if cfg.AuditInterval == "" {
		cfg.AuditInterval = "60s"
	}
	return cfg
}

func readSysconfigListenAddr(envPath string) string {
	data, err := os.ReadFile(envPath)
	if err != nil {
		return ""
	}
	var metricsAddr, telPort string
	for _, line := range strings.Split(string(data), "\n") {
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		k, v, ok := strings.Cut(trim, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		switch k {
		case "DOCKERETIOR_METRICS_ADDR":
			metricsAddr = v
		case "DOCKERETIOR_TELEMETRY_PORT":
			telPort = v
		}
	}
	if telPort != "" {
		if norm, err := telemetry.NormalizeListenAddr(telPort); err == nil {
			return norm
		}
	}
	if metricsAddr != "" {
		if norm, err := telemetry.NormalizeListenAddr(metricsAddr); err == nil {
			return norm
		}
	}
	return ""
}

func updateEnvFileAddr(content, addr string) string {
	lines := strings.Split(content, "\n")
	found := false
	for i, line := range lines {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "DOCKERETIOR_METRICS_ADDR=") {
			lines[i] = "DOCKERETIOR_METRICS_ADDR=" + addr
			found = true
		} else if strings.HasPrefix(trim, "DOCKERETIOR_TELEMETRY_PORT=") {
			lines[i] = "# DOCKERETIOR_TELEMETRY_PORT=" + addr
		}
	}
	if !found {
		if len(lines) > 0 && lines[len(lines)-1] == "" {
			lines = append(lines[:len(lines)-1], "DOCKERETIOR_METRICS_ADDR="+addr, "")
		} else {
			lines = append(lines, "DOCKERETIOR_METRICS_ADDR="+addr)
		}
	}
	return strings.Join(lines, "\n")
}

// SaveConfig atomically saves daemon config with 0600 permissions.
func SaveConfig(cfg Config, customPath string) error {
	path := customPath
	if path == "" {
		path = DefaultConfigPath()
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".daemon_cfg_*.tmp")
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
	if err := tmp.Chmod(0600); err != nil {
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
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// RenderSystemdUnit renders a systemd unit file for either system or user scope.
func RenderSystemdUnit(execPath string, cfg Config, userMode bool) string {
	if execPath == "" {
		execPath = "/usr/bin/dockeretior"
	}
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = ":8080"
	}
	if cfg.ScrapeInterval == "" {
		cfg.ScrapeInterval = "15s"
	}
	if cfg.AuditInterval == "" {
		cfg.AuditInterval = "60s"
	}

	args := []string{
		execPath, "--daemon",
		"--metrics-addr", cfg.ListenAddr,
		"--scrape-interval", cfg.ScrapeInterval,
		"--audit-interval", cfg.AuditInterval,
		"--auto-port",
	}
	if cfg.OTLPEndpoint != "" {
		args = append(args, "--otlp-endpoint", cfg.OTLPEndpoint)
	}
	execStart := strings.Join(args, " ")

	wantedBy := "multi-user.target"
	envLine := "EnvironmentFile=-/etc/sysconfig/dockeretior\n"
	afterLine := "After=network-online.target docker.service\nWants=network-online.target docker.service\n"
	if userMode {
		wantedBy = "default.target"
		envLine = ""
		afterLine = "After=network-online.target\n"
	}

	return fmt.Sprintf(`[Unit]
Description=Dockeretior OpenTelemetry Host & Container Metrics Daemon
Documentation=https://github.com/mario-ezquerro/dockeretior
%s
[Service]
Type=simple
RuntimeDirectory=dockeretior
RuntimeDirectoryMode=0755
%sExecStart=%s
Restart=on-failure
RestartSec=5s
KillSignal=SIGTERM
TimeoutStopSec=15s

[Install]
WantedBy=%s
`, afterLine, envLine, execStart, wantedBy)
}

func normalizeLocalBaseURL(listenAddr string) string {
	addr := strings.TrimSpace(listenAddr)
	if addr == "" {
		addr = ":8080"
	}
	if norm, err := telemetry.NormalizeListenAddr(addr); err == nil {
		addr = norm
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		if strings.HasPrefix(addr, ":") {
			return "http://127.0.0.1" + addr
		}
		return "http://" + addr
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return fmt.Sprintf("http://%s", net.JoinHostPort(host, port))
}

// ProbeInfo summarizes a live local probe of a dockeretior OpenTelemetry endpoint.
type ProbeInfo struct {
	HealthOK    bool
	IsOurs      bool
	AuthEnabled bool
	TLSEnabled  bool
	Scheme      string
}

func newProbeClient(timeout time.Duration, insecureTLS bool) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if insecureTLS {
		// Strictly used for loopback local /healthz and /metrics status probes against self-signed TLS certs.
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: tr,
	}
}

func probeScheme(ctx context.Context, base string, insecureTLS bool) (ProbeInfo, bool) {
	info := ProbeInfo{}
	if strings.HasPrefix(base, "https://") {
		info.Scheme = "https"
	} else {
		info.Scheme = "http"
	}
	client := newProbeClient(1500*time.Millisecond, insecureTLS)

	reqCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, base+"/healthz", nil)
	if err != nil {
		return info, false
	}
	resp, err := client.Do(req)
	if err != nil {
		return info, false
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 256))
	verHdr := resp.Header.Get(telemetry.VersionHeader)
	authHdr := resp.Header.Get(telemetry.AuthHeader)
	tlsHdr := resp.Header.Get(telemetry.TLSHeader)
	status := resp.StatusCode
	_ = resp.Body.Close()

	if status == http.StatusBadRequest {
		// Plain HTTP sent to a TLS listener returns 400; let caller retry HTTPS.
		return info, false
	}
	if status != http.StatusOK {
		return info, true
	}
	info.HealthOK = true
	if verHdr != "" {
		info.IsOurs = true
		info.AuthEnabled = strings.EqualFold(authHdr, "basic")
		info.TLSEnabled = strings.EqualFold(tlsHdr, "on") || info.Scheme == "https"
		return info, true
	}

	// Compatibility fallback for older dockeretior versions without X-Dockeretior-Version header.
	idxCtx, idxCancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer idxCancel()
	idxReq, err := http.NewRequestWithContext(idxCtx, http.MethodGet, base+"/", nil)
	if err != nil {
		return info, true
	}
	idxResp, err := client.Do(idxReq)
	if err != nil {
		return info, true
	}
	defer idxResp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(idxResp.Body, 256))
	if idxResp.StatusCode == http.StatusOK && strings.HasPrefix(string(body), "dockeretior OpenTelemetry Exporter") {
		info.IsOurs = true
		info.TLSEnabled = info.Scheme == "https"
	} else if idxResp.StatusCode == http.StatusUnauthorized && strings.Contains(idxResp.Header.Get("WWW-Authenticate"), `realm="dockeretior"`) {
		info.IsOurs = true
		info.AuthEnabled = true
		info.TLSEnabled = info.Scheme == "https"
	}
	return info, true
}

// ProbeDockeretiorInfo probes listenAddr over HTTP and falls back to HTTPS for TLS-enabled daemons.
func ProbeDockeretiorInfo(ctx context.Context, listenAddr string) ProbeInfo {
	httpBase := normalizeLocalBaseURL(listenAddr)
	if info, done := probeScheme(ctx, httpBase, false); done && (info.IsOurs || info.HealthOK) {
		return info
	}
	httpsBase := strings.Replace(httpBase, "http://", "https://", 1)
	if info, done := probeScheme(ctx, httpsBase, true); done {
		return info
	}
	return ProbeInfo{}
}

// ProbeHealth verifies that the endpoint responds 200 OK on /healthz (HTTP or HTTPS).
func ProbeHealth(ctx context.Context, listenAddr string) bool {
	return ProbeDockeretiorInfo(ctx, listenAddr).HealthOK
}

// ProbeDockeretior verifies that listenAddr is served specifically by dockeretior
// (avoiding false positives from cAdvisor, Tomcat, or other services on :8080).
func ProbeDockeretior(ctx context.Context, listenAddr string) bool {
	return ProbeDockeretiorInfo(ctx, listenAddr).IsOurs
}

// FetchMetricsPreview fetches up to maxLines lines from /metrics (handling HTTPS and Basic Auth 401 cleanly).
func FetchMetricsPreview(ctx context.Context, listenAddr string, maxLines int) (string, error) {
	if maxLines <= 0 {
		maxLines = 80
	}
	httpBase := normalizeLocalBaseURL(listenAddr)
	probe := ProbeDockeretiorInfo(ctx, listenAddr)
	base := httpBase
	insecureTLS := false
	if probe.TLSEnabled || probe.Scheme == "https" {
		base = strings.Replace(httpBase, "http://", "https://", 1)
		insecureTLS = true
	}

	reqCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	url := base + "/metrics"
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	client := newProbeClient(3*time.Second, insecureTLS)
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		curlCmd := fmt.Sprintf("  curl -fsS -u prometheus:TU_CLAVE %s | head -n 20", url)
		if insecureTLS {
			curlCmd = fmt.Sprintf("  curl -k -fsS -u prometheus:TU_CLAVE %s | head -n 20", url)
		}
		return strings.Join([]string{
			"🔒 Basic Auth activo en /metrics (HTTP 401 sin credenciales).",
			"   /healthz sigue respondiendo 200 OK para sondas locales.",
			"",
			"Para verificar desde consola:",
			curlCmd,
			"",
			"En prometheus.yml:",
			"  basic_auth:",
			"    username: prometheus",
			"    password_file: /etc/prometheus/secrets/dockeretior.pass",
			"",
			"Configuración: /etc/dockeretior.conf (chmod 600)",
		}, "\n"), nil
	}
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("/metrics returned HTTP %d", resp.StatusCode)
	}

	var lines []string
	scanner := bufio.NewScanner(io.LimitReader(resp.Body, 512<<10))
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
		if len(lines) >= maxLines {
			break
		}
	}
	return strings.Join(lines, "\n"), scanner.Err()
}

// SystemManager manages the dockeretior daemon via systemd (system/user) or detached process fallback.
type SystemManager struct {
	cfgPath  string
	pidPath  string
	logPath  string
	envPath  string
	execPath string
	cfg      Config
}

// NewSystemManager creates a SystemManager using default paths and the current executable.
func NewSystemManager() *SystemManager {
	return NewSystemManagerWithAddr("")
}

// NewSystemManagerWithAddr creates a SystemManager optionally overriding the configured listen address.
func NewSystemManagerWithAddr(overrideAddr string) *SystemManager {
	execPath, err := os.Executable()
	if err != nil {
		execPath = "dockeretior"
	}
	cfgPath := DefaultConfigPath()
	_, cfgExistsErr := os.Stat(cfgPath)
	cfg := LoadConfig(cfgPath)
	if cfgExistsErr != nil {
		if sysAddr := readSysconfigListenAddr(SystemEnvPath); sysAddr != "" {
			cfg.ListenAddr = sysAddr
		}
	}
	if overrideAddr != "" {
		if norm, err := telemetry.NormalizeListenAddr(overrideAddr); err == nil {
			cfg.ListenAddr = norm
		} else {
			cfg.ListenAddr = overrideAddr
		}
	}
	return &SystemManager{
		cfgPath:  cfgPath,
		pidPath:  DefaultPIDPath(),
		logPath:  DefaultLogPath(),
		envPath:  SystemEnvPath,
		execPath: execPath,
		cfg:      cfg,
	}
}

// Config returns the active daemon configuration.
func (m *SystemManager) Config() Config {
	return m.cfg
}

func (m *SystemManager) detectBackend() (Backend, string) {
	if runtime.GOOS == "linux" {
		if _, err := exec.LookPath("systemctl"); err == nil {
			systemInstalled := fileExists(SystemUnitPath) || fileExists(LocalSystemUnitPath)
			unitPath := LocalSystemUnitPath
			if fileExists(SystemUnitPath) {
				unitPath = SystemUnitPath
			}
			if isSystemdPID1() {
				if os.Geteuid() == 0 {
					return BackendSystemdSystem, unitPath
				}
				if systemInstalled && exec.Command("sudo", "-n", "true").Run() == nil {
					return BackendSystemdSystem, unitPath
				}
			}
			// Check user systemd manager
			if exec.Command("systemctl", "--user", "show-environment").Run() == nil {
				return BackendSystemdUser, UserUnitPath()
			}
		}
	}
	return BackendProcess, m.pidPath
}

func isSystemdPID1() bool {
	if _, err := os.Stat("/run/systemd/system"); err == nil {
		return true
	}
	return false
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func (m *SystemManager) runSystemctl(ctx context.Context, backend Backend, args ...string) (string, error) {
	var cmd *exec.Cmd
	if backend == BackendSystemdUser {
		full := append([]string{"--user"}, args...)
		cmd = exec.CommandContext(ctx, "systemctl", full...)
	} else if os.Geteuid() == 0 {
		cmd = exec.CommandContext(ctx, "systemctl", args...)
	} else {
		full := append([]string{"-n", "systemctl"}, args...)
		cmd = exec.CommandContext(ctx, "sudo", full...)
	}
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// Status inspects the daemon's current state, enabled flag, PID, port conflict, health endpoint, and summary.
func (m *SystemManager) Status(ctx context.Context) Status {
	backend, unitPath := m.detectBackend()
	effectiveAddr := m.cfg.ListenAddr
	st := Status{
		Backend:        backend,
		UnitPath:       unitPath,
		ConfiguredAddr: m.cfg.ListenAddr,
		ListenAddr:     effectiveAddr,
		MetricsURL:     normalizeLocalBaseURL(effectiveAddr) + "/metrics",
		ActiveState:    "inactive",
		EnabledState:   "disabled",
	}

	switch backend {
	case BackendSystemdSystem, BackendSystemdUser:
		st.UnitInstalled = fileExists(unitPath)
		if out, err := m.runSystemctl(ctx, backend, "is-active", ServiceName); out != "" {
			st.ActiveState = strings.TrimSpace(out)
			st.Active = err == nil && st.ActiveState == "active"
		}
		if out, _ := m.runSystemctl(ctx, backend, "is-enabled", ServiceName); out != "" {
			st.EnabledState = strings.TrimSpace(out)
			st.Enabled = st.EnabledState == "enabled"
		}
		if pidStr, err := m.runSystemctl(ctx, backend, "show", "-p", "MainPID", "--value", ServiceName); err == nil {
			if pid, pErr := strconv.Atoi(strings.TrimSpace(pidStr)); pErr == nil && pid > 0 {
				st.PID = pid
			}
		}
		raw, _ := m.runSystemctl(ctx, backend, "status", ServiceName, "--no-pager", "-n", "12")
		st.RawStatus = raw

	case BackendProcess:
		st.UnitInstalled = true
		st.Enabled = m.cfg.AutoStart
		if m.cfg.AutoStart {
			st.EnabledState = "enabled (config)"
		} else {
			st.EnabledState = "disabled"
		}
		if pid, alive := readAlivePID(m.pidPath); alive {
			st.Active = true
			st.ActiveState = "active"
			st.PID = pid
		}
		st.RawStatus = fmt.Sprintf("Backend: %s\nPID file: %s\nLog file: %s\nEstado: %s (PID %d)",
			backend, m.pidPath, m.logPath, st.ActiveState, st.PID)
	}

	// Discover actual runtime address if daemon auto-switched ports.
	if rtAddr := ReadRuntimeAddr(); rtAddr != "" {
		if st.Active || ProbeDockeretior(ctx, rtAddr) {
			st.ListenAddr = rtAddr
			st.MetricsURL = normalizeLocalBaseURL(rtAddr) + "/metrics"
		}
	}

	probe := ProbeDockeretiorInfo(ctx, st.ListenAddr)
	ownDaemon := probe.IsOurs
	st.HealthOK = ownDaemon || (st.Active && probe.HealthOK)
	if !st.Active && ownDaemon {
		st.ActiveState = "active (externo)"
		st.Active = true
	}

	insp := telemetry.InspectWebConfig("")
	st.WebConfigPath = insp.Path
	if insp.Readable {
		st.AuthUsers = insp.UserCount
	}
	if ownDaemon {
		st.AuthEnabled = probe.AuthEnabled
		st.TLSEnabled = probe.TLSEnabled
	} else if insp.Readable {
		st.AuthEnabled = insp.AuthEnabled
		st.TLSEnabled = insp.TLSEnabled
	}
	if st.TLSEnabled {
		st.MetricsURL = strings.Replace(normalizeLocalBaseURL(st.ListenAddr), "http://", "https://", 1) + "/metrics"
	} else {
		st.MetricsURL = normalizeLocalBaseURL(st.ListenAddr) + "/metrics"
	}
	switch {
	case st.AuthEnabled && st.AuthUsers > 0:
		st.AuthNote = fmt.Sprintf("Basic Auth ON (%d usr)", st.AuthUsers)
	case st.AuthEnabled:
		st.AuthNote = "Basic Auth ON"
	case !ownDaemon && insp.PermissionDenied:
		st.AuthNote = "protegido (0600 solo root)"
	case insp.Exists && insp.Err != nil:
		st.AuthNote = "error en " + insp.Path
	default:
		st.AuthNote = "OFF (sin clave en " + insp.Path + ")"
	}

	if !st.Active && !ownDaemon && !telemetry.IsAddrAvailable(st.ListenAddr) {
		st.PortOccupied = true
		st.SuggestedAddr, _ = telemetry.FindAvailableAddr(st.ListenAddr, 100)
	}

	switch {
	case st.Active && st.HealthOK:
		if st.ListenAddr != st.ConfiguredAddr {
			st.Summary = fmt.Sprintf("Activo en %s (fallback desde %s)", st.MetricsURL, st.ConfiguredAddr)
		} else {
			st.Summary = fmt.Sprintf("Activo y saludable en %s", st.MetricsURL)
		}
	case st.Active:
		st.Summary = fmt.Sprintf("Proceso activo (PID %d), esperando /healthz en %s", st.PID, st.ListenAddr)
	case st.PortOccupied:
		st.Summary = fmt.Sprintf("Puerto %s ocupado por otro proceso (libre: %s)", st.ListenAddr, st.SuggestedAddr)
	default:
		st.Summary = "Daemon detenido"
	}
	return st
}

// SetListenAddr persists a new telemetry listen address, syncs systemd/sysconfig when applicable,
// and restarts the daemon if it was already running.
func (m *SystemManager) SetListenAddr(ctx context.Context, rawAddr string) (string, error) {
	norm, err := telemetry.NormalizeListenAddr(rawAddr)
	if err != nil {
		return "", err
	}
	wasActive := m.Status(ctx).Active
	m.cfg.ListenAddr = norm
	if err := SaveConfig(m.cfg, m.cfgPath); err != nil {
		return "", fmt.Errorf("no se pudo guardar configuración: %w", err)
	}

	backend, unitPath := m.detectBackend()
	if backend == BackendSystemdSystem && m.envPath != "" {
		existing, _ := os.ReadFile(m.envPath)
		updated := updateEnvFileAddr(string(existing), norm)
		if os.Geteuid() == 0 {
			_ = os.WriteFile(m.envPath, []byte(updated), 0644)
		} else if _, err := exec.LookPath("sudo"); err == nil {
			cmd := exec.CommandContext(ctx, "sudo", "-n", "tee", m.envPath)
			cmd.Stdin = strings.NewReader(updated)
			cmd.Stdout = io.Discard
			_ = cmd.Run()
		}
	} else if backend == BackendSystemdUser && fileExists(unitPath) {
		_, _ = m.Install(ctx)
	}

	if wasActive {
		if _, err := m.Restart(ctx); err != nil {
			return "", fmt.Errorf("puerto guardado (%s), pero error reiniciando daemon: %w", norm, err)
		}
		return fmt.Sprintf("Puerto actualizado a %s y daemon reiniciado.", norm), nil
	}
	return fmt.Sprintf("Puerto de telemetría configurado en %s.", norm), nil
}

// Install writes the systemd unit file (if using systemd) and runs daemon-reload.
func (m *SystemManager) Install(ctx context.Context) (string, error) {
	backend, unitPath := m.detectBackend()
	if backend == BackendProcess {
		return "Modo proceso local activo: no se requiere unidad systemd.", nil
	}
	userMode := backend == BackendSystemdUser
	content := RenderSystemdUnit(m.execPath, m.cfg, userMode)

	if userMode || os.Geteuid() == 0 {
		if err := os.MkdirAll(filepath.Dir(unitPath), 0755); err != nil {
			return "", err
		}
		if err := os.WriteFile(unitPath, []byte(content), 0644); err != nil {
			return "", err
		}
	} else {
		cmd := exec.CommandContext(ctx, "sudo", "-n", "tee", unitPath)
		cmd.Stdin = strings.NewReader(content)
		if out, err := cmd.CombinedOutput(); err != nil {
			return string(out), fmt.Errorf("error instalando unidad: %w", err)
		}
	}

	out, err := m.runSystemctl(ctx, backend, "daemon-reload")
	if err != nil {
		return out, fmt.Errorf("daemon-reload falló: %w", err)
	}
	return fmt.Sprintf("Unidad instalada en %s", unitPath), nil
}

// Uninstall stops, disables, and removes the installed unit file (preserving RPM-owned units).
func (m *SystemManager) Uninstall(ctx context.Context) (string, error) {
	backend, unitPath := m.detectBackend()
	if backend == BackendProcess {
		_, _ = m.Stop(ctx)
		_ = os.Remove(m.pidPath)
		return "Proceso local detenido y PID eliminado.", nil
	}
	_, _ = m.Stop(ctx)
	_, _ = m.Disable(ctx)

	if unitPath == SystemUnitPath {
		return "Unidad de sistema gestionada por RPM deshabilitada y detenida (usa 'dnf remove dockeretior' para borrarla).", nil
	}
	if userMode := backend == BackendSystemdUser; userMode || os.Geteuid() == 0 {
		if err := os.Remove(unitPath); err != nil && !os.IsNotExist(err) {
			return "", err
		}
	} else {
		if out, err := exec.CommandContext(ctx, "sudo", "-n", "rm", "-f", unitPath).CombinedOutput(); err != nil {
			return string(out), err
		}
	}
	_, _ = m.runSystemctl(ctx, backend, "daemon-reload")
	return fmt.Sprintf("Unidad eliminada: %s", unitPath), nil
}

// Start launches the telemetry daemon.
func (m *SystemManager) Start(ctx context.Context) (string, error) {
	backend, unitPath := m.detectBackend()
	if backend == BackendSystemdSystem || backend == BackendSystemdUser {
		if !fileExists(unitPath) {
			if _, err := m.Install(ctx); err != nil {
				return "", err
			}
		}
		out, err := m.runSystemctl(ctx, backend, "start", ServiceName)
		if err != nil {
			return out, fmt.Errorf("systemctl start falló: %w (%s)", err, out)
		}
		return "Daemon iniciado vía " + string(backend), nil
	}

	if pid, alive := readAlivePID(m.pidPath); alive {
		return fmt.Sprintf("El daemon ya está activo (PID %d).", pid), nil
	}
	return m.startProcess()
}

func (m *SystemManager) startProcess() (string, error) {
	if err := os.MkdirAll(filepath.Dir(m.logPath), 0700); err != nil {
		return "", err
	}
	logFile, err := os.OpenFile(m.logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return "", err
	}

	args := []string{
		"--daemon",
		"--metrics-addr", m.cfg.ListenAddr,
		"--scrape-interval", m.cfg.ScrapeInterval,
		"--audit-interval", m.cfg.AuditInterval,
		"--auto-port=true",
	}
	if m.cfg.OTLPEndpoint != "" {
		args = append(args, "--otlp-endpoint", m.cfg.OTLPEndpoint)
	}

	cmd := exec.Command(m.execPath, args...)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.Stdin = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}

	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return "", fmt.Errorf("error lanzando daemon en segundo plano: %w", err)
	}
	_ = logFile.Close()

	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	if err := os.WriteFile(m.pidPath, []byte(strconv.Itoa(pid)+"\n"), 0600); err != nil {
		return "", err
	}
	return fmt.Sprintf("Daemon iniciado en segundo plano (PID %d, %s).", pid, m.cfg.ListenAddr), nil
}

// Stop terminates the telemetry daemon gracefully.
func (m *SystemManager) Stop(ctx context.Context) (string, error) {
	backend, _ := m.detectBackend()
	if backend == BackendSystemdSystem || backend == BackendSystemdUser {
		out, err := m.runSystemctl(ctx, backend, "stop", ServiceName)
		if err != nil {
			return out, fmt.Errorf("systemctl stop falló: %w (%s)", err, out)
		}
		ClearRuntimeAddr(RuntimeAddrPaths()...)
		return "Daemon detenido vía " + string(backend), nil
	}

	pid, alive := readAlivePID(m.pidPath)
	if !alive {
		_ = os.Remove(m.pidPath)
		ClearRuntimeAddr(DefaultAddrPath())
		return "El daemon ya estaba detenido.", nil
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		_ = os.Remove(m.pidPath)
		return "", err
	}
	if err := proc.Signal(syscall.SIGTERM); err != nil {
		_ = os.Remove(m.pidPath)
		return "", err
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !isPIDAlive(pid) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if isPIDAlive(pid) {
		_ = proc.Signal(syscall.SIGKILL)
	}
	_ = os.Remove(m.pidPath)
	ClearRuntimeAddr(DefaultAddrPath())
	return fmt.Sprintf("Daemon detenido (PID %d).", pid), nil
}

// Restart restarts the telemetry daemon.
func (m *SystemManager) Restart(ctx context.Context) (string, error) {
	backend, unitPath := m.detectBackend()
	if backend == BackendSystemdSystem || backend == BackendSystemdUser {
		if !fileExists(unitPath) {
			if _, err := m.Install(ctx); err != nil {
				return "", err
			}
		}
		out, err := m.runSystemctl(ctx, backend, "restart", ServiceName)
		if err != nil {
			return out, fmt.Errorf("systemctl restart falló: %w (%s)", err, out)
		}
		return "Daemon reiniciado vía " + string(backend), nil
	}
	_, _ = m.Stop(ctx)
	return m.startProcess()
}

// Enable configures the daemon to start automatically on boot (or marks AutoStart in local mode).
func (m *SystemManager) Enable(ctx context.Context) (string, error) {
	backend, unitPath := m.detectBackend()
	if backend == BackendSystemdSystem || backend == BackendSystemdUser {
		if !fileExists(unitPath) {
			if _, err := m.Install(ctx); err != nil {
				return "", err
			}
		}
		out, err := m.runSystemctl(ctx, backend, "enable", ServiceName)
		if err != nil {
			return out, fmt.Errorf("systemctl enable falló: %w (%s)", err, out)
		}
		return "Inicio automático habilitado (" + string(backend) + ")", nil
	}
	m.cfg.AutoStart = true
	if err := SaveConfig(m.cfg, m.cfgPath); err != nil {
		return "", err
	}
	return "AutoStart marcado en ~/.dockeretior/daemon.json (sin systemd disponible).", nil
}

// Disable disables automatic startup.
func (m *SystemManager) Disable(ctx context.Context) (string, error) {
	backend, _ := m.detectBackend()
	if backend == BackendSystemdSystem || backend == BackendSystemdUser {
		out, err := m.runSystemctl(ctx, backend, "disable", ServiceName)
		if err != nil {
			return out, fmt.Errorf("systemctl disable falló: %w (%s)", err, out)
		}
		return "Inicio automático deshabilitado (" + string(backend) + ")", nil
	}
	m.cfg.AutoStart = false
	if err := SaveConfig(m.cfg, m.cfgPath); err != nil {
		return "", err
	}
	return "AutoStart deshabilitado en ~/.dockeretior/daemon.json.", nil
}

// Logs returns recent daemon log lines from journalctl or the local log file.
func (m *SystemManager) Logs(ctx context.Context, lines int) (string, error) {
	if lines <= 0 {
		lines = 60
	}
	backend, _ := m.detectBackend()
	if backend == BackendSystemdSystem || backend == BackendSystemdUser {
		args := []string{"-u", ServiceName, "-n", strconv.Itoa(lines), "--no-pager"}
		if backend == BackendSystemdUser {
			args = append([]string{"--user"}, args...)
		}
		cmd := exec.CommandContext(ctx, "journalctl", args...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			return string(out), fmt.Errorf("journalctl error: %w", err)
		}
		return strings.TrimSpace(string(out)), nil
	}
	return tailFile(m.logPath, lines)
}

// MetricsPreview fetches live Prometheus exposition output from the running daemon.
func (m *SystemManager) MetricsPreview(ctx context.Context, maxLines int) (string, error) {
	addr := m.cfg.ListenAddr
	if rt := ReadRuntimeAddr(); rt != "" && ProbeDockeretior(ctx, rt) {
		addr = rt
	}
	return FetchMetricsPreview(ctx, addr, maxLines)
}

func readAlivePID(pidPath string) (int, bool) {
	data, err := os.ReadFile(pidPath)
	if err != nil {
		return 0, false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return 0, false
	}
	return pid, isPIDAlive(pid)
}

func isPIDAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	return proc.Signal(syscall.Signal(0)) == nil
}

func tailFile(path string, maxLines int) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "(sin logs registrados aún)", nil
		}
		return "", err
	}
	all := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(all) > maxLines {
		all = all[len(all)-maxLines:]
	}
	return strings.Join(all, "\n"), nil
}
