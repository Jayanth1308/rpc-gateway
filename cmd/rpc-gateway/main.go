// Command rpc-gateway is a health-aware JSON-RPC gateway for blockchain RPC
// providers. Each chain is served at /<chain>; requests go only to upstreams
// that answer and are close to the best head.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/Jayanth1308/rpc-gateway/internal/config"
	"github.com/Jayanth1308/rpc-gateway/internal/health"
	"github.com/Jayanth1308/rpc-gateway/internal/metrics"
	"github.com/Jayanth1308/rpc-gateway/internal/proxy"
)

func main() {
	cfgPath := flag.String("config", "config.yaml", "path to the gateway config")
	flag.Parse()
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		log.Error("config", "err", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	reg := prometheus.NewRegistry()
	reg.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	m := metrics.New(reg)
	client := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 64, IdleConnTimeout: 90 * time.Second}}

	mux := http.NewServeMux()
	checkers := map[string]*health.Checker{}
	for _, ch := range cfg.Chains {
		c := health.NewChecker(ch, client, m)
		checkers[ch.Name] = c
		go c.Run(ctx)
		mux.Handle("POST /"+ch.Name, &proxy.Handler{Chain: ch, Checker: c, Client: client, Metrics: m, Log: log})
	}
	// Live: the process is up. Ready: every chain has at least one upstream.
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		for name, c := range checkers {
			if len(c.Healthy()) == 0 {
				http.Error(w, "no healthy upstream for "+name, http.StatusServiceUnavailable)
				return
			}
		}
		_, _ = w.Write([]byte("ready\n"))
	})
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, _ *http.Request) {
		out := map[string][]health.Status{}
		for name, c := range checkers {
			out[name] = c.All()
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	})

	servers := []*http.Server{
		{Addr: cfg.Listen, Handler: mux, ReadHeaderTimeout: 5 * time.Second},
		{Addr: cfg.MetricsListen, Handler: promhttp.HandlerFor(reg, promhttp.HandlerOpts{}), ReadHeaderTimeout: 5 * time.Second},
	}
	for _, s := range servers {
		go func(s *http.Server) {
			log.Info("listening", "addr", s.Addr)
			if err := s.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Error("server", "addr", s.Addr, "err", err)
				stop()
			}
		}(s)
	}

	<-ctx.Done()
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, s := range servers {
		_ = s.Shutdown(shutdown)
	}
	log.Info("stopped")
}
