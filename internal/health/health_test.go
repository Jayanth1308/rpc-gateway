package health_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/Jayanth1308/rpc-gateway/internal/config"
	"github.com/Jayanth1308/rpc-gateway/internal/health"
	"github.com/Jayanth1308/rpc-gateway/internal/metrics"
	"github.com/Jayanth1308/rpc-gateway/internal/testnode"
)

func chain(maxLag uint64, ups ...*testnode.Node) config.Chain {
	c := config.Chain{Name: "eth"}
	for i, u := range ups {
		c.Upstreams = append(c.Upstreams, config.Upstream{Name: string(rune('a' + i)), URL: u.URL})
	}
	c.Health = config.Health{
		Timeout:          config.Duration{Duration: time.Second},
		MaxHeadLagBlocks: maxLag,
		FailThreshold:    2,
		RecoverThreshold: 2,
	}
	return c
}

func names(s []health.Status) []string {
	var out []string
	for _, x := range s {
		out = append(out, x.Name)
	}
	return out
}

func TestLaggingUpstreamLeavesAfterThresholdAndRecovers(t *testing.T) {
	a, b := testnode.New(100), testnode.New(100)
	defer a.Close()
	defer b.Close()
	c := health.NewChecker(chain(3, a, b), http.DefaultClient, metrics.New(prometheus.NewRegistry()))
	ctx := context.Background()

	c.CheckOnce(ctx)
	if got := names(c.Healthy()); len(got) != 2 {
		t.Fatalf("both in sync should be healthy, got %v", got)
	}

	a.SetHead(110) // b is now 10 blocks behind, limit is 3
	c.CheckOnce(ctx)
	if got := names(c.Healthy()); len(got) != 2 {
		t.Fatalf("one bad check must not remove an upstream (fail_threshold=2), got %v", got)
	}
	c.CheckOnce(ctx)
	if got := names(c.Healthy()); len(got) != 1 || got[0] != "a" {
		t.Fatalf("after two bad checks only a should remain, got %v", got)
	}

	b.SetHead(110)
	c.CheckOnce(ctx)
	if got := names(c.Healthy()); len(got) != 1 {
		t.Fatalf("one good check must not bring b back (recover_threshold=2), got %v", got)
	}
	c.CheckOnce(ctx)
	if got := names(c.Healthy()); len(got) != 2 {
		t.Fatalf("b should be back after two good checks, got %v", got)
	}
}

func TestLagWithinBudgetStaysHealthy(t *testing.T) {
	a, b := testnode.New(1000), testnode.New(997)
	defer a.Close()
	defer b.Close()
	c := health.NewChecker(chain(3, a, b), http.DefaultClient, metrics.New(prometheus.NewRegistry()))
	c.CheckOnce(context.Background())
	if got := names(c.Healthy()); len(got) != 2 {
		t.Fatalf("3 blocks behind with max 3 is within budget, got %v", got)
	}
}

func TestFailingUpstreamStartsOutOfRotation(t *testing.T) {
	a, b := testnode.New(5), testnode.New(5)
	defer a.Close()
	defer b.Close()
	b.SetFail(true)
	c := health.NewChecker(chain(3, a, b), http.DefaultClient, metrics.New(prometheus.NewRegistry()))
	c.CheckOnce(context.Background())
	if got := names(c.Healthy()); len(got) != 1 || got[0] != "a" {
		t.Fatalf("a failing upstream must not serve on startup, got %v", got)
	}
}

func TestBlockNumberParsesHex(t *testing.T) {
	n := testnode.New(0x1b4)
	defer n.Close()
	h, err := health.BlockNumber(context.Background(), http.DefaultClient, n.URL)
	if err != nil || h != 436 {
		t.Fatalf("got %d, %v", h, err)
	}
}
