package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/local/ai-subtrack/pkgs/subtrack/internal/config"
	"github.com/local/ai-subtrack/pkgs/subtrack/internal/ledger"
)

const (
	defaultCloudCodeQuotaURL = "https://cloudcode-pa.googleapis.com/v1internal:retrieveUserQuotaSummary"
)

// GoogleAIPlanClient polls Google AI Ultra / Antigravity plan usage limits.
//
// Primary source: official `agy usage --json` CLI (auto-refreshes Google auth).
// Fallback source: POST https://cloudcode-pa.googleapis.com/v1internal:retrieveUserQuotaSummary
// when GOOGLE_AI_ACCESS_TOKEN or ~/.config/subtrack/auth/google_ai ADC is present.
type GoogleAIPlanClient struct {
	SyncMode   string
	AgyBin     string
	QuotaURL   string
	TokenURL   string
	HTTPClient *http.Client
	Now        func() time.Time

	// Optional test hooks.
	RunAgyCmd func(ctx context.Context, bin string) ([]byte, error)
}

// NewGoogleAIPlanClient constructs a Google AI Plan usage limits client.
func NewGoogleAIPlanClient(syncMode, agyBin string) *GoogleAIPlanClient {
	mode := strings.ToLower(strings.TrimSpace(syncMode))
	if mode == "" {
		mode = config.DefaultGoogleAIPlanSyncMode
	}
	return &GoogleAIPlanClient{
		SyncMode:   mode,
		AgyBin:     strings.TrimSpace(agyBin),
		QuotaURL:   defaultCloudCodeQuotaURL,
		TokenURL:   defaultGoogleTokenURL,
		HTTPClient: &http.Client{Timeout: 15 * time.Second},
		Now:        time.Now,
	}
}

// FindAgyBinary locates the `agy` CLI binary across PATH and common NixOS/user locations.
func FindAgyBinary(override string) string {
	if s := strings.TrimSpace(override); s != "" {
		if info, err := os.Stat(s); err == nil && !info.IsDir() {
			return s
		}
		if p, err := exec.LookPath(s); err == nil {
			return p
		}
	}
	if p, err := exec.LookPath("agy"); err == nil {
		return p
	}
	home, _ := os.UserHomeDir()
	user := strings.TrimSpace(os.Getenv("USER"))
	candidates := []string{}
	if home != "" {
		candidates = append(candidates,
			filepath.Join(home, ".nix-profile", "bin", "agy"),
			filepath.Join(home, ".gemini", "antigravity-cli", "bin", "agy"),
			filepath.Join(home, ".local", "bin", "agy"),
		)
	}
	if user != "" {
		candidates = append(candidates, filepath.Join("/etc/profiles/per-user", user, "bin", "agy"))
	}
	candidates = append(candidates, "/run/current-system/sw/bin/agy")

	for _, cand := range candidates {
		if info, err := os.Stat(cand); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return cand
		}
	}
	return ""
}

// FetchPlanLimits queries Google AI Ultra / Antigravity model quota windows.
// Returns Configured=false with nil error when disabled or neither `agy` nor Google AI OAuth is available.
func (c *GoogleAIPlanClient) FetchPlanLimits(ctx context.Context) (ledger.GoogleAIPlanLimits, error) {
	var out ledger.GoogleAIPlanLimits
	if c.SyncMode == "off" {
		out.Status = ledger.StatusUnconfigured
		return out, nil
	}

	nowFn := c.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	nowUTC := nowFn().UTC()

	// 1. Primary path: official `agy usage --json` CLI.
	var agyErr error
	if c.RunAgyCmd != nil {
		raw, err := c.RunAgyCmd(ctx, c.AgyBin)
		if err == nil {
			parsed, pErr := parseGoogleAIQuotaJSON(raw, "agy_cli", nowUTC)
			if pErr == nil {
				return parsed, nil
			}
			agyErr = pErr
		} else {
			agyErr = err
		}
	} else if bin := FindAgyBinary(c.AgyBin); bin != "" {
		raw, err := runAgyUsage(ctx, bin)
		if err == nil {
			parsed, pErr := parseGoogleAIQuotaJSON(raw, "agy_cli", nowUTC)
			if pErr == nil {
				return parsed, nil
			}
			agyErr = pErr
		} else {
			agyErr = err
		}
	}

	// 2. Fallback path: direct Cloud Code Assist retrieveUserQuotaSummary using
	// GOOGLE_AI_ACCESS_TOKEN or dedicated ~/.config/subtrack/auth/google_ai ADC.
	token, tokErr := c.resolveDirectToken(ctx)
	if tokErr != nil && agyErr == nil {
		return out, tokErr
	}
	if token != "" {
		parsed, apiErr := c.fetchCloudCodeQuota(ctx, token, nowUTC)
		if apiErr == nil {
			return parsed, nil
		}
		if agyErr != nil {
			return out, fmt.Errorf("agy usage failed (%v); cloudcode API fallback failed (%v)", agyErr, apiErr)
		}
		return out, apiErr
	}

	if agyErr != nil {
		return out, agyErr
	}

	out.Status = ledger.StatusUnconfigured
	return out, nil
}

func runAgyUsage(ctx context.Context, bin string) ([]byte, error) {
	cmdCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cmdCtx, bin, "usage", "--json")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if msg != "" {
			return nil, fmt.Errorf("agy usage failed: %s", firstLine(msg))
		}
		return nil, fmt.Errorf("agy usage failed: %w", err)
	}
	return stdout.Bytes(), nil
}

func (c *GoogleAIPlanClient) resolveDirectToken(ctx context.Context) (string, error) {
	if tok := strings.TrimSpace(os.Getenv("GOOGLE_AI_ACCESS_TOKEN")); tok != "" {
		return tok, nil
	}
	adcPath, err := SubtrackProviderADCPath("google_ai")
	if err != nil || adcPath == "" {
		return "", nil
	}
	data, err := os.ReadFile(adcPath)
	if err != nil {
		return "", nil
	}
	var adc adcAuthorizedUser
	if err := json.Unmarshal(data, &adc); err != nil ||
		adc.Type != "authorized_user" ||
		adc.ClientID == "" || adc.ClientSecret == "" || adc.RefreshToken == "" {
		return "", nil
	}
	return exchangeGoogleRefreshToken(ctx, c.HTTPClient, c.TokenURL, adc)
}

func (c *GoogleAIPlanClient) fetchCloudCodeQuota(ctx context.Context, accessToken string, nowUTC time.Time) (ledger.GoogleAIPlanLimits, error) {
	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	endpoint := strings.TrimSpace(c.QuotaURL)
	if endpoint == "" {
		endpoint = defaultCloudCodeQuotaURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader("{}"))
	if err != nil {
		return ledger.GoogleAIPlanLimits{}, fmt.Errorf("build cloudcode quota request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := httpClient.Do(req)
	if err != nil {
		return ledger.GoogleAIPlanLimits{}, fmt.Errorf("request cloudcode quota: %w", err)
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	_ = resp.Body.Close()
	if readErr != nil {
		return ledger.GoogleAIPlanLimits{}, fmt.Errorf("read cloudcode quota response: %w", readErr)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ledger.GoogleAIPlanLimits{}, fmt.Errorf("cloudcode quota API returned HTTP %d", resp.StatusCode)
	}
	return parseGoogleAIQuotaJSON(body, "cloudcode_api", nowUTC)
}

type rawGoogleQuotaBucket struct {
	ID                     string   `json:"id"`
	BucketID               string   `json:"bucketId"`
	Name                   string   `json:"name"`
	DisplayName            string   `json:"displayName"`
	Window                 string   `json:"window"`
	RemainingFraction      *float64 `json:"remaining_fraction"`
	RemainingFractionCamel *float64 `json:"remainingFraction"`
	ResetTime              string   `json:"reset_time"`
	ResetTimeCamel         string   `json:"resetTime"`
}

type rawGoogleQuotaGroup struct {
	Name        string                 `json:"name"`
	DisplayName string                 `json:"displayName"`
	Description string                 `json:"description"`
	Buckets     []rawGoogleQuotaBucket `json:"buckets"`
}

type rawGoogleQuotaEnvelope struct {
	Status  string                `json:"status"`
	Groups  []rawGoogleQuotaGroup `json:"groups"`
	Command *struct {
		Name string `json:"name"`
		Data *struct {
			Groups []rawGoogleQuotaGroup `json:"groups"`
		} `json:"data"`
	} `json:"command"`
}

// parseGoogleAIQuotaJSON normalizes both `agy usage --json` output and raw
// `cloudcode-pa.googleapis.com/v1internal:retrieveUserQuotaSummary` responses.
func parseGoogleAIQuotaJSON(raw []byte, source string, nowUTC time.Time) (ledger.GoogleAIPlanLimits, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return ledger.GoogleAIPlanLimits{}, fmt.Errorf("empty google ai quota response")
	}

	var env rawGoogleQuotaEnvelope
	if err := json.Unmarshal(trimmed, &env); err != nil {
		return ledger.GoogleAIPlanLimits{}, fmt.Errorf("decode google ai quota json: %w", err)
	}

	if env.Status != "" && !strings.EqualFold(env.Status, "SUCCESS") {
		return ledger.GoogleAIPlanLimits{}, fmt.Errorf("google ai quota returned status %q", env.Status)
	}

	rawGroups := env.Groups
	if len(rawGroups) == 0 && env.Command != nil && env.Command.Data != nil {
		rawGroups = env.Command.Data.Groups
	}
	if len(rawGroups) == 0 {
		return ledger.GoogleAIPlanLimits{}, fmt.Errorf("google ai quota response contained no model groups")
	}

	groups := make([]ledger.GoogleAIPlanGroup, 0, len(rawGroups))
	for _, rg := range rawGroups {
		gName := strings.TrimSpace(rg.Name)
		if gName == "" {
			gName = strings.TrimSpace(rg.DisplayName)
		}
		if gName == "" {
			gName = "Google AI"
		}

		windows := make([]ledger.UsageWindow, 0, len(rg.Buckets))
		for _, rb := range rg.Buckets {
			bID := strings.TrimSpace(rb.ID)
			if bID == "" {
				bID = strings.TrimSpace(rb.BucketID)
			}
			bName := strings.TrimSpace(rb.Name)
			if bName == "" {
				bName = strings.TrimSpace(rb.DisplayName)
			}
			resetStr := strings.TrimSpace(rb.ResetTime)
			if resetStr == "" {
				resetStr = strings.TrimSpace(rb.ResetTimeCamel)
			}

			var remFrac float64
			switch {
			case rb.RemainingFraction != nil:
				remFrac = *rb.RemainingFraction
			case rb.RemainingFractionCamel != nil:
				remFrac = *rb.RemainingFractionCamel
			case resetStr != "":
				// Proto3 JSON omits zero-valued floats; active resetTime implies 0% remaining.
				remFrac = 0
			default:
				remFrac = 0
			}
			remFrac = math.Max(0, math.Min(1, remFrac))
			remPct := remFrac * 100.0
			usedPct := (1.0 - remFrac) * 100.0

			var resetAt time.Time
			if resetStr != "" {
				if parsed, err := time.Parse(time.RFC3339Nano, resetStr); err == nil {
					resetAt = parsed.UTC()
				} else if parsed, err := time.Parse(time.RFC3339, resetStr); err == nil {
					resetAt = parsed.UTC()
				}
			}

			winLabel, winSecs := normalizeGoogleAIWindow(rb.Window, bName, bID)
			windows = append(windows, ledger.UsageWindow{
				ID:            bID,
				Label:         winLabel,
				Group:         gName,
				WindowSeconds: winSecs,
				UsedPct:       usedPct,
				RemainingPct:  remPct,
				ResetAt:       resetAt,
				Status:        ledger.WindowStatus(usedPct),
			})
		}

		// Always order shorter rolling windows (5h) ahead of weekly limits.
		sort.SliceStable(windows, func(i, j int) bool {
			wi, wj := windows[i].WindowSeconds, windows[j].WindowSeconds
			if wi > 0 && wj > 0 && wi != wj {
				return wi < wj
			}
			return windows[i].Label < windows[j].Label
		})

		if len(windows) > 0 {
			groups = append(groups, ledger.GoogleAIPlanGroup{
				Name:        gName,
				Description: strings.TrimSpace(rg.Description),
				Windows:     windows,
			})
		}
	}

	return ledger.GoogleAIPlanLimits{
		Configured: true,
		Source:     source,
		PlanTier:   "Google AI Ultra",
		Groups:     groups,
		UpdatedAt:  nowUTC,
	}, nil
}

func normalizeGoogleAIWindow(window, name, id string) (label string, secs int) {
	key := strings.ToLower(strings.TrimSpace(window))
	lowerName := strings.ToLower(name + " " + id)
	switch {
	case key == "5h" || strings.Contains(lowerName, "5h") || strings.Contains(lowerName, "five hour"):
		return "5h", 18000
	case key == "weekly" || strings.Contains(lowerName, "weekly") || strings.Contains(lowerName, "7d"):
		return "Weekly", 604800
	case key == "daily" || key == "24h" || strings.Contains(lowerName, "daily") || strings.Contains(lowerName, "24h"):
		return "24h", 86400
	case key == "monthly" || strings.Contains(lowerName, "monthly"):
		return "Monthly", 2592000
	case key != "":
		return key, 0
	case strings.TrimSpace(name) != "":
		return strings.TrimSpace(name), 0
	default:
		return "Limit", 0
	}
}

// RunGoogleAIPlanLogin invokes `agy login` if `agy` is installed so the user can
// authenticate their Google AI Ultra / Antigravity plan limits in one click.
func RunGoogleAIPlanLogin(ctx context.Context, agyOverride string, stdout, stderr io.Writer) error {
	bin := FindAgyBinary(agyOverride)
	if bin == "" {
		return fmt.Errorf("agy CLI not found on PATH; install Antigravity CLI (agy) to sign in to Google AI plan limits")
	}
	cmd := exec.CommandContext(ctx, bin, "login")
	if stdout != nil {
		cmd.Stdout = stdout
	}
	if stderr != nil {
		cmd.Stderr = stderr
	}
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("agy login failed: %w", err)
	}
	return nil
}

func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			if len(t) > 180 {
				return t[:180] + "..."
			}
			return t
		}
	}
	return s
}
