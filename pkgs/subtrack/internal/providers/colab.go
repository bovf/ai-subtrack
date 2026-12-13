package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const defaultColabBaseURL = "https://colab.research.google.com"

var (
	colabBalanceRe     = regexp.MustCompile(`(?i)current\s+balance:\s*([0-9]+(?:\.[0-9]+)?)`)
	colabRateRe        = regexp.MustCompile(`(?i)usage\s+rate:\s*([0-9]+(?:\.[0-9]+)?)`)
	colabAssignmentsRe = regexp.MustCompile(`(?i)active\s+assignments:\s*([0-9]+)`)
)

// ColabClient polls live Google Colab Compute Unit balance via either:
//  1. GET https://colab.research.google.com/tun/m/ccu-info with a Google OAuth token
//     (COLAB_ACCESS_TOKEN, ADC credentials with colaboratory scope, or gcloud)
//  2. Official `colab usage` CLI (google-colab-cli) if installed on PATH
//
// In "manual" mode (or when no Colab auth is configured in "auto" mode), Configured is false
// and local FIFO tracking continues cleanly with zero errors.
type ColabClient struct {
	Mode           string // "auto" (default) or "manual"
	BaseURL        string
	GoogleTokenURL string
	HTTPClient     *http.Client
}

// ColabBalanceResult captures live Colab CCU state from /tun/m/ccu-info or `colab usage`.
type ColabBalanceResult struct {
	Mode                  string
	Configured            bool
	Source                string // "api" | "cli"
	CurrentBalance        float64
	ConsumptionRateHourly float64
	AssignmentsCount      int
}

// NewColabClient constructs a Colab CCU poller.
func NewColabClient(mode string) *ColabClient {
	m := strings.ToLower(strings.TrimSpace(mode))
	if m == "" {
		m = "auto"
	}
	return &ColabClient{
		Mode:           m,
		BaseURL:        defaultColabBaseURL,
		GoogleTokenURL: defaultGoogleTokenURL,
		HTTPClient:     &http.Client{Timeout: 20 * time.Second},
	}
}

type colabCCUInfoResponse struct {
	CurrentBalance        float64 `json:"currentBalance"`
	ConsumptionRateHourly float64 `json:"consumptionRateHourly"`
	AssignmentsCount      int     `json:"assignmentsCount"`
}

// FetchLiveBalance retrieves the user's live Colab CCU balance, hourly burn rate,
// and active runtime count.
func (c *ColabClient) FetchLiveBalance(ctx context.Context) (ColabBalanceResult, error) {
	if c.Mode == "manual" {
		return ColabBalanceResult{Mode: "manual", Configured: false}, nil
	}

	// Strategy 1: Official google-colab-cli (`colab usage`) if installed on PATH.
	if colabBin, err := exec.LookPath("colab"); err == nil {
		res, cliErr := fetchColabViaCLI(ctx, colabBin)
		if cliErr == nil {
			res.Mode = c.Mode
			return res, nil
		}
		// Fall through to direct OAuth API if `colab` exists for another tool or isn't logged in.
	}

	// Strategy 2: Direct GET /tun/m/ccu-info using COLAB_ACCESS_TOKEN, dedicated Colab ADC, or global ADC/gcloud.
	token, _, tokErr := ResolveGoogleAccessToken(ctx, c.HTTPClient, c.GoogleTokenURL, "colab", "COLAB_ACCESS_TOKEN")
	if tokErr != nil {
		return ColabBalanceResult{Mode: c.Mode, Configured: true}, tokErr
	}
	if token == "" {
		return ColabBalanceResult{Mode: c.Mode, Configured: false}, nil
	}

	return c.fetchViaHTTP(ctx, token)
}

func (c *ColabClient) fetchViaHTTP(ctx context.Context, bearerToken string) (ColabBalanceResult, error) {
	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 20 * time.Second}
	}
	baseURL := strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	if baseURL == "" {
		baseURL = defaultColabBaseURL
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/tun/m/ccu-info?authuser=0", nil)
	if err != nil {
		return ColabBalanceResult{Mode: c.Mode, Configured: true}, fmt.Errorf("build colab ccu-info request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+bearerToken)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Colab-Tunnel", "Google")
	req.Header.Set("X-Colab-Client-Agent", "colab-cli")
	req.Header.Set("User-Agent", "ai-subtrack/1.1")

	resp, err := httpClient.Do(req)
	if err != nil {
		return ColabBalanceResult{Mode: c.Mode, Configured: true}, fmt.Errorf("poll colab ccu-info: %w", err)
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	if readErr != nil {
		return ColabBalanceResult{Mode: c.Mode, Configured: true}, fmt.Errorf("read colab ccu-info response: %w", readErr)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet := strings.TrimSpace(string(body))
		if len(snippet) > 200 {
			snippet = snippet[:200] + "..."
		}
		return ColabBalanceResult{Mode: c.Mode, Configured: true}, fmt.Errorf("colab ccu-info returned HTTP %d: %s", resp.StatusCode, snippet)
	}

	cleaned := stripColabXSSI(string(body))
	var parsed colabCCUInfoResponse
	if err := json.Unmarshal([]byte(cleaned), &parsed); err != nil {
		return ColabBalanceResult{Mode: c.Mode, Configured: true}, fmt.Errorf("decode colab ccu-info JSON: %w", err)
	}

	return ColabBalanceResult{
		Mode:                  c.Mode,
		Configured:            true,
		Source:                "api",
		CurrentBalance:        math.Round(math.Max(0, parsed.CurrentBalance)*100) / 100,
		ConsumptionRateHourly: math.Round(math.Max(0, parsed.ConsumptionRateHourly)*100) / 100,
		AssignmentsCount:      parsed.AssignmentsCount,
	}, nil
}

func fetchColabViaCLI(ctx context.Context, colabBin string) (ColabBalanceResult, error) {
	cmd := exec.CommandContext(ctx, colabBin, "usage")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return ColabBalanceResult{}, fmt.Errorf("colab usage failed: %w", err)
	}
	return ParseColabCLIOutput(string(out))
}

// ParseColabCLIOutput parses `colab usage` stdout such as:
// "Current balance: 145.50 compute units, Usage rate: 4.80/hr, Active assignments: 1"
func ParseColabCLIOutput(output string) (ColabBalanceResult, error) {
	balMatch := colabBalanceRe.FindStringSubmatch(output)
	if len(balMatch) < 2 {
		return ColabBalanceResult{}, fmt.Errorf("could not parse balance from colab usage output")
	}
	bal, err := strconv.ParseFloat(balMatch[1], 64)
	if err != nil {
		return ColabBalanceResult{}, fmt.Errorf("invalid balance %q: %w", balMatch[1], err)
	}

	rate := 0.0
	if m := colabRateRe.FindStringSubmatch(output); len(m) >= 2 {
		if v, pErr := strconv.ParseFloat(m[1], 64); pErr == nil {
			rate = v
		}
	}

	assignments := 0
	if m := colabAssignmentsRe.FindStringSubmatch(output); len(m) >= 2 {
		if v, pErr := strconv.Atoi(m[1]); pErr == nil {
			assignments = v
		}
	}

	return ColabBalanceResult{
		Configured:            true,
		Source:                "cli",
		CurrentBalance:        math.Round(math.Max(0, bal)*100) / 100,
		ConsumptionRateHourly: math.Round(math.Max(0, rate)*100) / 100,
		AssignmentsCount:      assignments,
	}, nil
}

func stripColabXSSI(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, ")]}'") {
		trimmed = strings.TrimSpace(trimmed[4:])
	}
	return trimmed
}
