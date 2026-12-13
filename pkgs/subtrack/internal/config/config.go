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
	DefaultOpenAIBaseURL       = "https://api.openai.com"
	DefaultOpenAICycleStartDay = 1
	DefaultGCPBillingMode      = "manual"
	DefaultTerminalCmd         = "foot -e subtrack -w"
)

// Config holds runtime configuration loaded from ~/.config/subtrack/config.toml
// with environment variable overrides.
type Config struct {
	OpenAIAdminKey      string
	OpenAICycleStartDay int
	OpenAIBaseURL       string

	GCPBillingMode   string
	GCPBQTable       string
	GCPCycleStartDay int

	ColabCycleStartDay int
	ColabGPURates      map[string]float64

	TerminalCmd string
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
		OpenAICycleStartDay: DefaultOpenAICycleStartDay,
		OpenAIBaseURL:       DefaultOpenAIBaseURL,
		GCPBillingMode:      DefaultGCPBillingMode,
		GCPCycleStartDay:    1,
		ColabCycleStartDay:  1,
		ColabGPURates:       DefaultGPURates(),
		TerminalCmd:         DefaultTerminalCmd,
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

	if path == "" {
		var err error
		path, err = DefaultConfigPath()
		if err != nil {
			return cfg, err
		}
	}

	data, err := os.ReadFile(path)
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
	if v := strings.TrimSpace(os.Getenv("SUBTRACK_GCP_BILLING_MODE")); v != "" {
		cfg.GCPBillingMode = strings.ToLower(v)
	}
	if v := strings.TrimSpace(os.Getenv("SUBTRACK_GCP_BQ_TABLE")); v != "" {
		cfg.GCPBQTable = v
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
	mode := strings.ToLower(strings.TrimSpace(c.GCPBillingMode))
	if mode == "" {
		mode = DefaultGCPBillingMode
	}
	if mode != "manual" && mode != "bigquery" {
		return fmt.Errorf("gcp_billing_mode must be \"manual\" or \"bigquery\" (got %q)", c.GCPBillingMode)
	}
	c.GCPBillingMode = mode

	if strings.TrimSpace(c.OpenAIBaseURL) == "" {
		c.OpenAIBaseURL = DefaultOpenAIBaseURL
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

# GCP billing mode: "manual" or "bigquery"
gcp_billing_mode = "manual"
gcp_bq_table = ""
gcp_cycle_start_day = 1

colab_cycle_start_day = 1

# Command used by Noctalia Shell to launch the watch TUI
terminal_cmd = "foot -e subtrack -w"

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
		case "colab_cycle_start_day", "colab.cycle_start_day":
			n, err := strconv.Atoi(rawVal)
			if err != nil {
				return fmt.Errorf("line %d: %s: %w", lineNum, fullKey, err)
			}
			cfg.ColabCycleStartDay = n
		case "terminal_cmd":
			s, err := parseTOMLString(rawVal)
			if err != nil {
				return fmt.Errorf("line %d: %s: %w", lineNum, fullKey, err)
			}
			cfg.TerminalCmd = strings.TrimSpace(s)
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
