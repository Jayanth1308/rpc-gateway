package proxy_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/Jayanth1308/rpc-gateway/internal/config"
	"github.com/Jayanth1308/rpc-gateway/internal/health"
	"github.com/Jayanth1308/rpc-gateway/internal/metrics"
	"github.com/Jayanth1308/rpc-gateway/internal/proxy"
	"github.com/Jayanth1308/rpc-gateway/internal/testnode"
)

func setup(t *testing.T, nodes ...*testnode.Node) *httptest.Server {
	t.Helper()
	ch := config.Chain{
		Name:           "eth",
		RequestTimeout: config.Duration{Duration: time.Second},
		MaxAttempts:    2,
		Health: config.Health{
			Timeout: config.Duration{Duration: time.Second}, MaxHeadLagBlocks: 3,
			FailThreshold: 2, RecoverThreshold: 2,
		},
	}
	for i, n := range nodes {
		ch.Upstreams = append(ch.Upstreams, config.Upstream{Name: string(rune('a' + i)), URL: n.URL})
	}
	m := metrics.New(prometheus.NewRegistry())
	c := health.NewChecker(ch, http.DefaultClient, m)
	c.CheckOnce(context.Background())
	h := &proxy.Handler{Chain: ch, Checker: c, Client: http.DefaultClient, Metrics: m, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

func post(t *testing.T, url, body string) (*http.Response, string) {
	t.Helper()
	resp, err := http.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

const read = `{"jsonrpc":"2.0","id":7,"method":"eth_getBalance","params":["0x0","latest"]}`
const send = `{"jsonrpc":"2.0","id":8,"method":"eth_sendRawTransaction","params":["0xdead"]}`

func TestReadIsRetriedOnTheNextUpstream(t *testing.T) {
	a, b := testnode.New(10), testnode.New(10)
	defer a.Close()
	defer b.Close()
	srv := setup(t, a, b)
	// Both healthy at check time; now both may be picked first. Break one
	// and make sure the call still succeeds via the other.
	a.SetFail(true)
	resp, body := post(t, srv.URL, read)
	if resp.StatusCode != 200 || !strings.Contains(body, `"result"`) {
		t.Fatalf("read should succeed on the healthy upstream, got %d %s", resp.StatusCode, body)
	}
	if resp.Header.Get("X-Upstream") != "b" {
		t.Fatalf("expected b to answer, got %q", resp.Header.Get("X-Upstream"))
	}
}

func TestSendRawTransactionIsNeverRetried(t *testing.T) {
	a, b := testnode.New(10), testnode.New(10)
	defer a.Close()
	defer b.Close()
	srv := setup(t, a, b)
	a.SetFail(true)
	b.SetFail(true)
	resp, _ := post(t, srv.URL, send)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("want 502, got %d", resp.StatusCode)
	}
	if total := a.Calls("eth_sendRawTransaction") + b.Calls("eth_sendRawTransaction"); total != 1 {
		t.Fatalf("a transaction must reach exactly one upstream, reached %d", total)
	}
}

func TestNoHealthyUpstreamReturns503(t *testing.T) {
	a := testnode.New(10)
	a.SetFail(true)
	defer a.Close()
	srv := setup(t, a)
	resp, body := post(t, srv.URL, read)
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(body, "no healthy upstream") {
		t.Fatalf("got %d %s", resp.StatusCode, body)
	}
}

func TestRetryable(t *testing.T) {
	cases := map[string]bool{
		read:                          true,
		send:                          false,
		`[` + read + `,` + read + `]`: true,
		`[` + read + `,` + send + `]`: false,
		`not json`:                    false,
		`[]`:                          false,
	}
	for body, want := range cases {
		if got := proxy.Retryable([]byte(body)); got != want {
			t.Errorf("Retryable(%.40s) = %v, want %v", body, got, want)
		}
	}
}
