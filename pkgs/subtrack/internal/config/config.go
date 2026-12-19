package config

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	DefaultOpenAIBaseURL        = "https://api.openai.com"
	DefaultOpenAICycleStartDay  = 1
	DefaultOpenAIMonthlyGrant   = 100.00
	DefaultCodexSyncMode        = "auto"
	DefaultCodexBaseURL         = "https://chatgpt.com"
	DefaultGCPBillingMode       = "manual"
	DefaultGCPMonthlyGrant      = 40.00
	DefaultColabSyncMode        = "auto"
	DefaultColabMonthlyGrant    = 2000.0
	DefaultGoogleAIMonthlyGrant = 10000.0
	DefaultGoogleAIPlanSyncMode = "auto"
	DefaultBridgeAddr           = "127.0.0.1:47821"
	DefaultFlowURL              = "https://labs.google/fx/tools/flow"
	DefaultTerminalCmd          = "foot -e subtrack -w"
	SystemConfigPath            = "/etc/subtrack/config.toml"
)

// BarConfig controls which indicators appear in the Noctalia Shell status bar pill.
type BarConfig struct {
	ShowCodex       bool
	ShowGemini      bool
	ShowRingPercent bool
	ShowOpenAIAPI   bool
	ShowGCP         bool
	ShowColab       bool
	ShowAICredits   bool
	ShowClaimAlerts bool
}

// DefaultBarConfig returns the clean default status bar layout: circular Codex & Gemini limit rings.
func DefaultBarConfig() BarConfig {
	return BarConfig{
		ShowCodex:       true,
		ShowGemini:      true,
		ShowRingPercent: false,
		ShowOpenAIAPI:   false,
		ShowGCP:         false,
		ShowColab:       false,
		ShowAICredits:   false,
		ShowClaimAlerts: true,
	}
}

// Config holds runtime configuration loaded from ~/.config/subtrack/config.toml
// with environment variable overrides.
type Config struct {
	OpenAIAdminKey        string
	OpenAICycleStartDay   int
	OpenAIMonthlyGrantUSD float64
	OpenAIBaseURL         string

	CodexSyncMode string
	CodexBaseURL  string

	GCPBillingMode     string
	GCPBQTable         string
	GCPCycleStartDay   int
	GCPMonthlyGrantUSD float64

	ColabSyncMode        string
	ColabCycleStartDay   int
	ColabMonthlyGrantCCU float64
	ColabGPURates        map[string]float64

	GoogleAICycleStartDay    int
	GoogleAIMonthlyGrantCred float64
	GoogleAIPlanSyncMode     string
	AgyBin                   string

	BridgeAddr  string
	BridgeToken string
	FlowURL     string
	BrowserCmd  string

	TerminalCmd string
	Bar         BarConfig
}

// DefaultGPURates returns the default Colab GPU burn rates in CCU/hour.
func DefaultGPURates() map[string]float64 {
	return map[string]float64{
		"t4":   1.9,
		"l4":   4.8,
		"g4":   6.5,
		"a100": 14.0,
	}
}

// Default returns a Config populated with sensible defaults.
func Default() Config {
	return Config{
		OpenAICycleStartDay:      DefaultOpenAICycleStartDay,
		OpenAIMonthlyGrantUSD:    DefaultOpenAIMonthlyGrant,
		OpenAIBaseURL:            DefaultOpenAIBaseURL,
		CodexSyncMode:            DefaultCodexSyncMode,
		CodexBaseURL:             DefaultCodexBaseURL,
		GCPBillingMode:           DefaultGCPBillingMode,
		GCPCycleStartDay:         1,
		GCPMonthlyGrantUSD:       DefaultGCPMonthlyGrant,
		ColabSyncMode:            DefaultColabSyncMode,
		ColabCycleStartDay:       1,
		ColabMonthlyGrantCCU:     DefaultColabMonthlyGrant,
		ColabGPURates:            DefaultGPURates(),
		GoogleAICycleStartDay:    1,
		GoogleAIMonthlyGrantCred: DefaultGoogleAIMonthlyGrant,
		GoogleAIPlanSyncMode:     DefaultGoogleAIPlanSyncMode,
		BridgeAddr:               DefaultBridgeAddr,
		FlowURL:                  DefaultFlowURL,
		TerminalCmd:              DefaultTerminalCmd,
		Bar:                      DefaultBarConfig(),
	}
}

// DefaultConfigPath resolves ~/.config/subtrack/config.toml (honoring SUBTRACK_CONFIG and XDG_CONFIG_HOME).
func DefaultConfigPath() (string, error) {
	if p := strings.TrimSpace(os.Getenv("SUBTRACK_CONFIG")); p != "" {
		return expandHome(p)
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "subtrack", "config.toml"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".config", "subtrack", "config.toml"), nil
}

// DefaultStateDir resolves ~/.local/state/subtrack (honoring SUBTRACK_STATE_DIR and XDG_STATE_HOME).
func DefaultStateDir() (string, error) {
	if p := strings.TrimSpace(os.Getenv("SUBTRACK_STATE_DIR")); p != "" {
		return expandHome(p)
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_STATE_HOME")); xdg != "" {
		return filepath.Join(xdg, "subtrack"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".local", "state", "subtrack"), nil
}

// DefaultStatePath returns ~/.local/state/subtrack/state.json.
func DefaultStatePath() (string, error) {
	dir, err := DefaultStateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "state.json"), nil
}

// DefaultLedgerPath returns ~/.local/state/subtrack/ledger.json.
func DefaultLedgerPath() (string, error) {
	dir, err := DefaultStateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "ledger.json"), nil
}

// Load reads config from path (or default path if empty). Missing files yield defaults.
// Environment variables override file settings.
func Load(path string) (Config, error) {
	cfg := Default()

	explicitPath := path != "" || strings.TrimSpace(os.Getenv("SUBTRACK_CONFIG")) != ""
	if path == "" {
		var err error
		path, err = DefaultConfigPath()
		if err != nil {
			return cfg, err
		}
	}

	data, err := os.ReadFile(path)
	if err != nil && errors.Is(err, os.ErrNotExist) && !explicitPath {
		if sysData, sysErr := os.ReadFile(SystemConfigPath); sysErr == nil {
			data = sysData
			err = nil
			path = SystemConfigPath
		}
	}
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return cfg, fmt.Errorf("read config %s: %w", path, err)
		}
	} else {
		if err := ParseTOML(string(data), &cfg); err != nil {
			return cfg, fmt.Errorf("parse config %s: %w", path, err)
		}
	}

	applyEnv(&cfg)

	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func applyEnv(cfg *Config) {
	if v := strings.TrimSpace(os.Getenv("OPENAI_ADMIN_KEY")); v != "" {
		cfg.OpenAIAdminKey = v
	}
	if v := strings.TrimSpace(os.Getenv("OPENAI_BASE_URL")); v != "" {
		cfg.OpenAIBaseURL = v
	}
	if v := strings.TrimSpace(os.Getenv("SUBTRACK_CODEX_SYNC_MODE")); v != "" {
		cfg.CodexSyncMode = strings.ToLower(v)
	}
	if v := strings.TrimSpace(os.Getenv("CODEX_BASE_URL")); v != "" {
		cfg.CodexBaseURL = v
	}
	if v := strings.TrimSpace(os.Getenv("SUBTRACK_GCP_BILLING_MODE")); v != "" {
		cfg.GCPBillingMode = strings.ToLower(v)
	}
	if v := strings.TrimSpace(os.Getenv("SUBTRACK_GCP_BQ_TABLE")); v != "" {
		cfg.GCPBQTable = v
	}
	if v := strings.TrimSpace(os.Getenv("SUBTRACK_COLAB_SYNC_MODE")); v != "" {
		cfg.ColabSyncMode = strings.ToLower(v)
	}
	if v := strings.TrimSpace(os.Getenv("SUBTRACK_GOOGLE_AI_PLAN_SYNC_MODE")); v != "" {
		cfg.GoogleAIPlanSyncMode = strings.ToLower(v)
	}
	if v := strings.TrimSpace(os.Getenv("SUBTRACK_AGY_BIN")); v != "" {
		cfg.AgyBin = v
	}
	if v, ok := os.LookupEnv("SUBTRACK_BRIDGE_ADDR"); ok {
		cfg.BridgeAddr = strings.TrimSpace(v)
	}
	if v := strings.TrimSpace(os.Getenv("SUBTRACK_BRIDGE_TOKEN")); v != "" {
		cfg.BridgeToken = v
	}
	if v := strings.TrimSpace(os.Getenv("SUBTRACK_FLOW_URL")); v != "" {
		cfg.FlowURL = v
	}
	if v := strings.TrimSpace(os.Getenv("SUBTRACK_BROWSER_CMD")); v != "" {
		cfg.BrowserCmd = v
	}
	if v := strings.TrimSpace(os.Getenv("SUBTRACK_TERMINAL_CMD")); v != "" {
		cfg.TerminalCmd = v
	}
}

// Validate checks configuration values and applies safe defaults where appropriate.
func (c *Config) Validate() error {
	if c.OpenAICycleStartDay < 1 || c.OpenAICycleStartDay > 28 {
		return fmt.Errorf("openai_cycle_start_day must be between 1 and 28 (got %d)", c.OpenAICycleStartDay)
	}
	if c.GCPCycleStartDay < 1 || c.GCPCycleStartDay > 28 {
		return fmt.Errorf("gcp_cycle_start_day must be between 1 and 28 (got %d)", c.GCPCycleStartDay)
	}
	if c.ColabCycleStartDay < 1 || c.ColabCycleStartDay > 28 {
		return fmt.Errorf("colab_cycle_start_day must be between 1 and 28 (got %d)", c.ColabCycleStartDay)
	}
	if c.GoogleAICycleStartDay < 1 || c.GoogleAICycleStartDay > 28 {
		return fmt.Errorf("google_ai_cycle_start_day must be between 1 and 28 (got %d)", c.GoogleAICycleStartDay)
	}
	if c.OpenAIMonthlyGrantUSD <= 0 {
		return fmt.Errorf("openai_monthly_grant_usd must be positive (got %v)", c.OpenAIMonthlyGrantUSD)
	}
	if c.GCPMonthlyGrantUSD <= 0 {
		return fmt.Errorf("gcp_monthly_grant_usd must be positive (got %v)", c.GCPMonthlyGrantUSD)
	}
	if c.ColabMonthlyGrantCCU <= 0 {
		return fmt.Errorf("colab_monthly_grant_ccu must be positive (got %v)", c.ColabMonthlyGrantCCU)
	}
	if c.GoogleAIMonthlyGrantCred <= 0 {
		return fmt.Errorf("google_ai_monthly_credits must be positive (got %v)", c.GoogleAIMonthlyGrantCred)
	}

	mode := strings.ToLower(strings.TrimSpace(c.GCPBillingMode))
	if mode == "" {
		mode = DefaultGCPBillingMode
	}
	if mode != "manual" && mode != "bigquery" {
		return fmt.Errorf("gcp_billing_mode must be \"manual\" or \"bigquery\" (got %q)", c.GCPBillingMode)
	}
	c.GCPBillingMode = mode

	colabMode := strings.ToLower(strings.TrimSpace(c.ColabSyncMode))
	if colabMode == "" {
		colabMode = DefaultColabSyncMode
	}
	if colabMode != "auto" && colabMode != "manual" {
		return fmt.Errorf("colab_sync_mode must be \"auto\" or \"manual\" (got %q)", c.ColabSyncMode)
	}
	c.ColabSyncMode = colabMode

	codexMode := strings.ToLower(strings.TrimSpace(c.CodexSyncMode))
	if codexMode == "" {
		codexMode = DefaultCodexSyncMode
	}
	if codexMode != "auto" && codexMode != "off" {
		return fmt.Errorf("codex_sync_mode must be \"auto\" or \"off\" (got %q)", c.CodexSyncMode)
	}
	c.CodexSyncMode = codexMode

	if strings.TrimSpace(c.CodexBaseURL) == "" {
		c.CodexBaseURL = DefaultCodexBaseURL
	}

	planMode := strings.ToLower(strings.TrimSpace(c.GoogleAIPlanSyncMode))
	if planMode == "" {
		planMode = DefaultGoogleAIPlanSyncMode
	}
	if planMode != "auto" && planMode != "off" {
		return fmt.Errorf("google_ai_plan_sync_mode must be \"auto\" or \"off\" (got %q)", c.GoogleAIPlanSyncMode)
	}
	c.GoogleAIPlanSyncMode = planMode

	if strings.TrimSpace(c.OpenAIBaseURL) == "" {
		c.OpenAIBaseURL = DefaultOpenAIBaseURL
	}
	if strings.TrimSpace(c.FlowURL) == "" {
		c.FlowURL = DefaultFlowURL
	}
	if strings.TrimSpace(c.TerminalCmd) == "" {
		c.TerminalCmd = DefaultTerminalCmd
	}
	if c.ColabGPURates == nil {
		c.ColabGPURates = DefaultGPURates()
	}
	for gpu, rate := range c.ColabGPURates {
		if rate <= 0 {
			return fmt.Errorf("colab GPU rate for %q must be positive (got %v)", gpu, rate)
		}
	}
	return nil
}

// DefaultTOML returns a commented template for ~/.config/subtrack/config.toml.
func DefaultTOML() string {
	return `# ai-subtrack configuration (~/.config/subtrack/config.toml)
# Environment variable OPENAI_ADMIN_KEY overrides openai_admin_key below.

openai_admin_key = ""
openai_cycle_start_day = 1
openai_monthly_grant_usd = 100

# OpenAI ChatGPT Pro / Codex subscription usage limits ("auto" or "off")
codex_sync_mode = "auto"

# GCP billing mode: "manual" or "bigquery"
gcp_billing_mode = "manual"
gcp_bq_table = ""
gcp_cycle_start_day = 1
gcp_monthly_grant_usd = 40

# Google Colab CCUs (90-day FIFO rollover; "auto" polls colab CLI or /tun/m/ccu-info if authenticated)
colab_sync_mode = "auto"
colab_cycle_start_day = 1
colab_monthly_grant_ccu = 2000

# Google AI Ultra AI Credits for Flow / Whisk / Veo (10,000 for Ultra 5x $99.99/mo; 25,000 for Ultra 20x $199.99/mo)
google_ai_cycle_start_day = 1
google_ai_monthly_credits = 10000

# Google AI Ultra / Antigravity plan quota limits ("auto" polls agy usage --json or Cloud Code API)
google_ai_plan_sync_mode = "auto"

# Localhost browser bridge for 1-click Flow AI Credits & billing sync (works with any $BROWSER)
bridge_addr = "127.0.0.1:47821"
flow_url = "https://labs.google/fx/tools/flow"
browser_cmd = ""

# Command used by Noctalia Shell to launch the watch TUI
terminal_cmd = "foot -e subtrack -w"

# Noctalia status bar display (customizable in AI SubTrack Settings)
[bar]
show_codex = true
show_gemini = true
show_ring_percent = false
show_openai_api = false
show_gcp = false
show_colab = false
show_ai_credits = false
show_claim_alerts = true

# Configurable Google Colab GPU burn rates (CCU / hour)
[colab_gpu_rates]
t4 = 1.9
l4 = 4.8
g4 = 6.5
a100 = 14.0
`
}

// ParseTOML parses a subset of TOML sufficient for subtrack's configuration file
// without external dependencies.
func ParseTOML(content string, cfg *Config) error {
	if cfg.ColabGPURates == nil {
		cfg.ColabGPURates = DefaultGPURates()
	}

	section := ""
	scanner := bufio.NewScanner(strings.NewReader(content))
	lineNum := 0

	for scanner.Scan() {
		lineNum++
		line := stripTOMLComment(scanner.Text())
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.ToLower(strings.TrimSpace(line[1 : len(line)-1]))
			continue
		}

		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			return fmt.Errorf("line %d: expected key = value", lineNum)
		}

		key := strings.ToLower(strings.TrimSpace(line[:eq]))
		rawVal := strings.TrimSpace(line[eq+1:])

		if section == "colab_gpu_rates" || section == "gpu_rates" {
			f, err := strconv.ParseFloat(rawVal, 64)
			if err != nil {
				return fmt.Errorf("line %d: invalid float for %s.%s: %w", lineNum, section, key, err)
			}
			cfg.ColabGPURates[key] = f
			continue
		}

		fullKey := key
		if section != "" {
			fullKey = section + "." + key
		}

		switch fullKey {
		case "openai_admin_key", "openai.admin_key":
			s, err := parseTOMLString(rawVal)
			if err != nil {
				return fmt.Errorf("line %d: %s: %w", lineNum, fullKey, err)
			}
			cfg.OpenAIAdminKey = s
		case "openai_base_url", "openai.base_url":
			s, err := parseTOMLString(rawVal)
			if err != nil {
				return fmt.Errorf("line %d: %s: %w", lineNum, fullKey, err)
			}
			cfg.OpenAIBaseURL = s
		case "openai_cycle_start_day", "openai.cycle_start_day":
			n, err := strconv.Atoi(rawVal)
			if err != nil {
				return fmt.Errorf("line %d: %s: %w", lineNum, fullKey, err)
			}
			cfg.OpenAICycleStartDay = n
		case "openai_monthly_grant_usd", "openai.monthly_grant_usd":
			f, err := strconv.ParseFloat(rawVal, 64)
			if err != nil {
				return fmt.Errorf("line %d: %s: %w", lineNum, fullKey, err)
			}
			cfg.OpenAIMonthlyGrantUSD = f
		case "codex_sync_mode", "codex.sync_mode":
			s, err := parseTOMLString(rawVal)
			if err != nil {
				return fmt.Errorf("line %d: %s: %w", lineNum, fullKey, err)
			}
			cfg.CodexSyncMode = strings.ToLower(strings.TrimSpace(s))
		case "codex_base_url", "codex.base_url":
			s, err := parseTOMLString(rawVal)
			if err != nil {
				return fmt.Errorf("line %d: %s: %w", lineNum, fullKey, err)
			}
			cfg.CodexBaseURL = strings.TrimSpace(s)
		case "gcp_billing_mode", "gcp.billing_mode":
			s, err := parseTOMLString(rawVal)
			if err != nil {
				return fmt.Errorf("line %d: %s: %w", lineNum, fullKey, err)
			}
			cfg.GCPBillingMode = strings.ToLower(strings.TrimSpace(s))
		case "gcp_bq_table", "gcp.bq_table":
			s, err := parseTOMLString(rawVal)
			if err != nil {
				return fmt.Errorf("line %d: %s: %w", lineNum, fullKey, err)
			}
			cfg.GCPBQTable = strings.TrimSpace(s)
		case "gcp_cycle_start_day", "gcp.cycle_start_day":
			n, err := strconv.Atoi(rawVal)
			if err != nil {
				return fmt.Errorf("line %d: %s: %w", lineNum, fullKey, err)
			}
			cfg.GCPCycleStartDay = n
		case "gcp_monthly_grant_usd", "gcp.monthly_grant_usd":
			f, err := strconv.ParseFloat(rawVal, 64)
			if err != nil {
				return fmt.Errorf("line %d: %s: %w", lineNum, fullKey, err)
			}
			cfg.GCPMonthlyGrantUSD = f
		case "colab_sync_mode", "colab.sync_mode":
			s, err := parseTOMLString(rawVal)
			if err != nil {
				return fmt.Errorf("line %d: %s: %w", lineNum, fullKey, err)
			}
			cfg.ColabSyncMode = strings.ToLower(strings.TrimSpace(s))
		case "colab_cycle_start_day", "colab.cycle_start_day":
			n, err := strconv.Atoi(rawVal)
			if err != nil {
				return fmt.Errorf("line %d: %s: %w", lineNum, fullKey, err)
			}
			cfg.ColabCycleStartDay = n
		case "colab_monthly_grant_ccu", "colab.monthly_grant_ccu":
			f, err := strconv.ParseFloat(rawVal, 64)
			if err != nil {
				return fmt.Errorf("line %d: %s: %w", lineNum, fullKey, err)
			}
			cfg.ColabMonthlyGrantCCU = f
		case "google_ai_cycle_start_day", "google_ai.cycle_start_day":
			n, err := strconv.Atoi(rawVal)
			if err != nil {
				return fmt.Errorf("line %d: %s: %w", lineNum, fullKey, err)
			}
			cfg.GoogleAICycleStartDay = n
		case "google_ai_monthly_credits", "google_ai.monthly_credits":
			f, err := strconv.ParseFloat(rawVal, 64)
			if err != nil {
				return fmt.Errorf("line %d: %s: %w", lineNum, fullKey, err)
			}
			cfg.GoogleAIMonthlyGrantCred = f
		case "google_ai_plan_sync_mode", "google_ai.plan_sync_mode":
			s, err := parseTOMLString(rawVal)
			if err != nil {
				return fmt.Errorf("line %d: %s: %w", lineNum, fullKey, err)
			}
			cfg.GoogleAIPlanSyncMode = strings.ToLower(strings.TrimSpace(s))
		case "agy_bin", "google_ai.agy_bin":
			s, err := parseTOMLString(rawVal)
			if err != nil {
				return fmt.Errorf("line %d: %s: %w", lineNum, fullKey, err)
			}
			cfg.AgyBin = strings.TrimSpace(s)
		case "bridge_addr", "bridge.addr":
			s, err := parseTOMLString(rawVal)
			if err != nil {
				return fmt.Errorf("line %d: %s: %w", lineNum, fullKey, err)
			}
			cfg.BridgeAddr = strings.TrimSpace(s)
		case "bridge_token", "bridge.token":
			s, err := parseTOMLString(rawVal)
			if err != nil {
				return fmt.Errorf("line %d: %s: %w", lineNum, fullKey, err)
			}
			cfg.BridgeToken = strings.TrimSpace(s)
		case "flow_url", "bridge.flow_url":
			s, err := parseTOMLString(rawVal)
			if err != nil {
				return fmt.Errorf("line %d: %s: %w", lineNum, fullKey, err)
			}
			cfg.FlowURL = strings.TrimSpace(s)
		case "browser_cmd", "bridge.browser_cmd":
			s, err := parseTOMLString(rawVal)
			if err != nil {
				return fmt.Errorf("line %d: %s: %w", lineNum, fullKey, err)
			}
			cfg.BrowserCmd = strings.TrimSpace(s)
		case "terminal_cmd":
			s, err := parseTOMLString(rawVal)
			if err != nil {
				return fmt.Errorf("line %d: %s: %w", lineNum, fullKey, err)
			}
			cfg.TerminalCmd = strings.TrimSpace(s)
		case "bar.show_codex":
			b, err := strconv.ParseBool(strings.ToLower(rawVal))
			if err != nil {
				return fmt.Errorf("line %d: %s: %w", lineNum, fullKey, err)
			}
			cfg.Bar.ShowCodex = b
		case "bar.show_gemini":
			b, err := strconv.ParseBool(strings.ToLower(rawVal))
			if err != nil {
				return fmt.Errorf("line %d: %s: %w", lineNum, fullKey, err)
			}
			cfg.Bar.ShowGemini = b
		case "bar.show_ring_percent":
			b, err := strconv.ParseBool(strings.ToLower(rawVal))
			if err != nil {
				return fmt.Errorf("line %d: %s: %w", lineNum, fullKey, err)
			}
			cfg.Bar.ShowRingPercent = b
		case "bar.show_openai_api":
			b, err := strconv.ParseBool(strings.ToLower(rawVal))
			if err != nil {
				return fmt.Errorf("line %d: %s: %w", lineNum, fullKey, err)
			}
			cfg.Bar.ShowOpenAIAPI = b
		case "bar.show_gcp":
			b, err := strconv.ParseBool(strings.ToLower(rawVal))
			if err != nil {
				return fmt.Errorf("line %d: %s: %w", lineNum, fullKey, err)
			}
			cfg.Bar.ShowGCP = b
		case "bar.show_colab":
			b, err := strconv.ParseBool(strings.ToLower(rawVal))
			if err != nil {
				return fmt.Errorf("line %d: %s: %w", lineNum, fullKey, err)
			}
			cfg.Bar.ShowColab = b
		case "bar.show_ai_credits":
			b, err := strconv.ParseBool(strings.ToLower(rawVal))
			if err != nil {
				return fmt.Errorf("line %d: %s: %w", lineNum, fullKey, err)
			}
			cfg.Bar.ShowAICredits = b
		case "bar.show_claim_alerts":
			b, err := strconv.ParseBool(strings.ToLower(rawVal))
			if err != nil {
				return fmt.Errorf("line %d: %s: %w", lineNum, fullKey, err)
			}
			cfg.Bar.ShowClaimAlerts = b
		}
	}

	return scanner.Err()
}

func stripTOMLComment(line string) string {
	inDouble := false
	inSingle := false
	escaped := false

	for i := 0; i < len(line); i++ {
		c := line[i]
		if escaped {
			escaped = false
			continue
		}
		if inDouble {
			switch c {
			case '\\':
				escaped = true
			case '"':
				inDouble = false
			}
			continue
		}
		if inSingle {
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		switch c {
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		case '#':
			return line[:i]
		}
	}
	return line
}

func parseTOMLString(raw string) (string, error) {
	if len(raw) >= 2 && raw[0] == '"' && raw[len(raw)-1] == '"' {
		return strconv.Unquote(raw)
	}
	if len(raw) >= 2 && raw[0] == '\'' && raw[len(raw)-1] == '\'' {
		return raw[1 : len(raw)-1], nil
	}
	return "", fmt.Errorf("expected quoted string, got %q", raw)
}

func expandHome(p string) (string, error) {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve home directory: %w", err)
		}
		if p == "~" {
			return home, nil
		}
		return filepath.Join(home, p[2:]), nil
	}
	return p, nil
}
