package telemetry

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Server exposes OpenTelemetry metrics in Prometheus format on cAdvisor's port/paths with no web UI.
type Server struct {
	exporter *Exporter
	httpSrv  *http.Server
	mux      *http.ServeMux
}

// NewServer creates a Server wrapping the provided Exporter.
func NewServer(exp *Exporter) *Server {
	cfg := exp.Config()
	mux := http.NewServeMux()

	promHandler := promhttp.HandlerFor(exp.Registry(), promhttp.HandlerOpts{})
	mux.Handle(cfg.MetricsPath, promHandler)

	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})

	indexBody := fmt.Sprintf("dockeretior OpenTelemetry Exporter v%s\nendpoints:\n  %s  Prometheus exposition format\n  /healthz  Health check\n",
		cfg.Version, cfg.MetricsPath)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(indexBody))
	})

	return &Server{
		exporter: exp,
		mux:      mux,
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

// Run starts background telemetry collection and serves HTTP until ctx is canceled.
func (s *Server) Run(ctx context.Context) error {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	go s.exporter.Start(runCtx)

	errCh := make(chan error, 1)
	go func() {
		if err := s.httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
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
