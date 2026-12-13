package providers

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/local/ai-subtrack/pkgs/subtrack/internal/config"
	"github.com/local/ai-subtrack/pkgs/subtrack/internal/ledger"
)

const (
	defaultCodexBaseURL      = "https://chatgpt.com"
	defaultCodexAuthURL      = "https://auth.openai.com/oauth/authorize"
	defaultCodexTokenURL     = "https://auth.openai.com/oauth/token"
	codexOAuthClientID       = "app_EMoamEEZ73f0CkXaXp7hrann"
	codexOAuthRedirectURI    = "http://localhost:1455/auth/callback"
	codexOAuthListenAddr     = "127.0.0.1:1455"
	codexOAuthScope          = "openid profile email offline_access"
	codexUserAgent           = "codex-cli"
	codexRefreshLeeway       = 5 * time.Minute
	codexManagedCredFilename = "codex.json"
)

// CodexClient polls OpenAI ChatGPT Pro / Codex subscription rate limits from
// GET https://chatgpt.com/backend-api/wham/usage without any CGO dependencies.
type CodexClient struct {
	SyncMode   string
	BaseURL    string
	TokenURL   string
	HTTPClient *http.Client
	Now        func() time.Time

	// Optional test overrides for credential discovery.
	ManagedCredPath string
	CodexCLIPath    string
	PiAuthPath      string
}

// NewCodexClient constructs a Codex subscription usage limits client.
func NewCodexClient(syncMode, baseURL string) *CodexClient {
	mode := strings.ToLower(strings.TrimSpace(syncMode))
	if mode == "" {
		mode = config.DefaultCodexSyncMode
	}
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = defaultCodexBaseURL
	}
	return &CodexClient{
		SyncMode:   mode,
		BaseURL:    base,
		TokenURL:   defaultCodexTokenURL,
		HTTPClient: &http.Client{Timeout: 15 * time.Second},
		Now:        time.Now,
	}
}

// codexManagedCreds is the isolated SubTrack OAuth credential file stored at
// ~/.config/subtrack/auth/codex.json (chmod 0600).
type codexManagedCreds struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	AccountID    string    `json:"account_id,omitempty"`
	Email        string    `json:"email,omitempty"`
	ExpiresAt    time.Time `json:"expires_at,omitempty"`
}

type codexCredential struct {
	AccessToken  string
	RefreshToken string
	AccountID    string
	Email        string
	ExpiresAt    time.Time
	Source       string // "env" | "subtrack_oauth" | "codex_cli" | "pi_agent"
	Managed      bool
	Path         string
}

// SubtrackCodexAuthPath returns ~/.config/subtrack/auth/codex.json.
func SubtrackCodexAuthPath() (string, error) {
	cfgPath, err := config.DefaultConfigPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(cfgPath), "auth", codexManagedCredFilename), nil
}

// FetchUsageLimits polls ChatGPT/Codex subscription usage limits using the first
// available credential (env var, SubTrack OAuth, ~/.codex/auth.json, or ~/.pi/agent/auth.json).
// Returns Configured=false with nil error when disabled or no Codex credentials exist.
func (c *CodexClient) FetchUsageLimits(ctx context.Context) (ledger.CodexUsageLimits, error) {
	var out ledger.CodexUsageLimits
	if c.SyncMode == "off" {
		out.Status = ledger.StatusUnconfigured
		return out, nil
	}

	nowFn := c.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	nowUTC := nowFn().UTC()

	cred, ok := c.discoverCredential()
	if !ok {
		out.Status = ledger.StatusUnconfigured
		return out, nil
	}

	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}

	// Only refresh credentials owned exclusively by SubTrack — never rotate
	// external Codex CLI or Pi refresh tokens.
	if cred.Managed && cred.RefreshToken != "" && !cred.ExpiresAt.IsZero() && nowUTC.Add(codexRefreshLeeway).After(cred.ExpiresAt) {
		if refreshed, rErr := refreshCodexToken(ctx, httpClient, c.tokenURL(), cred.RefreshToken); rErr == nil {
			cred.AccessToken = refreshed.AccessToken
			if refreshed.RefreshToken != "" {
				cred.RefreshToken = refreshed.RefreshToken
			}
			if refreshed.AccountID != "" {
				cred.AccountID = refreshed.AccountID
			}
			if refreshed.Email != "" {
				cred.Email = refreshed.Email
			}
			cred.ExpiresAt = refreshed.ExpiresAt
			_ = saveCodexManagedCreds(cred.Path, codexManagedCreds{
				AccessToken:  cred.AccessToken,
				RefreshToken: cred.RefreshToken,
				AccountID:    cred.AccountID,
				Email:        cred.Email,
				ExpiresAt:    cred.ExpiresAt,
			})
		}
	}

	limits, statusCode, err := c.fetchWhamUsage(ctx, httpClient, cred, nowUTC)
	if err != nil && statusCode == http.StatusUnauthorized && cred.Managed && cred.RefreshToken != "" {
		// Retry once after refreshing SubTrack's own OAuth token.
		refreshed, rErr := refreshCodexToken(ctx, httpClient, c.tokenURL(), cred.RefreshToken)
		if rErr == nil {
			cred.AccessToken = refreshed.AccessToken
			if refreshed.RefreshToken != "" {
				cred.RefreshToken = refreshed.RefreshToken
			}
			if refreshed.AccountID != "" {
				cred.AccountID = refreshed.AccountID
			}
			if refreshed.Email != "" {
				cred.Email = refreshed.Email
			}
			cred.ExpiresAt = refreshed.ExpiresAt
			_ = saveCodexManagedCreds(cred.Path, codexManagedCreds{
				AccessToken:  cred.AccessToken,
				RefreshToken: cred.RefreshToken,
				AccountID:    cred.AccountID,
				Email:        cred.Email,
				ExpiresAt:    cred.ExpiresAt,
			})
			limits, _, err = c.fetchWhamUsage(ctx, httpClient, cred, nowUTC)
		}
	}
	if err != nil {
		if statusCode == http.StatusUnauthorized && !cred.Managed {
			return out, fmt.Errorf("codex %s token expired or unauthorized (run 'subtrack login codex' for auto-refreshing OAuth)", cred.Source)
		}
		return out, err
	}

	limits.Configured = true
	limits.Source = cred.Source
	limits.UpdatedAt = nowUTC
	return limits, nil
}

func (c *CodexClient) tokenURL() string {
	if strings.TrimSpace(c.TokenURL) != "" {
		return c.TokenURL
	}
	return defaultCodexTokenURL
}

func (c *CodexClient) fetchWhamUsage(ctx context.Context, httpClient *http.Client, cred codexCredential, nowUTC time.Time) (ledger.CodexUsageLimits, int, error) {
	var out ledger.CodexUsageLimits
	endpoint := strings.TrimRight(c.BaseURL, "/") + "/backend-api/wham/usage"

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return out, 0, fmt.Errorf("build codex usage request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+cred.AccessToken)
	if cred.AccountID != "" {
		req.Header.Set("ChatGPT-Account-Id", cred.AccountID)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", codexUserAgent)

	resp, err := httpClient.Do(req)
	if err != nil {
		return out, 0, fmt.Errorf("request codex usage: %w", err)
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	_ = resp.Body.Close()
	if readErr != nil {
		return out, resp.StatusCode, fmt.Errorf("read codex usage response: %w", readErr)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return out, resp.StatusCode, fmt.Errorf("codex usage API returned HTTP %d", resp.StatusCode)
	}

	parsed, err := parseWhamUsageResponse(body, nowUTC)
	if err != nil {
		return out, resp.StatusCode, err
	}
	return parsed, resp.StatusCode, nil
}

type whamRateWindow struct {
	UsedPercent        float64 `json:"used_percent"`
	LimitWindowSeconds int     `json:"limit_window_seconds"`
	ResetAfterSeconds  int64   `json:"reset_after_seconds"`
	ResetAt            int64   `json:"reset_at"`
}

type whamRateLimit struct {
	Allowed         *bool           `json:"allowed"`
	LimitReached    bool            `json:"limit_reached"`
	PrimaryWindow   *whamRateWindow `json:"primary_window"`
	SecondaryWindow *whamRateWindow `json:"secondary_window"`
}

type whamAdditionalLimit struct {
	LimitName      string         `json:"limit_name"`
	MeteredFeature string         `json:"metered_feature"`
	RateLimit      *whamRateLimit `json:"rate_limit"`
}

type whamUsagePayload struct {
	PlanType             string          `json:"plan_type"`
	RateLimit            *whamRateLimit  `json:"rate_limit"`
	CodeReviewRateLimit  *whamRateLimit  `json:"code_review_rate_limit"`
	AdditionalRateLimits json.RawMessage `json:"additional_rate_limits"`
}

func parseWhamUsageResponse(body []byte, nowUTC time.Time) (ledger.CodexUsageLimits, error) {
	var payload whamUsagePayload
	if err := json.Unmarshal(body, &payload); err != nil {
		return ledger.CodexUsageLimits{}, fmt.Errorf("decode codex usage json: %w", err)
	}

	allowed := true
	limitReached := false
	windows := make([]ledger.UsageWindow, 0, 4)

	if payload.RateLimit != nil {
		if payload.RateLimit.Allowed != nil {
			allowed = *payload.RateLimit.Allowed
		}
		limitReached = payload.RateLimit.LimitReached
		if payload.RateLimit.PrimaryWindow != nil {
			windows = append(windows, buildCodexWindow("primary", "", payload.RateLimit.PrimaryWindow, nowUTC))
		}
		if payload.RateLimit.SecondaryWindow != nil {
			windows = append(windows, buildCodexWindow("secondary", "", payload.RateLimit.SecondaryWindow, nowUTC))
		}
	}

	if payload.CodeReviewRateLimit != nil && payload.CodeReviewRateLimit.PrimaryWindow != nil {
		w := buildCodexWindow("code_review", "Code Review", payload.CodeReviewRateLimit.PrimaryWindow, nowUTC)
		windows = append(windows, w)
	}

	if len(payload.AdditionalRateLimits) > 0 && string(payload.AdditionalRateLimits) != "null" {
		var extras []whamAdditionalLimit
		if json.Unmarshal(payload.AdditionalRateLimits, &extras) == nil {
			for i, ex := range extras {
				if ex.RateLimit == nil {
					continue
				}
				prefix := strings.TrimSpace(ex.LimitName)
				if prefix == "" {
					prefix = strings.TrimSpace(ex.MeteredFeature)
				}
				if ex.RateLimit.PrimaryWindow != nil {
					lbl := codexWindowLabel(ex.RateLimit.PrimaryWindow.LimitWindowSeconds, "Window")
					if prefix != "" {
						lbl = prefix + " · " + lbl
					}
					windows = append(windows, buildCodexWindow(fmt.Sprintf("extra_%d_primary", i), lbl, ex.RateLimit.PrimaryWindow, nowUTC))
				}
				if ex.RateLimit.SecondaryWindow != nil {
					lbl := codexWindowLabel(ex.RateLimit.SecondaryWindow.LimitWindowSeconds, "Window")
					if prefix != "" {
						lbl = prefix + " · " + lbl
					}
					windows = append(windows, buildCodexWindow(fmt.Sprintf("extra_%d_secondary", i), lbl, ex.RateLimit.SecondaryWindow, nowUTC))
				}
			}
		}
	}

	return ledger.CodexUsageLimits{
		Configured:   true,
		PlanType:     strings.TrimSpace(payload.PlanType),
		Allowed:      allowed,
		LimitReached: limitReached,
		Windows:      windows,
		UpdatedAt:    nowUTC,
	}, nil
}

func buildCodexWindow(id, explicitLabel string, w *whamRateWindow, nowUTC time.Time) ledger.UsageWindow {
	used := math.Max(0, math.Min(100, w.UsedPercent))
	rem := math.Max(0, math.Min(100, 100.0-used))
	lbl := strings.TrimSpace(explicitLabel)
	if lbl == "" {
		lbl = codexWindowLabel(w.LimitWindowSeconds, "Limit")
	}
	var resetAt time.Time
	if w.ResetAt > 0 {
		resetAt = time.Unix(w.ResetAt, 0).UTC()
	} else if w.ResetAfterSeconds > 0 {
		resetAt = nowUTC.Add(time.Duration(w.ResetAfterSeconds) * time.Second)
	}
	return ledger.UsageWindow{
		ID:            id,
		Label:         lbl,
		WindowSeconds: w.LimitWindowSeconds,
		UsedPct:       used,
		RemainingPct:  rem,
		ResetAt:       resetAt,
		Status:        ledger.WindowStatus(used),
	}
}

func codexWindowLabel(seconds int, fallback string) string {
	switch {
	case seconds == 18000:
		return "5h"
	case seconds == 10800:
		return "3h"
	case seconds == 86400:
		return "24h"
	case seconds == 604800:
		return "Weekly"
	case seconds >= 2419200 && seconds <= 2678400:
		return "Monthly"
	case seconds >= 86400:
		return fmt.Sprintf("%dd", seconds/86400)
	case seconds >= 3600:
		return fmt.Sprintf("%dh", seconds/3600)
	case seconds > 0:
		return fmt.Sprintf("%dm", seconds/60)
	default:
		return fallback
	}
}

func (c *CodexClient) discoverCredential() (codexCredential, bool) {
	// 1. Explicit environment variable.
	if tok := strings.TrimSpace(os.Getenv("CODEX_ACCESS_TOKEN")); tok != "" {
		accID := strings.TrimSpace(os.Getenv("CODEX_ACCOUNT_ID"))
		jwtAcc, jwtEmail := parseCodexJWTClaims(tok)
		if accID == "" {
			accID = jwtAcc
		}
		return codexCredential{
			AccessToken: tok,
			AccountID:   accID,
			Email:       jwtEmail,
			Source:      "env",
			Managed:     false,
		}, true
	}

	// 2. SubTrack's own isolated OAuth store (~/.config/subtrack/auth/codex.json).
	managedPath := c.ManagedCredPath
	if managedPath == "" {
		if p, err := SubtrackCodexAuthPath(); err == nil {
			managedPath = p
		}
	}
	if managedPath != "" {
		if cred, ok := readManagedCodexCreds(managedPath); ok {
			return cred, true
		}
	}

	// 3. Codex CLI auth file ($CODEX_HOME/auth.json or ~/.codex/auth.json) — read-only.
	codexPath := c.CodexCLIPath
	if codexPath == "" {
		if codexHome := strings.TrimSpace(os.Getenv("CODEX_HOME")); codexHome != "" {
			codexPath = filepath.Join(codexHome, "auth.json")
		} else if home, err := os.UserHomeDir(); err == nil {
			codexPath = filepath.Join(home, ".codex", "auth.json")
		}
	}
	if codexPath != "" {
		if cred, ok := readCodexCLIAuth(codexPath); ok {
			return cred, true
		}
	}

	// 4. Pi Agent auth file (~/.pi/agent/auth.json -> "openai-codex") — read-only.
	piPath := c.PiAuthPath
	if piPath == "" {
		if home, err := os.UserHomeDir(); err == nil {
			piPath = filepath.Join(home, ".pi", "agent", "auth.json")
		}
	}
	if piPath != "" {
		if cred, ok := readPiCodexAuth(piPath); ok {
			return cred, true
		}
	}

	return codexCredential{}, false
}

func readManagedCodexCreds(path string) (codexCredential, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return codexCredential{}, false
	}
	var saved codexManagedCreds
	if err := json.Unmarshal(data, &saved); err != nil {
		return codexCredential{}, false
	}
	tok := strings.TrimSpace(saved.AccessToken)
	if tok == "" && strings.TrimSpace(saved.RefreshToken) == "" {
		return codexCredential{}, false
	}
	accID := strings.TrimSpace(saved.AccountID)
	email := strings.TrimSpace(saved.Email)
	if tok != "" && (accID == "" || email == "") {
		jwtAcc, jwtEmail := parseCodexJWTClaims(tok)
		if accID == "" {
			accID = jwtAcc
		}
		if email == "" {
			email = jwtEmail
		}
	}
	return codexCredential{
		AccessToken:  tok,
		RefreshToken: strings.TrimSpace(saved.RefreshToken),
		AccountID:    accID,
		Email:        email,
		ExpiresAt:    saved.ExpiresAt,
		Source:       "subtrack_oauth",
		Managed:      true,
		Path:         path,
	}, true
}

func readCodexCLIAuth(path string) (codexCredential, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return codexCredential{}, false
	}
	var parsed struct {
		AccessToken string `json:"access_token"`
		AccountID   string `json:"account_id"`
		Tokens      *struct {
			AccessToken string `json:"access_token"`
			AccountID   string `json:"account_id"`
		} `json:"tokens"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		return codexCredential{}, false
	}
	tok := strings.TrimSpace(parsed.AccessToken)
	accID := strings.TrimSpace(parsed.AccountID)
	if parsed.Tokens != nil {
		if tok == "" {
			tok = strings.TrimSpace(parsed.Tokens.AccessToken)
		}
		if accID == "" {
			accID = strings.TrimSpace(parsed.Tokens.AccountID)
		}
	}
	if tok == "" {
		return codexCredential{}, false
	}
	jwtAcc, jwtEmail := parseCodexJWTClaims(tok)
	if accID == "" {
		accID = jwtAcc
	}
	return codexCredential{
		AccessToken: tok,
		AccountID:   accID,
		Email:       jwtEmail,
		Source:      "codex_cli",
		Managed:     false,
		Path:        path,
	}, true
}

func readPiCodexAuth(path string) (codexCredential, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return codexCredential{}, false
	}
	var root map[string]struct {
		Type      string `json:"type"`
		Access    string `json:"access"`
		AccountID string `json:"accountId"`
		Expires   int64  `json:"expires"`
	}
	if err := json.Unmarshal(data, &root); err != nil {
		return codexCredential{}, false
	}
	entry, ok := root["openai-codex"]
	if !ok {
		return codexCredential{}, false
	}
	tok := strings.TrimSpace(entry.Access)
	if tok == "" {
		return codexCredential{}, false
	}
	accID := strings.TrimSpace(entry.AccountID)
	jwtAcc, jwtEmail := parseCodexJWTClaims(tok)
	if accID == "" {
		accID = jwtAcc
	}
	var exp time.Time
	if entry.Expires > 1_000_000_000_000 {
		exp = time.UnixMilli(entry.Expires).UTC()
	} else if entry.Expires > 0 {
		exp = time.Unix(entry.Expires, 0).UTC()
	}
	return codexCredential{
		AccessToken: tok,
		AccountID:   accID,
		Email:       jwtEmail,
		ExpiresAt:   exp,
		Source:      "pi_agent",
		Managed:     false,
		Path:        path,
	}, true
}

// parseCodexJWTClaims decodes the unverified middle payload segment of a ChatGPT OAuth JWT
// strictly to extract non-secret account_id and email metadata for routing & display.
func parseCodexJWTClaims(token string) (accountID string, email string) {
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return "", ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", ""
	}
	var claims map[string]any
	if err := json.Unmarshal(raw, &claims); err != nil {
		return "", ""
	}
	if authClaim, ok := claims["https://api.openai.com/auth"].(map[string]any); ok {
		if v, ok := authClaim["chatgpt_account_id"].(string); ok {
			accountID = strings.TrimSpace(v)
		}
	}
	if profClaim, ok := claims["https://api.openai.com/profile"].(map[string]any); ok {
		if v, ok := profClaim["email"].(string); ok {
			email = strings.TrimSpace(v)
		}
	}
	if email == "" {
		if v, ok := claims["email"].(string); ok {
			email = strings.TrimSpace(v)
		}
	}
	return accountID, email
}

func saveCodexManagedCreds(path string, creds codexManagedCreds) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create codex auth dir: %w", err)
	}
	payload, err := json.MarshalIndent(creds, "", "  ")
	if err != nil {
		return err
	}
	payload = append(payload, '\n')
	tmpFile, err := os.CreateTemp(filepath.Dir(path), ".codex-auth-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	if _, err := tmpFile.Write(payload); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmpFile.Chmod(0o600); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, path)
}

func refreshCodexToken(ctx context.Context, httpClient *http.Client, tokenURL, refreshToken string) (codexManagedCreds, error) {
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", refreshToken)
	form.Set("client_id", codexOAuthClientID)
	return exchangeCodexTokenForm(ctx, httpClient, tokenURL, form)
}

func exchangeCodexTokenForm(ctx context.Context, httpClient *http.Client, tokenURL string, form url.Values) (codexManagedCreds, error) {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	if strings.TrimSpace(tokenURL) == "" {
		tokenURL = defaultCodexTokenURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return codexManagedCreds{}, fmt.Errorf("build codex token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := httpClient.Do(req)
	if err != nil {
		return codexManagedCreds{}, fmt.Errorf("codex oauth token exchange: %w", err)
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	if readErr != nil {
		return codexManagedCreds{}, fmt.Errorf("read codex oauth token response: %w", readErr)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return codexManagedCreds{}, fmt.Errorf("codex oauth token endpoint returned HTTP %d", resp.StatusCode)
	}

	var parsed struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		IDToken      string `json:"id_token"`
		ExpiresIn    int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return codexManagedCreds{}, fmt.Errorf("decode codex oauth response: %w", err)
	}
	if strings.TrimSpace(parsed.AccessToken) == "" {
		return codexManagedCreds{}, fmt.Errorf("codex oauth response contained empty access_token")
	}

	accID, email := parseCodexJWTClaims(parsed.AccessToken)
	if (accID == "" || email == "") && parsed.IDToken != "" {
		idAcc, idEmail := parseCodexJWTClaims(parsed.IDToken)
		if accID == "" {
			accID = idAcc
		}
		if email == "" {
			email = idEmail
		}
	}
	var exp time.Time
	if parsed.ExpiresIn > 0 {
		exp = time.Now().UTC().Add(time.Duration(parsed.ExpiresIn) * time.Second)
	}

	return codexManagedCreds{
		AccessToken:  strings.TrimSpace(parsed.AccessToken),
		RefreshToken: strings.TrimSpace(parsed.RefreshToken),
		AccountID:    accID,
		Email:        email,
		ExpiresAt:    exp,
	}, nil
}

// RunCodexOAuthLogin runs the official OpenAI Codex OAuth 2.0 PKCE browser sign-in
// on localhost:1455/auth/callback and saves credentials to ~/.config/subtrack/auth/codex.json (chmod 0600).
func RunCodexOAuthLogin(ctx context.Context, stdout io.Writer) (credsPath string, email string, err error) {
	credsPath, err = SubtrackCodexAuthPath()
	if err != nil {
		return "", "", err
	}

	verifierBytes := make([]byte, 32)
	if _, err := rand.Read(verifierBytes); err != nil {
		return "", "", fmt.Errorf("generate PKCE verifier: %w", err)
	}
	codeVerifier := base64.RawURLEncoding.EncodeToString(verifierBytes)
	sum := sha256.Sum256([]byte(codeVerifier))
	codeChallenge := base64.RawURLEncoding.EncodeToString(sum[:])

	stateBytes := make([]byte, 16)
	if _, err := rand.Read(stateBytes); err != nil {
		return "", "", fmt.Errorf("generate OAuth state: %w", err)
	}
	oauthState := hex.EncodeToString(stateBytes)

	ln, err := net.Listen("tcp", codexOAuthListenAddr)
	if err != nil {
		return "", "", fmt.Errorf("bind OAuth callback %s (close other codex logins first): %w", codexOAuthListenAddr, err)
	}

	type cbResult struct {
		code string
		err  error
	}
	resCh := make(chan cbResult, 1)

	mux := http.NewServeMux()
	mux.HandleFunc("/auth/callback", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if errParam := strings.TrimSpace(q.Get("error")); errParam != "" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, "<html><body><h3>AI SubTrack: OpenAI sign-in cancelled</h3><p>You can close this tab.</p></body></html>")
			select {
			case resCh <- cbResult{err: fmt.Errorf("openai oauth error: %s", errParam)}:
			default:
			}
			return
		}
		if q.Get("state") != oauthState {
			http.Error(w, "Invalid OAuth state", http.StatusBadRequest)
			return
		}
		code := strings.TrimSpace(q.Get("code"))
		if code == "" {
			http.Error(w, "Missing authorization code", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<html><body style='font-family:sans-serif;background:#1e1e24;color:#f2f2f7;padding:32px'><h2>Signed in to OpenAI Codex</h2><p>AI SubTrack received your authorization. You can close this browser tab.</p></body></html>")
		select {
		case resCh <- cbResult{code: code}:
		default:
		}
	})

	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		_ = srv.Serve(ln)
	}()
	defer func() {
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer shutCancel()
		_ = srv.Shutdown(shutCtx)
	}()

	params := url.Values{}
	params.Set("response_type", "code")
	params.Set("client_id", codexOAuthClientID)
	params.Set("redirect_uri", codexOAuthRedirectURI)
	params.Set("scope", codexOAuthScope)
	params.Set("code_challenge", codeChallenge)
	params.Set("code_challenge_method", "S256")
	params.Set("state", oauthState)
	params.Set("id_token_add_organizations", "true")
	params.Set("codex_cli_simplified_flow", "true")
	params.Set("originator", "codex_cli_rs")
	authURL := defaultCodexAuthURL + "?" + params.Encode()

	if stdout != nil {
		_, _ = fmt.Fprintf(stdout, "OpenAI Codex login URL:\n%s\n", authURL)
	}
	if opener, lookErr := exec.LookPath("xdg-open"); lookErr == nil {
		cmd := exec.Command(opener, authURL)
		cmd.Stdout = io.Discard
		cmd.Stderr = io.Discard
		_ = cmd.Start()
	}

	var authCode string
	select {
	case <-ctx.Done():
		return "", "", fmt.Errorf("codex oauth login timed out or cancelled")
	case res := <-resCh:
		if res.err != nil {
			return "", "", res.err
		}
		authCode = res.code
	}

	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("client_id", codexOAuthClientID)
	form.Set("code", authCode)
	form.Set("code_verifier", codeVerifier)
	form.Set("redirect_uri", codexOAuthRedirectURI)

	creds, err := exchangeCodexTokenForm(ctx, &http.Client{Timeout: 15 * time.Second}, defaultCodexTokenURL, form)
	if err != nil {
		return "", "", err
	}
	if err := saveCodexManagedCreds(credsPath, creds); err != nil {
		return "", "", err
	}
	return credsPath, creds.Email, nil
}

// LogoutCodex removes only SubTrack's isolated ~/.config/subtrack/auth/codex.json file
// (never touching external ~/.codex/auth.json or ~/.pi/agent/auth.json).
func LogoutCodex() error {
	p, err := SubtrackCodexAuthPath()
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove codex auth file: %w", err)
	}
	return nil
}
