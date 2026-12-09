// Package metrics holds the gateway's Prometheus metrics.
package metrics

import "github.com/prometheus/client_golang/prometheus"

// Metrics are registered once and shared by the health checker and proxy.
type Metrics struct {
	Requests        *prometheus.CounterVec
	RequestDuration *prometheus.HistogramVec
	Retries         *prometheus.CounterVec
	UpstreamHealthy *prometheus.GaugeVec
	UpstreamHead    *prometheus.GaugeVec
	UpstreamLag     *prometheus.GaugeVec
	HealthyCount    *prometheus.GaugeVec
}

// New creates and registers the metrics on reg.
func New(reg prometheus.Registerer) *Metrics {
	m := &Metrics{
		Requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "rpcgw_requests_total",
			Help: "Proxied JSON-RPC requests by chain, upstream and outcome.",
		}, []string{"chain", "upstream", "outcome"}),
		RequestDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "rpcgw_upstream_request_duration_seconds",
			Help:    "Latency of one proxied call to one upstream.",
			Buckets: []float64{.01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10},
		}, []string{"chain", "upstream"}),
		Retries: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "rpcgw_retries_total",
			Help: "Requests retried on another upstream after a failure.",
		}, []string{"chain"}),
		UpstreamHealthy: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "rpcgw_upstream_healthy",
			Help: "1 if the upstream is in rotation, 0 if not.",
		}, []string{"chain", "upstream"}),
		UpstreamHead: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "rpcgw_upstream_head_block",
			Help: "Latest block number reported by the upstream.",
		}, []string{"chain", "upstream"}),
		UpstreamLag: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "rpcgw_upstream_head_lag_blocks",
			Help: "Blocks behind the best upstream of the same chain.",
		}, []string{"chain", "upstream"}),
		HealthyCount: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "rpcgw_chain_healthy_upstreams",
			Help: "Upstreams currently in rotation for the chain.",
		}, []string{"chain"}),
	}
	reg.MustRegister(m.Requests, m.RequestDuration, m.Retries, m.UpstreamHealthy, m.UpstreamHead, m.UpstreamLag, m.HealthyCount)
	return m
}
