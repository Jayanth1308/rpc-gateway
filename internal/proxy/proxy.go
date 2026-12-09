// Package proxy forwards JSON-RPC requests to a healthy upstream.
//
// Reads are retried on the next healthy upstream when one fails. Anything
// that changes chain state is sent once and never retried: a timeout on
// eth_sendRawTransaction does not mean the transaction was not broadcast, and
// sending it to a second provider can double-submit it.
package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/Jayanth1308/rpc-gateway/internal/config"
	"github.com/Jayanth1308/rpc-gateway/internal/health"
	"github.com/Jayanth1308/rpc-gateway/internal/metrics"
)

const maxBody = 5 << 20 // 5 MiB is plenty for JSON-RPC requests.

// nonRetryable methods change state or create server-side state, so they go
// to exactly one upstream.
var nonRetryable = map[string]bool{
	"eth_sendRawTransaction":          true,
	"eth_sendTransaction":             true,
	"eth_newFilter":                   true,
	"eth_newBlockFilter":              true,
	"eth_newPendingTransactionFilter": true,
	"eth_subscribe":                   true,
}

// Retryable reports whether every call in the request body is safe to send
// to another upstream after a failure. Batches are retryable only if every
// call in them is.
func Retryable(body []byte) bool {
	body = bytes.TrimSpace(body)
	type call struct {
		Method string `json:"method"`
	}
	if len(body) > 0 && body[0] == '[' {
		var calls []call
		if json.Unmarshal(body, &calls) != nil || len(calls) == 0 {
			return false
		}
		for _, c := range calls {
			if nonRetryable[c.Method] {
				return false
			}
		}
		return true
	}
	var c call
	if json.Unmarshal(body, &c) != nil {
		return false
	}
	return !nonRetryable[c.Method]
}

// Handler serves one chain.
type Handler struct {
	Chain   config.Chain
	Checker *health.Checker
	Client  *http.Client
	Metrics *metrics.Metrics
	Log     *slog.Logger
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeRPCError(w, http.StatusMethodNotAllowed, "use POST")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil || len(body) > maxBody {
		writeRPCError(w, http.StatusRequestEntityTooLarge, "request too large")
		return
	}

	candidates := h.Checker.Healthy()
	if len(candidates) == 0 {
		h.Metrics.Requests.WithLabelValues(h.Chain.Name, "none", "no_healthy_upstream").Inc()
		writeRPCError(w, http.StatusServiceUnavailable, "no healthy upstream for "+h.Chain.Name)
		return
	}
	attempts := 1
	if Retryable(body) {
		attempts = min(h.Chain.MaxAttempts, len(candidates))
	}

	var lastErr error
	for i := 0; i < attempts; i++ {
		up := candidates[i]
		if i > 0 {
			h.Metrics.Retries.WithLabelValues(h.Chain.Name).Inc()
		}
		status, respBody, err := h.forward(r.Context(), up, body)
		if err == nil {
			h.Metrics.Requests.WithLabelValues(h.Chain.Name, up.Name, "ok").Inc()
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Upstream", up.Name)
			w.WriteHeader(status)
			_, _ = w.Write(respBody)
			return
		}
		lastErr = err
		h.Metrics.Requests.WithLabelValues(h.Chain.Name, up.Name, "error").Inc()
		h.Log.Warn("upstream failed", "chain", h.Chain.Name, "upstream", up.Name, "attempt", i+1, "err", err)
		if r.Context().Err() != nil {
			return // client went away
		}
	}
	writeRPCError(w, http.StatusBadGateway, "all attempts failed: "+lastErr.Error())
}

var errUpstream = errors.New("upstream error")

// forward sends body to one upstream. 5xx and transport errors count as
// failures; a JSON-RPC error inside a 200 is the node's answer and is passed
// through unchanged.
func (h *Handler) forward(ctx context.Context, up health.Status, body []byte) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, h.Chain.RequestTimeout.Duration)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, up.URL, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	start := time.Now()
	resp, err := h.Client.Do(req)
	h.Metrics.RequestDuration.WithLabelValues(h.Chain.Name, up.Name).Observe(time.Since(start).Seconds())
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return 0, nil, err
	}
	if resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests {
		return 0, nil, errors.Join(errUpstream, errors.New(resp.Status+": "+strings.TrimSpace(string(respBody[:min(len(respBody), 200)]))))
	}
	return resp.StatusCode, respBody, nil
}

func writeRPCError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": "2.0",
		"id":      nil,
		"error":   map[string]any{"code": -32603, "message": msg},
	})
}
