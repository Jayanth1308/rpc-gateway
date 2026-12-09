// Package health polls each upstream's head block and decides which
// upstreams are in rotation.
//
// An upstream leaves rotation after FailThreshold consecutive bad checks,
// where a bad check is an error, a timeout, or a head more than
// MaxHeadLagBlocks behind the best upstream of the same chain. It comes back
// after RecoverThreshold consecutive good checks, so one lucky response does
// not flap it back in.
package health

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Jayanth1308/rpc-gateway/internal/config"
	"github.com/Jayanth1308/rpc-gateway/internal/metrics"
)

// Status is a point-in-time view of one upstream.
type Status struct {
	Name      string        `json:"name"`
	URL       string        `json:"-"`
	Healthy   bool          `json:"healthy"`
	Head      uint64        `json:"head"`
	Lag       uint64        `json:"lag"`
	Latency   time.Duration `json:"latency_ns"`
	LastError string        `json:"last_error,omitempty"`
}

type upstreamState struct {
	cfg       config.Upstream
	healthy   bool
	head      uint64
	lag       uint64
	latency   time.Duration
	lastErr   string
	failRun   int
	okRun     int
	everKnown bool
}

// Checker tracks the health of every upstream of one chain.
type Checker struct {
	chain  config.Chain
	client *http.Client
	m      *metrics.Metrics

	mu        sync.RWMutex
	upstreams []*upstreamState
}

// NewChecker starts every upstream as unknown (out of rotation) until the
// first round of checks completes.
func NewChecker(chain config.Chain, client *http.Client, m *metrics.Metrics) *Checker {
	c := &Checker{chain: chain, client: client, m: m}
	for _, u := range chain.Upstreams {
		c.upstreams = append(c.upstreams, &upstreamState{cfg: u})
	}
	return c
}

// Run checks every interval until ctx is cancelled.
func (c *Checker) Run(ctx context.Context) {
	c.CheckOnce(ctx)
	t := time.NewTicker(c.chain.Health.Interval.Duration)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			c.CheckOnce(ctx)
		}
	}
}

type probe struct {
	head    uint64
	latency time.Duration
	err     error
}

// CheckOnce probes all upstreams in parallel and updates their state.
func (c *Checker) CheckOnce(ctx context.Context) {
	results := make([]probe, len(c.upstreams))
	var wg sync.WaitGroup
	for i, u := range c.upstreams {
		wg.Add(1)
		go func(i int, url string) {
			defer wg.Done()
			pctx, cancel := context.WithTimeout(ctx, c.chain.Health.Timeout.Duration)
			defer cancel()
			start := time.Now()
			head, err := BlockNumber(pctx, c.client, url)
			results[i] = probe{head: head, latency: time.Since(start), err: err}
		}(i, u.cfg.URL)
	}
	wg.Wait()

	var best uint64
	for _, r := range results {
		if r.err == nil && r.head > best {
			best = r.head
		}
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	healthy := 0
	for i, u := range c.upstreams {
		r := results[i]
		good := r.err == nil
		u.lastErr = ""
		if r.err != nil {
			u.lastErr = r.err.Error()
		} else {
			u.head, u.latency = r.head, r.latency
			u.lag = best - r.head
			if u.lag > c.chain.Health.MaxHeadLagBlocks {
				good = false
				u.lastErr = fmt.Sprintf("head %d is %d blocks behind best %d", r.head, u.lag, best)
			}
		}
		u.apply(good, c.chain.Health)
		if u.healthy {
			healthy++
		}
		labels := []string{c.chain.Name, u.cfg.Name}
		c.m.UpstreamHealthy.WithLabelValues(labels...).Set(b2f(u.healthy))
		c.m.UpstreamHead.WithLabelValues(labels...).Set(float64(u.head))
		c.m.UpstreamLag.WithLabelValues(labels...).Set(float64(u.lag))
	}
	c.m.HealthyCount.WithLabelValues(c.chain.Name).Set(float64(healthy))
}

// apply moves the state machine one step. The first check decides directly,
// so a fresh gateway does not wait FailThreshold rounds to start serving.
func (u *upstreamState) apply(good bool, h config.Health) {
	if !u.everKnown {
		u.everKnown = true
		u.healthy = good
		if good {
			u.okRun = 1
		} else {
			u.failRun = 1
		}
		return
	}
	if good {
		u.okRun++
		u.failRun = 0
		if !u.healthy && u.okRun >= h.RecoverThreshold {
			u.healthy = true
		}
		return
	}
	u.failRun++
	u.okRun = 0
	if u.healthy && u.failRun >= h.FailThreshold {
		u.healthy = false
	}
}

// Healthy returns the in-rotation upstreams, fastest first.
func (c *Checker) Healthy() []Status {
	c.mu.RLock()
	defer c.mu.RUnlock()
	var out []Status
	for _, u := range c.upstreams {
		if u.healthy {
			out = append(out, u.status())
		}
	}
	sortByLatency(out)
	return out
}

// All returns every upstream, for the status endpoint.
func (c *Checker) All() []Status {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]Status, 0, len(c.upstreams))
	for _, u := range c.upstreams {
		out = append(out, u.status())
	}
	return out
}

func (u *upstreamState) status() Status {
	return Status{Name: u.cfg.Name, URL: u.cfg.URL, Healthy: u.healthy, Head: u.head, Lag: u.lag, Latency: u.latency, LastError: u.lastErr}
}

func sortByLatency(s []Status) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j].Latency < s[j-1].Latency; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

func b2f(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

// BlockNumber calls eth_blockNumber on url.
func BlockNumber(ctx context.Context, client *http.Client, url string) (uint64, error) {
	body := []byte(`{"jsonrpc":"2.0","id":1,"method":"eth_blockNumber","params":[]}`)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("http %d", resp.StatusCode)
	}
	var out struct {
		Result string `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&out); err != nil {
		return 0, fmt.Errorf("decode: %w", err)
	}
	if out.Error != nil {
		return 0, fmt.Errorf("rpc error: %s", out.Error.Message)
	}
	return strconv.ParseUint(strings.TrimPrefix(out.Result, "0x"), 16, 64)
}
