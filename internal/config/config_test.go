package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const validYAML = `
server:
  port: 8081
  admin_user: "admin"
  admin_password: "changeme"
  db_path: "./gateway.db"

providers:
  openai:
    base_url: "https://api.openai.com/v1/"
    api_key_env: "OPENAI_API_KEY"
    timeout_seconds: 30
  groq:
    base_url: "https://api.groq.com/openai/v1"
    api_key_env: "GROQ_API_KEY"
  local_ollama:
    base_url: "http://localhost:11434/v1"
    api_key_env: ""
    timeout_seconds: 60

model_routes:
  fast-classifier:
    primary: { provider: "groq", model: "llama-3.1-8b-instant", input_cost_per_1m: 0.05, output_cost_per_1m: 0.08 }
    fallbacks:
      - { provider: "openai", model: "gpt-4o-mini", input_cost_per_1m: 0.15, output_cost_per_1m: 0.60 }
      - { provider: "local_ollama", model: "qwen2.5:7b", input_cost_per_1m: 0.00, output_cost_per_1m: 0.00 }

virtual_keys:
  - name: "support-bot-prod"
    key: "sk-gw-support-001"
    allowed_models: ["fast-classifier"]
    max_daily_usd: 5.00
    max_monthly_usd: 100
    pii_redaction: true
    cache_ttl_seconds: 3600
`

func env(vals map[string]string) func(string) string {
	return func(k string) string { return vals[k] }
}

var fullEnv = env(map[string]string{"OPENAI_API_KEY": "sk-openai", "GROQ_API_KEY": "gsk-groq"})

func TestParseValid(t *testing.T) {
	cfg, err := Parse([]byte(validYAML), fullEnv)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if k := cfg.VirtualKeys[0]; k.MaxDailyUSD != 5 || k.MaxMonthlyUSD != 100 {
		t.Errorf("budgets = %v/%v, want 5/100", k.MaxDailyUSD, k.MaxMonthlyUSD)
	}
	if got := len(cfg.Providers); got != 3 {
		t.Errorf("providers = %d, want 3", got)
	}
	if got := cfg.Providers["openai"].BaseURL; got != "https://api.openai.com/v1" {
		t.Errorf("trailing slash not trimmed: %q", got)
	}
	if got := cfg.Providers["openai"].APIKey; got != "sk-openai" {
		t.Errorf("openai key = %q", got)
	}
	if got := cfg.Providers["local_ollama"].APIKey; got != "" {
		t.Errorf("keyless provider got key %q", got)
	}
	if got := cfg.Providers["groq"].TimeoutSeconds; got != DefaultTimeoutSeconds {
		t.Errorf("groq timeout default = %d", got)
	}
	if got := cfg.Providers["groq"].ConnectTimeout(); got != DefaultConnectTimeoutSeconds*time.Second {
		t.Errorf("groq connect timeout default = %v", got)
	}
	r := cfg.ModelRoutes["fast-classifier"]
	if ts := r.Targets(); len(ts) != 3 || ts[0].Provider != "groq" || ts[2].Model != "qwen2.5:7b" {
		t.Errorf("targets = %+v", ts)
	}
	if !cfg.VirtualKeys[0].Allows("fast-classifier") || cfg.VirtualKeys[0].Allows("gpt-4o") {
		t.Error("Allows mismatch")
	}
	if cfg.Server.MaxBodyBytes != DefaultMaxBodyBytes {
		t.Errorf("max body default = %d", cfg.Server.MaxBodyBytes)
	}
}

func TestDefaults(t *testing.T) {
	y := strings.Replace(validYAML, "  port: 8081\n", "", 1)
	y = strings.Replace(y, `  db_path: "./gateway.db"`+"\n", "", 1)
	cfg, err := Parse([]byte(y), fullEnv)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.Port != 8081 || cfg.Server.DBPath != "./gateway.db" {
		t.Errorf("defaults not applied: %+v", cfg.Server)
	}
}

func TestLoadMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nope.yaml")
	_, err := Load(path, fullEnv)
	if err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("error should name missing path, got %v", err)
	}
}

func TestLoadFromFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(validYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path, fullEnv); err != nil {
		t.Fatal(err)
	}
}

func TestExampleConfigIsValid(t *testing.T) {
	cfg, err := Load(filepath.Join("..", "..", "config.example.yaml"), fullEnv)
	if err != nil {
		t.Fatalf("config.example.yaml no longer loads: %v", err)
	}
	if k := cfg.VirtualKeys[0]; !k.PIIRedaction || k.PIIRestore {
		t.Errorf("example key PII flags = redaction %v restore %v", k.PIIRedaction, k.PIIRestore)
	}
}

func TestValidationFailures(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(string) string
		env     func(string) string
		wantErr []string
	}{
		{
			name:    "missing env var",
			env:     env(map[string]string{"GROQ_API_KEY": "x"}),
			wantErr: []string{`provider "openai"`, "OPENAI_API_KEY"},
		},
		{
			name: "unknown provider in route",
			mutate: func(s string) string {
				return strings.Replace(s, `provider: "openai", model`, `provider: "foo", model`, 1)
			},
			wantErr: []string{`"fast-classifier"`, `unknown provider "foo"`},
		},
		{
			name: "missing primary",
			mutate: func(s string) string {
				return strings.Replace(s, `    primary: { provider: "groq", model: "llama-3.1-8b-instant", input_cost_per_1m: 0.05, output_cost_per_1m: 0.08 }`+"\n", "", 1)
			},
			wantErr: []string{"primary is required"},
		},
		{
			name: "negative cost",
			mutate: func(s string) string {
				return strings.Replace(s, "input_cost_per_1m: 0.05", "input_cost_per_1m: -1", 1)
			},
			wantErr: []string{"costs must not be negative"},
		},
		{
			name: "bad key prefix",
			mutate: func(s string) string {
				return strings.Replace(s, `"sk-gw-support-001"`, `"sk-support-001"`, 1)
			},
			wantErr: []string{`must start with "sk-gw-"`},
		},
		{
			name: "duplicate key",
			mutate: func(s string) string {
				return s + `
  - name: "other-bot"
    key: "sk-gw-support-001"
    allowed_models: ["fast-classifier"]
`
			},
			wantErr: []string{`"support-bot-prod"`, `"other-bot"`, "duplicate key"},
		},
		{
			name: "unknown allowed model",
			mutate: func(s string) string {
				return strings.Replace(s, `allowed_models: ["fast-classifier"]`, `allowed_models: ["gpt-4o"]`, 1)
			},
			wantErr: []string{`unknown route "gpt-4o"`},
		},
		{
			name: "restore without redaction",
			mutate: func(s string) string {
				return strings.Replace(s, "pii_redaction: true", "pii_redaction: false\n    pii_restore: true", 1)
			},
			wantErr: []string{"pii_restore requires pii_redaction"},
		},
		{
			name: "negative monthly budget",
			mutate: func(s string) string {
				return strings.Replace(s, "max_monthly_usd: 100", "max_monthly_usd: -1", 1)
			},
			wantErr: []string{`"support-bot-prod"`, "max_monthly_usd must not be negative"},
		},
		{
			name: "bad base url",
			mutate: func(s string) string {
				return strings.Replace(s, `"http://localhost:11434/v1"`, `"localhost:11434/v1"`, 1)
			},
			wantErr: []string{`provider "local_ollama"`, "base_url"},
		},
		{
			name: "unknown yaml field",
			mutate: func(s string) string {
				return strings.Replace(s, "server:\n", "server:\n  prot: 1\n", 1)
			},
			wantErr: []string{"prot"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			y := validYAML
			if tc.mutate != nil {
				y = tc.mutate(y)
			}
			e := fullEnv
			if tc.env != nil {
				e = tc.env
			}
			_, err := Parse([]byte(y), e)
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			for _, want := range tc.wantErr {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not contain %q", err, want)
				}
			}
		})
	}
}

func TestTargetCostUSD(t *testing.T) {
	cases := []struct {
		name      string
		in, out   int
		inP, outP float64
		want      float64
	}{
		{"spec example", 1000, 200, 0.15, 0.60, 0.00027},
		{"millions", 1_000_000, 500_000, 0.15, 0.60, 0.45},
		{"free local model", 12345, 6789, 0, 0, 0},
		{"rounds below half a micro-dollar to 0", 1, 0, 0.4, 0, 0},
		{"rounds half up to 6 decimals", 3, 0, 0.5, 0, 0.000002},
	}
	for _, c := range cases {
		got := Target{InputCostPer1M: c.inP, OutputCostPer1M: c.outP}.CostUSD(c.in, c.out)
		if got != c.want {
			t.Errorf("%s: CostUSD(%d, %d) at %v/%v = %v, want %v", c.name, c.in, c.out, c.inP, c.outP, got, c.want)
		}
	}
}
