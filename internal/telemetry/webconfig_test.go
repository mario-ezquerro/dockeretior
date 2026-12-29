package telemetry

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func generateTestCert(t *testing.T, cn string, isCA bool, parentCert *x509.Certificate, parentKey *ecdsa.PrivateKey, ipSANs []net.IP, usage []x509.ExtKeyUsage) (certPEM, keyPEM []byte, cert *x509.Certificate, key *ecdsa.PrivateKey) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           usage,
		BasicConstraintsValid: true,
		IsCA:                  isCA,
		IPAddresses:           ipSANs,
	}
	if isCA {
		tmpl.KeyUsage |= x509.KeyUsageCertSign | x509.KeyUsageCRLSign
	}
	signerCert := tmpl
	signerKey := priv
	if parentCert != nil && parentKey != nil {
		signerCert = parentCert
		signerKey = parentKey
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, signerCert, &priv.PublicKey, signerKey)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	return certPEM, keyPEM, parsed, priv
}

func TestLoadWebConfigValidation(t *testing.T) {
	tmp := t.TempDir()

	// Missing explicit file must fail closed
	if _, err := LoadWebConfig(filepath.Join(tmp, "missing.conf")); err == nil {
		t.Fatalf("expected error for missing explicit web config")
	}

	// Plaintext password must be rejected
	plainPath := filepath.Join(tmp, "plain.conf")
	if err := os.WriteFile(plainPath, []byte("basic_auth_users:\n  prometheus: secret123\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadWebConfig(plainPath); err == nil {
		t.Fatalf("expected plaintext password to be rejected")
	}

	// Invalid YAML must be rejected
	badYAML := filepath.Join(tmp, "bad.conf")
	if err := os.WriteFile(badYAML, []byte("basic_auth_users: [\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadWebConfig(badYAML); err == nil {
		t.Fatalf("expected invalid YAML to fail")
	}

	// Partial TLS config must be rejected
	partialTLS := filepath.Join(tmp, "partial_tls.conf")
	if err := os.WriteFile(partialTLS, []byte("tls_server_config:\n  cert_file: /tmp/a.crt\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadWebConfig(partialTLS); err == nil {
		t.Fatalf("expected partial tls_server_config to fail")
	}

	// Valid $2a$ and $2y$ bcrypt hashes must load cleanly
	hashA, err := HashPassword("s3cr3t-pass!")
	if err != nil {
		t.Fatal(err)
	}
	hashY := "$2y$" + strings.TrimPrefix(hashA, "$2a$")
	validPath := filepath.Join(tmp, "valid.conf")
	content := "basic_auth_users:\n  prom_a: \"" + hashA + "\"\n  prom_y: \"" + hashY + "\"\n"
	if err := os.WriteFile(validPath, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	wc, err := LoadWebConfig(validPath)
	if err != nil {
		t.Fatalf("expected valid config to load, got: %v", err)
	}
	if !wc.HasBasicAuth() || wc.UserCount() != 2 {
		t.Fatalf("unexpected auth state: has=%v count=%d", wc.HasBasicAuth(), wc.UserCount())
	}
	if wc.PermissionsWarning() == "" {
		t.Errorf("expected permissions warning for 0644 config containing hashes")
	}
	if !wc.VerifyBasicAuth("prom_a", "s3cr3t-pass!") {
		t.Errorf("expected $2a$ bcrypt verification to pass")
	}
	if !wc.VerifyBasicAuth("prom_y", "s3cr3t-pass!") {
		t.Errorf("expected $2y$ bcrypt verification to pass")
	}
	if wc.VerifyBasicAuth("prom_a", "wrong") || wc.VerifyBasicAuth("unknown", "s3cr3t-pass!") {
		t.Errorf("expected invalid credentials to fail")
	}

	// Commented/empty file disables auth cleanly
	emptyPath := filepath.Join(tmp, "empty.conf")
	if err := os.WriteFile(emptyPath, []byte("# basic_auth_users:\n#   prometheus: \"$2a$10$...\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	emptyWC, err := LoadWebConfig(emptyPath)
	if err != nil {
		t.Fatalf("expected empty config to succeed: %v", err)
	}
	if emptyWC.HasBasicAuth() || emptyWC.HasTLS() {
		t.Errorf("expected auth and tls disabled for empty config")
	}
}

func TestServerBasicAuthBehavior(t *testing.T) {
	ctx := context.Background()
	exp, err := NewExporterWithHostFunc(ctx, Config{ListenAddr: "127.0.0.1:0", Version: "test"}, nil, func() HostSnapshot {
		return HostSnapshot{}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = exp.Shutdown(ctx) }()

	// Open mode (no config)
	openSrv, err := NewServerWithWebConfig(exp, nil)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rec := httptest.NewRecorder()
	openSrv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("open mode /metrics expected 200, got %d", rec.Code)
	}
	if got := rec.Header().Get(AuthHeader); got != "none" {
		t.Errorf("expected %s=none, got %q", AuthHeader, got)
	}

	// Basic Auth mode
	hash, err := HashPassword("my-prom-pass")
	if err != nil {
		t.Fatal(err)
	}
	wc := &WebConfig{BasicAuthUsers: map[string]string{"prometheus": hash}}
	authSrv, err := NewServerWithWebConfig(exp, wc)
	if err != nil {
		t.Fatal(err)
	}

	// Unauthenticated /metrics -> 401 + WWW-Authenticate
	recNoAuth := httptest.NewRecorder()
	authSrv.Handler().ServeHTTP(recNoAuth, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if recNoAuth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without creds, got %d", recNoAuth.Code)
	}
	if !strings.Contains(recNoAuth.Header().Get("WWW-Authenticate"), "Basic") {
		t.Errorf("missing WWW-Authenticate Basic header: %q", recNoAuth.Header().Get("WWW-Authenticate"))
	}
	if got := recNoAuth.Header().Get(AuthHeader); got != "basic" {
		t.Errorf("expected %s=basic, got %q", AuthHeader, got)
	}

	// Wrong password -> 401
	reqBad := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	reqBad.SetBasicAuth("prometheus", "bad-pass")
	recBad := httptest.NewRecorder()
	authSrv.Handler().ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 with bad creds, got %d", recBad.Code)
	}

	// Valid credentials -> 200
	reqOK := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	reqOK.SetBasicAuth("prometheus", "my-prom-pass")
	recOK := httptest.NewRecorder()
	authSrv.Handler().ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid creds, got %d", recOK.Code)
	}

	// /healthz always returns 200 even with Basic Auth enabled
	recHealth := httptest.NewRecorder()
	authSrv.Handler().ServeHTTP(recHealth, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if recHealth.Code != http.StatusOK {
		t.Fatalf("expected /healthz 200, got %d", recHealth.Code)
	}
	if got := recHealth.Header().Get(AuthHeader); got != "basic" {
		t.Errorf("expected /healthz %s=basic, got %q", AuthHeader, got)
	}
}

func TestServerTLSAndMTLS(t *testing.T) {
	tmp := t.TempDir()
	caPEM, _, caCert, caKey := generateTestCert(t, "test-ca", true, nil, nil, nil, nil)
	srvCertPEM, srvKeyPEM, _, _ := generateTestCert(t, "server", false, caCert, caKey, []net.IP{net.ParseIP("127.0.0.1")}, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth})
	cliCertPEM, cliKeyPEM, _, _ := generateTestCert(t, "prometheus-client", false, caCert, caKey, nil, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth})

	caPath := filepath.Join(tmp, "ca.crt")
	srvCertPath := filepath.Join(tmp, "tls.crt")
	srvKeyPath := filepath.Join(tmp, "tls.key")
	_ = os.WriteFile(caPath, caPEM, 0644)
	_ = os.WriteFile(srvCertPath, srvCertPEM, 0644)
	_ = os.WriteFile(srvKeyPath, srvKeyPEM, 0600)

	hash, err := HashPassword("tls-secret")
	if err != nil {
		t.Fatal(err)
	}
	wc := &WebConfig{
		BasicAuthUsers: map[string]string{"prometheus": hash},
		TLSServerConfig: &TLSServerConfig{
			CertFile:       srvCertPath,
			KeyFile:        srvKeyPath,
			ClientCAFile:   caPath,
			ClientAuthType: "RequireAndVerifyClientCert",
			MinVersion:     "TLS12",
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	exp, err := NewExporterWithHostFunc(ctx, Config{ListenAddr: "127.0.0.1:0", Version: "test"}, nil, func() HostSnapshot {
		return HostSnapshot{}
	})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServerWithWebConfig(exp, wc)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ctx, ln) }()

	addr := ln.Addr().String()
	caPool := x509.NewCertPool()
	caPool.AppendCertsFromPEM(caPEM)

	// Without client cert -> TLS handshake fails
	noClientCert := &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{RootCAs: caPool},
		},
	}
	if _, err := noClientCert.Get("https://" + addr + "/healthz"); err == nil {
		t.Fatalf("expected mTLS to reject client without certificate")
	}

	// With valid client cert + Basic Auth -> 200 OK
	cliPair, err := tls.X509KeyPair(cliCertPEM, cliKeyPEM)
	if err != nil {
		t.Fatal(err)
	}
	mtlsClient := &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				RootCAs:      caPool,
				Certificates: []tls.Certificate{cliPair},
			},
		},
	}
	req, _ := http.NewRequest(http.MethodGet, "https://"+addr+"/metrics", nil)
	req.SetBasicAuth("prometheus", "tls-secret")
	resp, err := mtlsClient.Do(req)
	if err != nil {
		t.Fatalf("mTLS request failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 over mTLS+BasicAuth, got %d", resp.StatusCode)
	}
	if got := resp.Header.Get(TLSHeader); got != "on" {
		t.Errorf("expected %s=on, got %q", TLSHeader, got)
	}

	cancel()
	<-errCh
}

func TestUpsertAndRemoveBasicAuthUserPreservesTLSAndMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dockeretior.conf")
	initial := "tls_server_config:\n  cert_file: /etc/dockeretior/tls.crt\n  key_file: /etc/dockeretior/tls.key\n  min_version: TLS13\n"
	if err := os.WriteFile(path, []byte(initial), 0644); err != nil {
		t.Fatal(err)
	}
	hash, err := HashPassword("rotate-me-123")
	if err != nil {
		t.Fatal(err)
	}
	if err := UpsertBasicAuthUser(path, "prometheus", hash); err != nil {
		t.Fatalf("UpsertBasicAuthUser failed: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Errorf("expected 0600 perms, got %o", info.Mode().Perm())
	}
	wc, err := LoadWebConfig(path)
	if err != nil {
		t.Fatalf("LoadWebConfig failed: %v", err)
	}
	if !wc.HasTLS() || wc.TLSServerConfig.MinVersion != "TLS13" {
		t.Errorf("expected TLS config to be preserved, got %+v", wc.TLSServerConfig)
	}
	if !wc.VerifyBasicAuth("prometheus", "rotate-me-123") {
		t.Errorf("expected upserted password to verify")
	}

	removed, err := RemoveBasicAuthUser(path, "prometheus")
	if err != nil || !removed {
		t.Fatalf("expected user removal to succeed (removed=%v, err=%v)", removed, err)
	}
	wc2, err := LoadWebConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if wc2.HasBasicAuth() || !wc2.HasTLS() {
		t.Errorf("expected auth disabled and TLS still present after removal")
	}
}

func TestIsNonLoopbackAddr(t *testing.T) {
	cases := map[string]bool{
		":8080":          true,
		"0.0.0.0:8080":   true,
		"[::]:8080":      true,
		"10.0.0.5:8080":  true,
		"127.0.0.1:8080": false,
		"localhost:8080": false,
		"[::1]:8080":     false,
	}
	for addr, want := range cases {
		if got := IsNonLoopbackAddr(addr); got != want {
			t.Errorf("IsNonLoopbackAddr(%q) = %v, want %v", addr, got, want)
		}
	}
}
