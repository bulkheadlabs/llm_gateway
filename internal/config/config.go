// Package config loads and validates the gateway's YAML configuration.
package config

import (
	"errors"
	"fmt"
	"math"
	"os"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Defaults applied when optional values are omitted.
const (
	DefaultPort           = 8081
	DefaultDBPath         = "./gateway.db"
	DefaultTimeoutSeconds = 30
	// DefaultConnectTimeoutSeconds bounds establishing the TCP connection, so
	// an unreachable provider fails over quickly.
	DefaultConnectTimeoutSeconds = 5
	DefaultMaxBodyBytes          = 1 << 20 // 1 MiB
	VirtualKeyPrefix             = "sk-gw-"
)

// Config is the root of config.yaml.
type Config struct {
	Server      Server              `yaml:"server"`
	Providers   map[string]Provider `yaml:"providers"`
	ModelRoutes map[string]Route    `yaml:"model_routes"`
	VirtualKeys []VirtualKey        `yaml:"virtual_keys"`
}

// Server holds listener, admin and storage settings.
type Server struct {
	Port          int    `yaml:"port"`
	AdminUser     string `yaml:"admin_user"`
	AdminPassword string `yaml:"admin_password"`
	DBPath        string `yaml:"db_path"`
	MaxBodyBytes  int64  `yaml:"max_body_bytes"`
}

// Provider is an OpenAI-compatible upstream.
type Provider struct {
	BaseURL        string `yaml:"base_url"`
	APIKeyEnv      string `yaml:"api_key_env"`
	TimeoutSeconds int    `yaml:"timeout_seconds"`
	// ConnectTimeoutSeconds bounds connecting to the provider (default 5).
	ConnectTimeoutSeconds int `yaml:"connect_timeout_seconds"`
	// StreamUsage (default true) makes the gateway add
	// stream_options.include_usage to streaming requests. Set it to false for
	// providers that reject the field; usage is then estimated unless the
	// client asked for it itself.
	StreamUsage *bool `yaml:"stream_usage"`

	// APIKey is resolved from the APIKeyEnv environment variable at load time.
	// It is never read from YAML and must never be logged.
	APIKey string `yaml:"-"`
}

// Timeout is how long the gateway waits for the provider's response headers,
// and then for each further piece of the body. It does not cap the total
// duration of a response that keeps arriving.
func (p Provider) Timeout() time.Duration {
	return time.Duration(p.TimeoutSeconds) * time.Second
}

// ConnectTimeout returns the provider's connect timeout as a duration.
func (p Provider) ConnectTimeout() time.Duration {
	return time.Duration(p.ConnectTimeoutSeconds) * time.Second
}

// RequestsStreamUsage reports whether streaming requests to this provider ask
// for a final usage chunk.
func (p Provider) RequestsStreamUsage() bool {
	return p.StreamUsage == nil || *p.StreamUsage
}

// Target is one concrete (provider, upstream model) a route can send to.
type Target struct {
	Provider        string  `yaml:"provider"`
	Model           string  `yaml:"model"`
	InputCostPer1M  float64 `yaml:"input_cost_per_1m"`
	OutputCostPer1M float64 `yaml:"output_cost_per_1m"`
}

// CostUSD prices a request at this target's per-1M token prices, rounded to
// 6 decimal places.
func (t Target) CostUSD(promptTokens, completionTokens int) float64 {
	return RoundUSD((float64(promptTokens)*t.InputCostPer1M + float64(completionTokens)*t.OutputCostPer1M) / 1e6)
}

// RoundUSD rounds a USD amount to 6 decimal places, the precision the
// ledger stores.
func RoundUSD(usd float64) float64 {
	return math.Round(usd*1e6) / 1e6
}

// Route maps a logical model alias to a primary target and ordered fallbacks.
type Route struct {
	Primary   *Target  `yaml:"primary"`
	Fallbacks []Target `yaml:"fallbacks"`
}

// Targets returns the primary followed by the fallbacks, in order.
func (r Route) Targets() []Target {
	out := make([]Target, 0, 1+len(r.Fallbacks))
	if r.Primary != nil {
		out = append(out, *r.Primary)
	}
	return append(out, r.Fallbacks...)
}

// VirtualKey is a gateway-issued client credential and its policy.
type VirtualKey struct {
	Name            string   `yaml:"name"`
	Key             string   `yaml:"key"`
	AllowedModels   []string `yaml:"allowed_models"`
	MaxDailyUSD     float64  `yaml:"max_daily_usd"`
	MaxMonthlyUSD   float64  `yaml:"max_monthly_usd"`
	PIIRedaction    bool     `yaml:"pii_redaction"`
	PIIRestore      bool     `yaml:"pii_restore"`
	CacheTTLSeconds int      `yaml:"cache_ttl_seconds"`
}

// Allows reports whether the key may call the given model alias.
func (k VirtualKey) Allows(alias string) bool {
	for _, m := range k.AllowedModels {
		if m == alias {
			return true
		}
	}
	return false
}

// Load reads, defaults, resolves and validates the config at path.
// getenv resolves provider API keys (pass os.Getenv in production).
func Load(path string, getenv func(string) string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config %q: %w", path, err)
	}
	return Parse(data, getenv)
}

// Parse is Load without the file read.
func Parse(data []byte, getenv func(string) string) (*Config, error) {
	var cfg Config
	dec := yaml.NewDecoder(strings.NewReader(string(data)))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	cfg.applyDefaults()
	cfg.resolveKeys(getenv)
	if err := cfg.Validate(getenv); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func (c *Config) applyDefaults() {
	if c.Server.Port == 0 {
		c.Server.Port = DefaultPort
	}
	if c.Server.DBPath == "" {
		c.Server.DBPath = DefaultDBPath
	}
	if c.Server.MaxBodyBytes == 0 {
		c.Server.MaxBodyBytes = DefaultMaxBodyBytes
	}
	for name, p := range c.Providers {
		if p.TimeoutSeconds == 0 {
			p.TimeoutSeconds = DefaultTimeoutSeconds
		}
		if p.ConnectTimeoutSeconds == 0 {
			p.ConnectTimeoutSeconds = DefaultConnectTimeoutSeconds
		}
		p.BaseURL = strings.TrimRight(p.BaseURL, "/")
		c.Providers[name] = p
	}
}

func (c *Config) resolveKeys(getenv func(string) string) {
	for name, p := range c.Providers {
		if p.APIKeyEnv != "" {
			p.APIKey = getenv(p.APIKeyEnv)
		}
		c.Providers[name] = p
	}
}

// Validate checks cross-references and value ranges, returning all problems joined.
func (c *Config) Validate(getenv func(string) string) error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	if c.Server.Port < 1 || c.Server.Port > 65535 {
		add("server.port %d out of range", c.Server.Port)
	}
	if c.Server.MaxBodyBytes < 0 {
		add("server.max_body_bytes must not be negative")
	}

	if len(c.Providers) == 0 {
		add("providers: at least one provider is required")
	}
	for _, name := range sortedKeys(c.Providers) {
		p := c.Providers[name]
		if p.BaseURL == "" {
			add("provider %q: base_url is required", name)
		} else if !strings.HasPrefix(p.BaseURL, "http://") && !strings.HasPrefix(p.BaseURL, "https://") {
			add("provider %q: base_url must start with http:// or https://", name)
		}
		if p.TimeoutSeconds < 0 {
			add("provider %q: timeout_seconds must not be negative", name)
		}
		if p.ConnectTimeoutSeconds < 0 {
			add("provider %q: connect_timeout_seconds must not be negative", name)
		}
		if p.APIKeyEnv != "" && getenv(p.APIKeyEnv) == "" {
			add("provider %q: environment variable %s is not set", name, p.APIKeyEnv)
		}
	}

	if len(c.ModelRoutes) == 0 {
		add("model_routes: at least one route is required")
	}
	for _, alias := range sortedKeys(c.ModelRoutes) {
		r := c.ModelRoutes[alias]
		checkTarget := func(label string, t Target) {
			if _, ok := c.Providers[t.Provider]; !ok {
				add("model route %q %s: unknown provider %q", alias, label, t.Provider)
			}
			if t.Model == "" {
				add("model route %q %s: model is required", alias, label)
			}
			if t.InputCostPer1M < 0 || t.OutputCostPer1M < 0 {
				add("model route %q %s: costs must not be negative", alias, label)
			}
		}
		if r.Primary == nil {
			add("model route %q: primary is required", alias)
		} else {
			checkTarget("primary", *r.Primary)
		}
		for i, t := range r.Fallbacks {
			checkTarget(fmt.Sprintf("fallback %d", i+1), t)
		}
	}

	seenKey := map[string]string{}
	seenName := map[string]bool{}
	for i, k := range c.VirtualKeys {
		label := k.Name
		if label == "" {
			label = fmt.Sprintf("#%d", i)
			add("virtual key %s: name is required", label)
		} else if seenName[k.Name] {
			add("virtual key %q: duplicate name", k.Name)
		}
		seenName[k.Name] = true

		if !strings.HasPrefix(k.Key, VirtualKeyPrefix) || len(k.Key) <= len(VirtualKeyPrefix) {
			add("virtual key %q: key must start with %q", label, VirtualKeyPrefix)
		}
		if prev, dup := seenKey[k.Key]; dup && k.Key != "" {
			add("virtual keys %q and %q: duplicate key", prev, label)
		} else {
			seenKey[k.Key] = label
		}
		for _, m := range k.AllowedModels {
			if _, ok := c.ModelRoutes[m]; !ok {
				add("virtual key %q: allowed_models references unknown route %q", label, m)
			}
		}
		if k.MaxDailyUSD < 0 {
			add("virtual key %q: max_daily_usd must not be negative", label)
		}
		if k.MaxMonthlyUSD < 0 {
			add("virtual key %q: max_monthly_usd must not be negative", label)
		}
		if k.PIIRestore && !k.PIIRedaction {
			add("virtual key %q: pii_restore requires pii_redaction", label)
		}
		if k.CacheTTLSeconds < 0 {
			add("virtual key %q: cache_ttl_seconds must not be negative", label)
		}
	}

	if len(errs) > 0 {
		return fmt.Errorf("invalid config:\n%w", errors.Join(errs...))
	}
	return nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
