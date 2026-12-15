package bootstrap

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/pprof"
	"time"

	"frametide/internal/platform/monitor"
)

// Explicit muxes keep profiling out of the API and the scrape endpoint.
func serveDiagnostics(m *monitor.Metrics, addr string, profile bool) (func(), error) {
	var servers []*http.Server
	stop := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		for _, srv := range servers {
			if err := srv.Shutdown(ctx); err != nil {
				_ = srv.Close()
			}
		}
	}
	start := func(addr string, handler http.Handler) error {
		listener, err := net.Listen("tcp", addr)
		if err != nil {
			return err
		}
		srv := &http.Server{Handler: handler, ReadHeaderTimeout: 3 * time.Second, IdleTimeout: 30 * time.Second}
		servers = append(servers, srv)
		slog.Info("diagnostic listener", "addr", listener.Addr())
		go func() {
			if err := srv.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
				slog.Error("diagnostic listener stopped", "error", err)
			}
		}()
		return nil
	}
	if err := start(addr, m.Handler()); err != nil {
		return nil, err
	}
	if profile {
		mux := http.NewServeMux()
		mux.HandleFunc("GET /debug/pprof/", pprof.Index)
		mux.HandleFunc("GET /debug/pprof/profile", pprof.Profile)
		mux.HandleFunc("GET /debug/pprof/trace", pprof.Trace)
		if err := start("127.0.0.1:6060", mux); err != nil {
			stop()
			return nil, err
		}
	}
	return stop, nil
}
