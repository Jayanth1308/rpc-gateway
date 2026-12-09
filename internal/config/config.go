// Package config loads the gateway configuration: one entry per chain, each
// with the upstream RPC providers it may route to and the health rules that
// decide when an upstream is taken out of rotation.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"time"

	"gopkg.in/yaml.v3"
)

// Config is the whole gateway configuration.
type Config struct {
	Listen        string  `yaml:"listen"`
	MetricsListen string  `yaml:"metrics_listen"`
	Chains        []Chain `yaml:"chains"`
}

// Chain groups the upstreams that serve one network.
type Chain struct {
	Name      string     `yaml:"name"`
	Upstreams []Upstream `yaml:"upstreams"`
	Health    Health     `yaml:"health"`
	// RequestTimeout bounds one proxied call to one upstream.
	RequestTimeout Duration `yaml:"request_timeout"`
	// MaxAttempts is how many upstreams a retryable request may try.
	MaxAttempts int `yaml:"max_attempts"`
}

// Upstream is one RPC provider.
type Upstream struct {
	Name string `yaml:"name"`
	URL  string `yaml:"url"`
}

// Health decides when an upstream is in or out of rotation.
type Health struct {
	Interval Duration `yaml:"interval"`
	Timeout  Duration `yaml:"timeout"`
	// MaxHeadLagBlocks is how far behind the best upstream an upstream may
	// be. Pick it from the staleness clients accept, divided by block time.
	MaxHeadLagBlocks uint64 `yaml:"max_head_lag_blocks"`
	// FailThreshold consecutive failed checks take an upstream out.
	FailThreshold int `yaml:"fail_threshold"`
	// RecoverThreshold consecutive good checks bring it back.
	RecoverThreshold int `yaml:"recover_threshold"`
}

// Duration is a time.Duration that unmarshals from strings like "2s".
type Duration struct{ time.Duration }

// UnmarshalYAML parses a Go duration string.
func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	var s string
	if err := n.Decode(&s); err != nil {
		return err
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("duration %q: %w", s, err)
	}
	d.Duration = v
	return nil
}

var chainName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// Load reads, defaults and validates a config file.
func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(b)
}

// Parse defaults and validates raw YAML. Upstream URLs may reference
// environment variables, e.g. https://eth.example/${PROVIDER_KEY}, so API
// keys stay out of the file.
func Parse(b []byte) (*Config, error) {
	var c Config
	if err := yaml.Unmarshal([]byte(os.ExpandEnv(string(b))), &c); err != nil {
		return nil, err
	}
	c.applyDefaults()
	return &c, c.validate()
}

func (c *Config) applyDefaults() {
	if c.Listen == "" {
		c.Listen = ":8545"
	}
	if c.MetricsListen == "" {
		c.MetricsListen = ":9090"
	}
	for i := range c.Chains {
		ch := &c.Chains[i]
		if ch.Health.Interval.Duration == 0 {
			ch.Health.Interval.Duration = 5 * time.Second
		}
		if ch.Health.Timeout.Duration == 0 {
			ch.Health.Timeout.Duration = 2 * time.Second
		}
		if ch.Health.FailThreshold == 0 {
			ch.Health.FailThreshold = 2
		}
		if ch.Health.RecoverThreshold == 0 {
			ch.Health.RecoverThreshold = 2
		}
		if ch.RequestTimeout.Duration == 0 {
			ch.RequestTimeout.Duration = 10 * time.Second
		}
		if ch.MaxAttempts == 0 {
			ch.MaxAttempts = 2
		}
	}
}

func (c *Config) validate() error {
	var errs []error
	if len(c.Chains) == 0 {
		errs = append(errs, errors.New("no chains configured"))
	}
	seen := map[string]bool{}
	for _, ch := range c.Chains {
		if !chainName.MatchString(ch.Name) {
			errs = append(errs, fmt.Errorf("chain %q: name must be lowercase letters, digits and dashes", ch.Name))
		}
		if seen[ch.Name] {
			errs = append(errs, fmt.Errorf("chain %q: defined twice", ch.Name))
		}
		seen[ch.Name] = true
		if len(ch.Upstreams) == 0 {
			errs = append(errs, fmt.Errorf("chain %q: no upstreams", ch.Name))
		}
		if ch.Health.MaxHeadLagBlocks == 0 {
			errs = append(errs, fmt.Errorf("chain %q: max_head_lag_blocks must be set (staleness budget / block time)", ch.Name))
		}
		names := map[string]bool{}
		for _, u := range ch.Upstreams {
			if u.Name == "" || names[u.Name] {
				errs = append(errs, fmt.Errorf("chain %q: upstream names must be set and unique", ch.Name))
			}
			names[u.Name] = true
			if p, err := url.Parse(u.URL); err != nil || (p.Scheme != "http" && p.Scheme != "https") || p.Host == "" {
				errs = append(errs, fmt.Errorf("chain %q upstream %q: url must be http(s)", ch.Name, u.Name))
			}
		}
	}
	return errors.Join(errs...)
}
