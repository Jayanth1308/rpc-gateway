package config_test

import (
	"strings"
	"testing"
	"time"

	"github.com/Jayanth1308/rpc-gateway/internal/config"
)

func TestDefaultsAndEnvExpansion(t *testing.T) {
	t.Setenv("ETH_KEY", "secret123")
	c, err := config.Parse([]byte(`
chains:
  - name: ethereum
    health: {max_head_lag_blocks: 3}
    upstreams:
      - {name: p1, url: "https://eth.example/${ETH_KEY}"}
`))
	if err != nil {
		t.Fatal(err)
	}
	ch := c.Chains[0]
	if ch.Upstreams[0].URL != "https://eth.example/secret123" {
		t.Fatalf("env not expanded: %s", ch.Upstreams[0].URL)
	}
	if ch.Health.Interval.Duration != 5*time.Second || ch.MaxAttempts != 2 || c.Listen != ":8545" {
		t.Fatalf("defaults not applied: %+v", ch)
	}
}

func TestValidationCollectsAllErrors(t *testing.T) {
	_, err := config.Parse([]byte(`
chains:
  - name: Eth Main
    upstreams:
      - {name: p1, url: "ftp://x"}
      - {name: p1, url: "https://y"}
`))
	if err == nil {
		t.Fatal("expected errors")
	}
	for _, want := range []string{"lowercase", "max_head_lag_blocks", "unique", "http(s)"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in: %v", want, err)
		}
	}
}

func TestExampleConfigIsValid(t *testing.T) {
	if _, err := config.Load("../../examples/config.yaml"); err != nil {
		t.Fatal(err)
	}
}
