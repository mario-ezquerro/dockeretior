package telemetry

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// VersionHeader identifies genuine dockeretior OpenTelemetry HTTP responses.
const VersionHeader = "X-Dockeretior-Version"

// PortInUseError reports that the requested telemetry address is already bound.
type PortInUseError struct {
	RequestedAddr string
	SuggestedAddr string
	Err           error
}

func (e *PortInUseError) Error() string {
	if e.SuggestedAddr != "" {
		return fmt.Sprintf("puerto %s ocupado (puerto libre sugerido: %s): %v", e.RequestedAddr, e.SuggestedAddr, e.Err)
	}
	return fmt.Sprintf("puerto %s ocupado: %v", e.RequestedAddr, e.Err)
}

func (e *PortInUseError) Unwrap() error { return e.Err }

// NormalizeListenAddr accepts empty (":8080"), bare port ("8080"), or host:port ("127.0.0.1:9090").
func NormalizeListenAddr(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return defaultListenAddr, nil
	}
	// Bare numeric port
	if isAllDigits(s) {
		p, err := strconv.Atoi(s)
		if err != nil || p < 1 || p > 65535 {
			return "", fmt.Errorf("puerto inválido %q (debe estar entre 1 y 65535)", raw)
		}
		return fmt.Sprintf(":%d", p), nil
	}
	if strings.HasPrefix(s, "-") {
		return "", fmt.Errorf("puerto inválido %q (debe estar entre 1 y 65535)", raw)
	}
	host, portStr, err := net.SplitHostPort(s)
	if err != nil {
		return "", fmt.Errorf("dirección o puerto inválido %q (usa ej: 8080, :8080 o 127.0.0.1:9090)", raw)
	}
	p, err := strconv.Atoi(portStr)
	if err != nil || p < 1 || p > 65535 {
		return "", fmt.Errorf("puerto inválido %q (debe estar entre 1 y 65535)", portStr)
	}
	if host == "" {
		return fmt.Sprintf(":%d", p), nil
	}
	return net.JoinHostPort(host, strconv.Itoa(p)), nil
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// ExtractPort extracts the numeric TCP port from listenAddr, or 0 if invalid.
func ExtractPort(listenAddr string) int {
	norm, err := NormalizeListenAddr(listenAddr)
	if err != nil {
		return 0
	}
	_, portStr, err := net.SplitHostPort(norm)
	if err != nil {
		return 0
	}
	p, err := strconv.Atoi(portStr)
	if err != nil || p < 1 || p > 65535 {
		return 0
	}
	return p
}

func splitAddrHostPort(addr string) (string, int, error) {
	norm, err := NormalizeListenAddr(addr)
	if err != nil {
		return "", 0, err
	}
	host, portStr, err := net.SplitHostPort(norm)
	if err != nil {
		return "", 0, err
	}
	p, err := strconv.Atoi(portStr)
	if err != nil {
		return "", 0, err
	}
	return host, p, nil
}

func formatHostPort(host string, port int) string {
	if host == "" {
		return fmt.Sprintf(":%d", port)
	}
	return net.JoinHostPort(host, strconv.Itoa(port))
}

func isAddrInUse(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, syscall.EADDRINUSE) {
		return true
	}
	return strings.Contains(strings.ToLower(err.Error()), "address already in use")
}

// IsAddrAvailable checks whether listenAddr can be bound right now.
func IsAddrAvailable(listenAddr string) bool {
	norm, err := NormalizeListenAddr(listenAddr)
	if err != nil {
		return false
	}
	ln, err := net.Listen("tcp", norm)
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}

// FindAvailableAddr probes preferredAddr and subsequent ports to suggest a free TCP address.
func FindAvailableAddr(preferredAddr string, maxAttempts int) (string, error) {
	host, startPort, err := splitAddrHostPort(preferredAddr)
	if err != nil {
		return "", err
	}
	if maxAttempts <= 0 {
		maxAttempts = 100
	}
	limit := min(65535, startPort+maxAttempts)
	for p := startPort; p <= limit; p++ {
		cand := formatHostPort(host, p)
		ln, lErr := net.Listen("tcp", cand)
		if lErr == nil {
			_ = ln.Close()
			return cand, nil
		}
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		return "", fmt.Errorf("no se encontró un puerto libre cerca de %s: %w", preferredAddr, err)
	}
	addr := listenerDisplayAddr(host, ln.Addr())
	_ = ln.Close()
	return addr, nil
}

func listenerDisplayAddr(preferredHost string, addr net.Addr) string {
	tcpAddr, ok := addr.(*net.TCPAddr)
	if !ok {
		return addr.String()
	}
	if preferredHost == "" {
		return fmt.Sprintf(":%d", tcpAddr.Port)
	}
	return net.JoinHostPort(preferredHost, strconv.Itoa(tcpAddr.Port))
}

// ListenWithFallback binds preferredAddr directly (avoiding TOCTOU).
// When the port is busy: if autoFallback is false it returns *PortInUseError with a suggested free address;
// if autoFallback is true it binds the next free port (or ephemeral port if exhausted).
func ListenWithFallback(preferredAddr string, autoFallback bool, maxAttempts int) (net.Listener, string, bool, error) {
	host, startPort, err := splitAddrHostPort(preferredAddr)
	if err != nil {
		return nil, "", false, err
	}
	norm := formatHostPort(host, startPort)

	ln, err := net.Listen("tcp", norm)
	if err == nil {
		return ln, listenerDisplayAddr(host, ln.Addr()), false, nil
	}
	if !isAddrInUse(err) {
		return nil, "", false, err
	}

	if maxAttempts <= 0 {
		maxAttempts = 100
	}
	if !autoFallback {
		suggested, _ := FindAvailableAddr(formatHostPort(host, min(65535, startPort+1)), maxAttempts)
		return nil, "", false, &PortInUseError{
			RequestedAddr: norm,
			SuggestedAddr: suggested,
			Err:           err,
		}
	}

	limit := min(65535, startPort+maxAttempts)
	for p := startPort + 1; p <= limit; p++ {
		cand := formatHostPort(host, p)
		ln2, err2 := net.Listen("tcp", cand)
		if err2 == nil {
			return ln2, listenerDisplayAddr(host, ln2.Addr()), true, nil
		}
		if !isAddrInUse(err2) {
			return nil, "", false, err2
		}
	}

	lnEph, errEph := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if errEph != nil {
		return nil, "", false, fmt.Errorf("puerto %s ocupado y no se pudo asignar un puerto libre: %w", norm, errEph)
	}
	return lnEph, listenerDisplayAddr(host, lnEph.Addr()), true, nil
}

// Server exposes OpenTelemetry metrics in Prometheus format on cAdvisor's port/paths with no web UI.
type Server struct {
	exporter   *Exporter
	webCfg     *WebConfig
	tlsConfig  *tls.Config
	httpSrv    *http.Server
	mux        *http.ServeMux
	mu         sync.RWMutex
	activeAddr string
}

// NewServer creates a Server wrapping the provided Exporter using exp.Config().WebConfig if present.
func NewServer(exp *Exporter) *Server {
	srv, err := NewServerWithWebConfig(exp, exp.Config().WebConfig)
	if err != nil {
		// Fall back only when caller didn't pre-validate via NewServerWithWebConfig.
		srv = newServerUnchecked(exp, nil, nil)
	}
	return srv
}

// NewServerWithWebConfig creates a Server applying Basic Auth (bcrypt) and optional TLS/mTLS from wc.
func NewServerWithWebConfig(exp *Exporter, wc *WebConfig) (*Server, error) {
	if err := ValidateWebConfig(wc); err != nil {
		return nil, err
	}
	tlsCfg, err := wc.BuildTLSConfig()
	if err != nil {
		return nil, err
	}
	return newServerUnchecked(exp, wc, tlsCfg), nil
}

func newServerUnchecked(exp *Exporter, wc *WebConfig, tlsCfg *tls.Config) *Server {
	cfg := exp.Config()
	mux := http.NewServeMux()

	authMode := "none"
	if wc.HasBasicAuth() {
		authMode = "basic"
	}
	tlsMode := "off"
	if tlsCfg != nil {
		tlsMode = "on"
	}

	setHeaders := func(w http.ResponseWriter) {
		w.Header().Set(VersionHeader, cfg.Version)
		w.Header().Set(AuthHeader, authMode)
		w.Header().Set(TLSHeader, tlsMode)
	}

	wrapAuth := func(next http.Handler) http.Handler {
		if !wc.HasBasicAuth() {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				setHeaders(w)
				next.ServeHTTP(w, r)
			})
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			setHeaders(w)
			user, pass, ok := r.BasicAuth()
			if !ok || !wc.VerifyBasicAuth(user, pass) {
				w.Header().Set("WWW-Authenticate", `Basic realm="dockeretior"`)
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte("Unauthorized\n"))
				return
			}
			next.ServeHTTP(w, r)
		})
	}

	promHandler := promhttp.HandlerFor(exp.Registry(), promhttp.HandlerOpts{})
	mux.Handle(cfg.MetricsPath, wrapAuth(promHandler))

	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		setHeaders(w)
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})

	indexBody := fmt.Sprintf("dockeretior OpenTelemetry Exporter v%s\nauth: %s | tls: %s\nendpoints:\n  %s  Prometheus exposition format\n  /healthz  Health check\n",
		cfg.Version, authMode, tlsMode, cfg.MetricsPath)
	mux.Handle("/", wrapAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(indexBody))
	})))

	return &Server{
		exporter:   exp,
		webCfg:     wc,
		tlsConfig:  tlsCfg,
		mux:        mux,
		activeAddr: cfg.ListenAddr,
		httpSrv: &http.Server{
			Addr:              cfg.ListenAddr,
			Handler:           mux,
			ReadHeaderTimeout: 5 * time.Second,
			WriteTimeout:      15 * time.Second,
			IdleTimeout:       60 * time.Second,
		},
	}
}

// Handler returns the underlying HTTP handler (useful for httptest).
func (s *Server) Handler() http.Handler {
	return s.mux
}

// ActiveAddr returns the address currently bound by the server.
func (s *Server) ActiveAddr() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.activeAddr
}

// TLSEnabled reports whether this server serves HTTPS.
func (s *Server) TLSEnabled() bool {
	return s.tlsConfig != nil
}

// AuthEnabled reports whether HTTP Basic Auth is enforced.
func (s *Server) AuthEnabled() bool {
	return s.webCfg.HasBasicAuth()
}

// Serve runs background telemetry collection and serves HTTP(S) on ln until ctx is canceled.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	preferredHost, _, _ := splitAddrHostPort(s.httpSrv.Addr)
	s.mu.Lock()
	s.activeAddr = listenerDisplayAddr(preferredHost, ln.Addr())
	s.mu.Unlock()

	if s.tlsConfig != nil {
		ln = tls.NewListener(ln, s.tlsConfig)
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	go s.exporter.Start(runCtx)

	errCh := make(chan error, 1)
	go func() {
		if err := s.httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		cancel()
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutCancel()
		_ = s.exporter.Shutdown(shutCtx)
		return err
	case <-ctx.Done():
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutCancel()
		err := s.httpSrv.Shutdown(shutCtx)
		expErr := s.exporter.Shutdown(shutCtx)
		return errors.Join(err, expErr)
	}
}

// Run binds the configured ListenAddr and serves HTTP until ctx is canceled.
func (s *Server) Run(ctx context.Context) error {
	ln, err := net.Listen("tcp", s.httpSrv.Addr)
	if err != nil {
		return err
	}
	return s.Serve(ctx, ln)
}
