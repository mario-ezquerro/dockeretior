package telemetry

import (
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
	"gopkg.in/yaml.v3"
)

const (
	// SystemWebConfigPath is the default system configuration file for telemetry Basic Auth and TLS.
	SystemWebConfigPath = "/etc/dockeretior.conf"
	// AuthHeader exposes whether HTTP Basic Auth is enforced ("basic" or "none").
	AuthHeader = "X-Dockeretior-Auth"
	// TLSHeader exposes whether TLS/HTTPS is enabled ("on" or "off").
	TLSHeader = "X-Dockeretior-TLS"
)

var (
	dummyHashOnce sync.Once
	dummyHashVal  []byte
)

func getDummyBcryptHash() []byte {
	dummyHashOnce.Do(func() {
		h, err := bcrypt.GenerateFromPassword([]byte("dockeretior-timing-pad-placeholder"), bcrypt.DefaultCost)
		if err == nil {
			dummyHashVal = h
		}
	})
	return dummyHashVal
}

// TLSServerConfig mirrors Prometheus node_exporter's tls_server_config schema.
type TLSServerConfig struct {
	CertFile       string `yaml:"cert_file,omitempty"`
	KeyFile        string `yaml:"key_file,omitempty"`
	ClientCAFile   string `yaml:"client_ca_file,omitempty"`
	ClientAuthType string `yaml:"client_auth_type,omitempty"`
	MinVersion     string `yaml:"min_version,omitempty"`
}

// WebConfig mirrors Prometheus node_exporter's web.config.yml schema for /etc/dockeretior.conf.
// When basic_auth_users contains at least one user, /metrics and / enforce HTTP Basic Auth (bcrypt).
type WebConfig struct {
	BasicAuthUsers  map[string]string `yaml:"basic_auth_users,omitempty"`
	TLSServerConfig *TLSServerConfig  `yaml:"tls_server_config,omitempty"`

	sourcePath string
	permWarn   string
}

// WebConfigInspection provides a non-fatal summary of the configured web config for CLI/TUI status.
type WebConfigInspection struct {
	Path             string
	Exists           bool
	Readable         bool
	PermissionDenied bool
	AuthEnabled      bool
	UserCount        int
	TLSEnabled       bool
	MTLSEnabled      bool
	Err              error
}

// SourcePath returns the file path from which WebConfig was loaded, if any.
func (wc *WebConfig) SourcePath() string {
	if wc == nil {
		return ""
	}
	return wc.sourcePath
}

// PermissionsWarning returns a warning when a config containing auth hashes is readable by group/others.
func (wc *WebConfig) PermissionsWarning() string {
	if wc == nil {
		return ""
	}
	return wc.permWarn
}

// HasBasicAuth reports whether at least one bcrypt user is configured.
func (wc *WebConfig) HasBasicAuth() bool {
	return wc != nil && len(wc.BasicAuthUsers) > 0
}

// UserCount returns the number of configured Basic Auth users.
func (wc *WebConfig) UserCount() int {
	if wc == nil {
		return 0
	}
	return len(wc.BasicAuthUsers)
}

// HasTLS reports whether a TLS server certificate and key are configured.
func (wc *WebConfig) HasTLS() bool {
	return wc != nil && wc.TLSServerConfig != nil &&
		strings.TrimSpace(wc.TLSServerConfig.CertFile) != "" &&
		strings.TrimSpace(wc.TLSServerConfig.KeyFile) != ""
}

// HasMTLS reports whether TLS client certificate verification is configured.
func (wc *WebConfig) HasMTLS() bool {
	return wc.HasTLS() && strings.TrimSpace(wc.TLSServerConfig.ClientCAFile) != ""
}

// UserWebConfigPath returns ~/.dockeretior/dockeretior.conf.
func UserWebConfigPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(".dockeretior", "dockeretior.conf")
	}
	return filepath.Join(home, ".dockeretior", "dockeretior.conf")
}

// ResolveWebConfigPath determines which web config file applies.
// Precedence: explicit arg > DOCKERETIOR_WEB_CONFIG > DOCKERETIOR_CONF > /etc/dockeretior.conf > ~/.dockeretior/dockeretior.conf.
func ResolveWebConfigPath(explicit string) (path string, isExplicit bool) {
	if s := strings.TrimSpace(explicit); s != "" {
		return s, true
	}
	for _, envKey := range []string{"DOCKERETIOR_WEB_CONFIG", "DOCKERETIOR_CONF"} {
		if s := strings.TrimSpace(os.Getenv(envKey)); s != "" {
			return s, true
		}
	}
	for _, candidate := range []string{SystemWebConfigPath, UserWebConfigPath()} {
		if _, err := os.Stat(candidate); err == nil || errors.Is(err, os.ErrPermission) {
			return candidate, false
		}
	}
	return "", false
}

// normalizeBcryptHash normalizes PHP/htpasswd/Ansible "$2y$" prefix to "$2b$" for Go's x/crypto/bcrypt.
func normalizeBcryptHash(hash string) string {
	if strings.HasPrefix(hash, "$2y$") {
		return "$2b$" + hash[4:]
	}
	return hash
}

// ValidateBcryptHash verifies that hash is a valid bcrypt string ($2a$, $2b$, or $2y$).
func ValidateBcryptHash(hash string) error {
	h := strings.TrimSpace(hash)
	if h == "" {
		return fmt.Errorf("hash vacío")
	}
	if !strings.HasPrefix(h, "$2a$") && !strings.HasPrefix(h, "$2b$") && !strings.HasPrefix(h, "$2y$") {
		return fmt.Errorf("no es un hash bcrypt válido (no se permiten contraseñas en texto plano; genera un hash con 'dockeretior --daemon-ctl hash-password' o Ansible password_hash('bcrypt'))")
	}
	if _, err := bcrypt.Cost([]byte(normalizeBcryptHash(h))); err != nil {
		return fmt.Errorf("hash bcrypt malformado: %w (genera uno válido con 'dockeretior --daemon-ctl hash-password' o Ansible password_hash('bcrypt'))", err)
	}
	return nil
}

// ValidateWebConfig checks all basic_auth_users entries and tls_server_config options.
func ValidateWebConfig(wc *WebConfig) error {
	if wc == nil {
		return nil
	}
	for user, hash := range wc.BasicAuthUsers {
		if strings.TrimSpace(user) == "" {
			return fmt.Errorf("usuario vacío en 'basic_auth_users'")
		}
		if err := ValidateBcryptHash(hash); err != nil {
			return fmt.Errorf("clave inválida para el usuario %q en 'basic_auth_users': %w", user, err)
		}
	}
	if wc.TLSServerConfig != nil {
		tc := wc.TLSServerConfig
		cert := strings.TrimSpace(tc.CertFile)
		key := strings.TrimSpace(tc.KeyFile)
		ca := strings.TrimSpace(tc.ClientCAFile)
		if (cert == "") != (key == "") {
			return fmt.Errorf("tls_server_config requiere tanto 'cert_file' como 'key_file'")
		}
		if ca != "" && cert == "" {
			return fmt.Errorf("tls_server_config.client_ca_file requiere 'cert_file' y 'key_file'")
		}
		switch strings.TrimSpace(tc.MinVersion) {
		case "", "TLS12", "TLS13":
		default:
			return fmt.Errorf("tls_server_config.min_version inválido %q (usa TLS12 o TLS13)", tc.MinVersion)
		}
		switch strings.TrimSpace(tc.ClientAuthType) {
		case "", "NoClientCert", "RequestClientCert", "RequireAnyClientCert", "VerifyClientCertIfGiven", "RequireAndVerifyClientCert":
		default:
			return fmt.Errorf("tls_server_config.client_auth_type inválido %q", tc.ClientAuthType)
		}
	}
	return nil
}

// LoadWebConfig loads and validates the telemetry web config file.
// When no implicit config file exists, it returns an empty WebConfig with nil error.
// When an explicit file is missing or any discovered file cannot be read or is invalid, it fails closed with an error.
func LoadWebConfig(explicitPath string) (*WebConfig, error) {
	path, isExplicit := ResolveWebConfigPath(explicitPath)
	if path == "" {
		return &WebConfig{}, nil
	}

	info, err := os.Stat(path)
	if err != nil {
		if !isExplicit && errors.Is(err, os.ErrNotExist) {
			return &WebConfig{}, nil
		}
		return nil, fmt.Errorf("no se puede acceder a la configuración de seguridad %s: %w", path, err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("no se puede leer la configuración de seguridad %s: %w", path, err)
	}

	wc := &WebConfig{sourcePath: path}
	if strings.TrimSpace(string(data)) != "" {
		if err := yaml.Unmarshal(data, wc); err != nil {
			return nil, fmt.Errorf("error YAML en %s: %w", path, err)
		}
	}
	if err := ValidateWebConfig(wc); err != nil {
		return nil, fmt.Errorf("configuración inválida en %s: %w", path, err)
	}

	if runtime.GOOS != "windows" && (wc.HasBasicAuth() || wc.HasTLS()) {
		if mode := info.Mode().Perm(); mode&0077 != 0 {
			wc.permWarn = fmt.Sprintf("%s tiene permisos demasiado abiertos (%04o); se recomienda 'chmod 600 %s'", path, mode, path)
		}
	}
	return wc, nil
}

// InspectWebConfig returns a non-fatal summary of the web config for CLI/TUI status screens.
func InspectWebConfig(explicitPath string) WebConfigInspection {
	path, _ := ResolveWebConfigPath(explicitPath)
	if path == "" {
		return WebConfigInspection{Path: SystemWebConfigPath}
	}
	insp := WebConfigInspection{Path: path}
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrPermission) {
			insp.Exists = true
			insp.PermissionDenied = true
			insp.Err = err
			return insp
		}
		if !errors.Is(err, os.ErrNotExist) {
			insp.Err = err
		}
		return insp
	}
	insp.Exists = true

	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			insp.PermissionDenied = true
		}
		insp.Err = err
		return insp
	}
	insp.Readable = true

	var wc WebConfig
	if strings.TrimSpace(string(data)) != "" {
		if err := yaml.Unmarshal(data, &wc); err != nil {
			insp.Err = err
			return insp
		}
	}
	if err := ValidateWebConfig(&wc); err != nil {
		insp.Err = err
		return insp
	}
	insp.AuthEnabled = wc.HasBasicAuth()
	insp.UserCount = wc.UserCount()
	insp.TLSEnabled = wc.HasTLS()
	insp.MTLSEnabled = wc.HasMTLS()
	return insp
}

// VerifyBasicAuth verifies username/password against configured bcrypt hashes with timing-safe fallback.
func (wc *WebConfig) VerifyBasicAuth(username, password string) bool {
	if !wc.HasBasicAuth() {
		return true
	}
	hash, ok := wc.BasicAuthUsers[username]
	if !ok {
		if dummy := getDummyBcryptHash(); len(dummy) > 0 {
			_ = bcrypt.CompareHashAndPassword(dummy, []byte(password))
		}
		return false
	}
	err := bcrypt.CompareHashAndPassword([]byte(normalizeBcryptHash(hash)), []byte(password))
	return err == nil
}

// BuildTLSConfig builds a TLS configuration with mtime-checked certificate reload and optional mTLS.
func (wc *WebConfig) BuildTLSConfig() (*tls.Config, error) {
	if !wc.HasTLS() {
		return nil, nil
	}
	tc := wc.TLSServerConfig
	certPath := strings.TrimSpace(tc.CertFile)
	keyPath := strings.TrimSpace(tc.KeyFile)

	initialCert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		return nil, fmt.Errorf("error cargando certificado TLS (%s / %s): %w", certPath, keyPath, err)
	}
	certInfo, _ := os.Stat(certPath)
	keyInfo, _ := os.Stat(keyPath)
	var certMod, keyMod time.Time
	if certInfo != nil {
		certMod = certInfo.ModTime()
	}
	if keyInfo != nil {
		keyMod = keyInfo.ModTime()
	}

	var mu sync.RWMutex
	cached := &initialCert
	getCert := func(_ *tls.ClientHelloInfo) (*tls.Certificate, error) {
		ci, cErr := os.Stat(certPath)
		ki, kErr := os.Stat(keyPath)
		if cErr == nil && kErr == nil {
			mu.RLock()
			unchanged := ci.ModTime().Equal(certMod) && ki.ModTime().Equal(keyMod)
			cur := cached
			mu.RUnlock()
			if unchanged {
				return cur, nil
			}
			if reloaded, rErr := tls.LoadX509KeyPair(certPath, keyPath); rErr == nil {
				mu.Lock()
				cached = &reloaded
				certMod = ci.ModTime()
				keyMod = ki.ModTime()
				cur = cached
				mu.Unlock()
				return cur, nil
			}
		}
		mu.RLock()
		defer mu.RUnlock()
		return cached, nil
	}

	minVer := uint16(tls.VersionTLS12)
	if strings.TrimSpace(tc.MinVersion) == "TLS13" {
		minVer = tls.VersionTLS13
	}

	tlsCfg := &tls.Config{
		MinVersion:     minVer,
		GetCertificate: getCert,
	}

	if caPath := strings.TrimSpace(tc.ClientCAFile); caPath != "" {
		caPEM, err := os.ReadFile(caPath)
		if err != nil {
			return nil, fmt.Errorf("error leyendo client_ca_file %s: %w", caPath, err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(caPEM) {
			return nil, fmt.Errorf("no se encontraron certificados PEM válidos en %s", caPath)
		}
		tlsCfg.ClientCAs = pool
		tlsCfg.ClientAuth = parseClientAuthType(tc.ClientAuthType, tls.RequireAndVerifyClientCert)
	} else if strings.TrimSpace(tc.ClientAuthType) != "" {
		tlsCfg.ClientAuth = parseClientAuthType(tc.ClientAuthType, tls.NoClientCert)
	}
	return tlsCfg, nil
}

func parseClientAuthType(raw string, fallback tls.ClientAuthType) tls.ClientAuthType {
	switch strings.TrimSpace(raw) {
	case "NoClientCert":
		return tls.NoClientCert
	case "RequestClientCert":
		return tls.RequestClientCert
	case "RequireAnyClientCert":
		return tls.RequireAnyClientCert
	case "VerifyClientCertIfGiven":
		return tls.VerifyClientCertIfGiven
	case "RequireAndVerifyClientCert":
		return tls.RequireAndVerifyClientCert
	default:
		return fallback
	}
}

// HashPassword hashes a plaintext password using bcrypt (default cost).
func HashPassword(password string) (string, error) {
	if password == "" {
		return "", fmt.Errorf("la contraseña no puede estar vacía")
	}
	if len(password) > 72 {
		return "", fmt.Errorf("la contraseña supera el límite de 72 bytes de bcrypt")
	}
	hashed, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(hashed), nil
}

// GenerateRandomPassword returns a cryptographically random alphanumeric password.
func GenerateRandomPassword(length int) (string, error) {
	if length <= 0 {
		length = 24
	}
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_"
	maxIdx := big.NewInt(int64(len(alphabet)))
	out := make([]byte, length)
	for i := range out {
		n, err := rand.Int(rand.Reader, maxIdx)
		if err != nil {
			return "", err
		}
		out[i] = alphabet[n.Int64()]
	}
	return string(out), nil
}

func writeWebConfigAtomic(path string, wc *WebConfig) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString("# Configuración de seguridad del daemon OpenTelemetry/Prometheus de Dockeretior\n")
	b.WriteString("# Formato compatible con web.config.yml de node_exporter (permisos recomendados: 0600)\n")
	b.WriteString("# Si 'basic_auth_users' tiene al menos un usuario, /metrics exige HTTP Basic Auth (bcrypt).\n")
	b.WriteString("# Si está vacío o comentado, /metrics no pide contraseña.\n\n")

	if len(wc.BasicAuthUsers) > 0 {
		b.WriteString("basic_auth_users:\n")
		users := make([]string, 0, len(wc.BasicAuthUsers))
		for u := range wc.BasicAuthUsers {
			users = append(users, u)
		}
		sort.Strings(users)
		for _, u := range users {
			userYAML, _ := yaml.Marshal(u)
			hashYAML, _ := yaml.Marshal(wc.BasicAuthUsers[u])
			b.WriteString(fmt.Sprintf("  %s: %s\n", strings.TrimSpace(string(userYAML)), strings.TrimSpace(string(hashYAML))))
		}
	} else {
		b.WriteString("# basic_auth_users:\n")
		b.WriteString("#   prometheus: \"$2a$10$...\"\n")
	}

	if wc.TLSServerConfig != nil && (wc.TLSServerConfig.CertFile != "" || wc.TLSServerConfig.KeyFile != "" || wc.TLSServerConfig.ClientCAFile != "" || wc.TLSServerConfig.ClientAuthType != "" || wc.TLSServerConfig.MinVersion != "") {
		b.WriteString("\n")
		type tlsOnly struct {
			TLSServerConfig *TLSServerConfig `yaml:"tls_server_config"`
		}
		raw, err := yaml.Marshal(tlsOnly{TLSServerConfig: wc.TLSServerConfig})
		if err != nil {
			return err
		}
		b.Write(raw)
	} else {
		b.WriteString("\n# Opcional: HTTPS / TLS y mTLS (mismo esquema que node_exporter)\n")
		b.WriteString("# tls_server_config:\n")
		b.WriteString("#   cert_file: /etc/dockeretior/tls.crt\n")
		b.WriteString("#   key_file: /etc/dockeretior/tls.key\n")
		b.WriteString("#   client_ca_file: /etc/dockeretior/ca.crt\n")
		b.WriteString("#   client_auth_type: RequireAndVerifyClientCert\n")
		b.WriteString("#   min_version: TLS12\n")
	}

	tmp, err := os.CreateTemp(filepath.Dir(path), ".dockeretior_conf_*.tmp")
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
	if _, err := tmp.WriteString(b.String()); err != nil {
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

func loadExistingForEdit(path string) (*WebConfig, error) {
	wc := &WebConfig{BasicAuthUsers: map[string]string{}}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return wc, nil
		}
		return nil, err
	}
	if strings.TrimSpace(string(data)) != "" {
		if err := yaml.Unmarshal(data, wc); err != nil {
			return nil, fmt.Errorf("error YAML en %s: %w", path, err)
		}
	}
	if wc.BasicAuthUsers == nil {
		wc.BasicAuthUsers = map[string]string{}
	}
	return wc, nil
}

// UpsertBasicAuthUser adds or updates a bcrypt Basic Auth user while preserving TLS config and enforcing 0600 perms.
func UpsertBasicAuthUser(path, username, bcryptHash string) error {
	user := strings.TrimSpace(username)
	if user == "" {
		return fmt.Errorf("el nombre de usuario no puede estar vacío")
	}
	if err := ValidateBcryptHash(bcryptHash); err != nil {
		return err
	}
	wc, err := loadExistingForEdit(path)
	if err != nil {
		return err
	}
	wc.BasicAuthUsers[user] = strings.TrimSpace(bcryptHash)
	return writeWebConfigAtomic(path, wc)
}

// RemoveBasicAuthUser deletes username from basic_auth_users while preserving TLS config and 0600 perms.
func RemoveBasicAuthUser(path, username string) (bool, error) {
	user := strings.TrimSpace(username)
	if user == "" {
		return false, fmt.Errorf("el nombre de usuario no puede estar vacío")
	}
	wc, err := loadExistingForEdit(path)
	if err != nil {
		return false, err
	}
	if _, ok := wc.BasicAuthUsers[user]; !ok {
		return false, nil
	}
	delete(wc.BasicAuthUsers, user)
	if err := writeWebConfigAtomic(path, wc); err != nil {
		return false, err
	}
	return true, nil
}

// IsNonLoopbackAddr returns true when listenAddr exposes the server beyond loopback (e.g., ":8080", "0.0.0.0:8080", "10.0.0.5:8080").
func IsNonLoopbackAddr(listenAddr string) bool {
	host, _, err := splitAddrHostPort(listenAddr)
	if err != nil {
		return false
	}
	h := strings.TrimSpace(strings.ToLower(host))
	if h == "" || h == "0.0.0.0" || h == "::" {
		return true
	}
	if h == "localhost" {
		return false
	}
	if ip := net.ParseIP(h); ip != nil {
		return !ip.IsLoopback()
	}
	return true
}
