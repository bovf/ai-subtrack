package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/local/ai-subtrack/pkgs/subtrack/internal/config"
)

func TestLoadTOMLAndEnvOverrides(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.toml")

	content := `
# Custom configuration
openai_admin_key = "sk-admin-file"
openai_cycle_start_day = 19 # 19th of each month
gcp_billing_mode = "bigquery"
gcp_bq_table = "my-proj.billing.gcp_billing_export_v1_ABC"
terminal_cmd = "kitty -e subtrack -w"

[bar]
show_codex = true
show_gemini = false
show_ring_percent = true
show_colab = true

[colab_gpu_rates]
t4 = 2.0
a100 = 15.5
h100 = 24.0
`
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	t.Setenv("OPENAI_ADMIN_KEY", "sk-admin-env-override")

	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	if cfg.OpenAIAdminKey != "sk-admin-env-override" {
		t.Fatalf("expected env override for OPENAI_ADMIN_KEY, got %q", cfg.OpenAIAdminKey)
	}
	if cfg.OpenAICycleStartDay != 19 {
		t.Fatalf("expected openai_cycle_start_day=19, got %d", cfg.OpenAICycleStartDay)
	}
	if cfg.GCPBillingMode != "bigquery" {
		t.Fatalf("expected gcp_billing_mode=bigquery, got %q", cfg.GCPBillingMode)
	}
	if cfg.GCPBQTable != "my-proj.billing.gcp_billing_export_v1_ABC" {
		t.Fatalf("unexpected gcp_bq_table: %q", cfg.GCPBQTable)
	}
	if cfg.TerminalCmd != "kitty -e subtrack -w" {
		t.Fatalf("unexpected terminal_cmd: %q", cfg.TerminalCmd)
	}
	if cfg.ColabGPURates["t4"] != 2.0 || cfg.ColabGPURates["a100"] != 15.5 || cfg.ColabGPURates["h100"] != 24.0 {
		t.Fatalf("unexpected GPU rates: %+v", cfg.ColabGPURates)
	}
	// Defaults not overridden remain intact.
	if cfg.ColabGPURates["l4"] != 4.8 || cfg.ColabGPURates["g4"] != 6.5 {
		t.Fatalf("expected default l4/g4 rates preserved, got %+v", cfg.ColabGPURates)
	}
	if !cfg.Bar.ShowCodex || cfg.Bar.ShowGemini || !cfg.Bar.ShowRingPercent || !cfg.Bar.ShowColab || cfg.Bar.ShowGCP {
		t.Fatalf("unexpected bar config: %+v", cfg.Bar)
	}
}

func TestLoadMissingFileUsesDefaults(t *testing.T) {
	t.Setenv("OPENAI_ADMIN_KEY", "")
	cfg, err := config.Load(filepath.Join(t.TempDir(), "does-not-exist.toml"))
	if err != nil {
		t.Fatalf("expected missing config to return defaults, got err: %v", err)
	}
	if cfg.TerminalCmd != config.DefaultTerminalCmd {
		t.Fatalf("expected default terminal_cmd %q, got %q", config.DefaultTerminalCmd, cfg.TerminalCmd)
	}
	if cfg.GCPBillingMode != "manual" {
		t.Fatalf("expected manual mode by default, got %q", cfg.GCPBillingMode)
	}
}

func TestInvalidBillingModeRejected(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.toml")
	if err := os.WriteFile(cfgPath, []byte(`gcp_billing_mode = "invalid"`), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if _, err := config.Load(cfgPath); err == nil {
		t.Fatalf("expected error for invalid gcp_billing_mode")
	}
}
