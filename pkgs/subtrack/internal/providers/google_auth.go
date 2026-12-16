package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/local/ai-subtrack/pkgs/subtrack/internal/config"
)

const (
	defaultGoogleTokenURL    = "https://oauth2.googleapis.com/token"
	defaultGoogleUserInfoURL = "https://www.googleapis.com/oauth2/v3/userinfo"

	ColabOAuthScopes = "openid,https://www.googleapis.com/auth/cloud-platform,https://www.googleapis.com/auth/userinfo.email,https://www.googleapis.com/auth/colaboratory"
	GCPOAuthScopes   = "openid,https://www.googleapis.com/auth/cloud-platform,https://www.googleapis.com/auth/userinfo.email,https://www.googleapis.com/auth/bigquery.readonly,https://www.googleapis.com/auth/cloud-billing.readonly"
)

// ProviderAuthState represents the persisted sign-in status for one OAuth provider
// (written to ~/.local/state/subtrack/auth_status.json for the Noctalia Settings UI).
type ProviderAuthState struct {
	State      string    `json:"state"` // "disconnected" | "pending" | "connected" | "error"
	Email      string    `json:"email,omitempty"`
	Detail     string    `json:"detail,omitempty"`
	Error      string    `json:"error,omitempty"`
	UpdatedAt  time.Time `json:"updated_at"`
	CredsPath  string    `json:"creds_path,omitempty"`
	Discovered string    `json:"discovered_bq_table,omitempty"`
	Managed    bool      `json:"managed,omitempty"`
}

// AuthStatusFile aggregates OAuth / CLI connection status for Colab, GCP, Codex, and Google AI Plan.
type AuthStatusFile struct {
	UpdatedAt time.Time         `json:"updated_at"`
	Colab     ProviderAuthState `json:"colab"`
	GCP       ProviderAuthState `json:"gcp"`
	Codex     ProviderAuthState `json:"codex"`
	GoogleAI  ProviderAuthState `json:"google_ai"`
}

// adcAuthorizedUser matches application_default_credentials.json produced by
// `gcloud auth application-default login`.
type adcAuthorizedUser struct {
	Type         string `json:"type"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	RefreshToken string `json:"refresh_token"`
}

// SubtrackAuthDir returns ~/.config/subtrack/auth/<provider> (for "colab" or "gcp").
func SubtrackAuthDir(provider string) (string, error) {
	cfgPath, err := config.DefaultConfigPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(cfgPath), "auth", strings.ToLower(strings.TrimSpace(provider))), nil
}

// SubtrackProviderADCPath returns ~/.config/subtrack/auth/<provider>/application_default_credentials.json.
func SubtrackProviderADCPath(provider string) (string, error) {
	dir, err := SubtrackAuthDir(provider)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "application_default_credentials.json"), nil
}

// AuthStatusPath returns ~/.local/state/subtrack/auth_status.json.
func AuthStatusPath(stateDir string) (string, error) {
	if strings.TrimSpace(stateDir) != "" {
		return filepath.Join(stateDir, "auth_status.json"), nil
	}
	dir, err := config.DefaultStateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "auth_status.json"), nil
}

// GlobalGoogleADCPath locates the system/user gcloud Application Default Credentials JSON file.
func GlobalGoogleADCPath() string {
	if p := strings.TrimSpace(os.Getenv("GOOGLE_APPLICATION_CREDENTIALS")); p != "" {
		return p
	}
	if cfgDir := strings.TrimSpace(os.Getenv("CLOUDSDK_CONFIG")); cfgDir != "" {
		return filepath.Join(cfgDir, "application_default_credentials.json")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "gcloud", "application_default_credentials.json")
}

// ResolveGoogleAccessToken obtains an OAuth2 access token using zero-CGO standard paths:
//  1. Explicit env var(s) (e.g. COLAB_ACCESS_TOKEN or GCP_ACCESS_TOKEN)
//  2. Dedicated per-provider ADC JSON (~/.config/subtrack/auth/<provider>/application_default_credentials.json)
//  3. Global Google ADC JSON ($GOOGLE_APPLICATION_CREDENTIALS or ~/.config/gcloud/application_default_credentials.json)
//  4. `gcloud auth application-default print-access-token` / `gcloud auth print-access-token`
//
// Returns ("", "", nil) when no Google credentials are configured so callers can fall back cleanly.
func ResolveGoogleAccessToken(ctx context.Context, httpClient *http.Client, tokenURL, provider string, envVars ...string) (token string, source string, err error) {
	for _, envName := range envVars {
		if v := strings.TrimSpace(os.Getenv(envName)); v != "" {
			return v, "env:" + envName, nil
		}
	}

	candidatePaths := make([]string, 0, 2)
	if strings.TrimSpace(provider) != "" {
		if p, pErr := SubtrackProviderADCPath(provider); pErr == nil && p != "" {
			candidatePaths = append(candidatePaths, p)
		}
	}
	if globalPath := GlobalGoogleADCPath(); globalPath != "" {
		candidatePaths = append(candidatePaths, globalPath)
	}

	for _, adcPath := range candidatePaths {
		if data, readErr := os.ReadFile(adcPath); readErr == nil {
			var adc adcAuthorizedUser
			if jErr := json.Unmarshal(data, &adc); jErr == nil &&
				adc.Type == "authorized_user" &&
				adc.ClientID != "" &&
				adc.ClientSecret != "" &&
				adc.RefreshToken != "" {
				tok, exErr := exchangeGoogleRefreshToken(ctx, httpClient, tokenURL, adc)
				if exErr != nil {
					return "", "adc:" + adcPath, exErr
				}
				return tok, "adc:" + adcPath, nil
			}
		}
	}

	if gcloudPath, lookErr := exec.LookPath("gcloud"); lookErr == nil {
		for _, subArgs := range [][]string{
			{"auth", "application-default", "print-access-token"},
			{"auth", "print-access-token"},
		} {
			cmd := exec.CommandContext(ctx, gcloudPath, subArgs...)
			out, runErr := cmd.Output()
			if runErr == nil {
				if tok := strings.TrimSpace(string(out)); tok != "" {
					return tok, "gcloud", nil
				}
			}
		}
	}

	return "", "", nil
}

// RunGoogleOAuthLogin launches the official Google browser OAuth consent flow for
// "colab" or "gcp" using `gcloud auth application-default login` (falling back to
// `nix shell nixpkgs#google-cloud-sdk -c gcloud` on NixOS), storing credentials in an
// isolated ~/.config/subtrack/auth/<provider>/ directory with 0600 permissions.
func RunGoogleOAuthLogin(ctx context.Context, provider string, stdout, stderr io.Writer) (credsPath string, email string, err error) {
	p := strings.ToLower(strings.TrimSpace(provider))
	var scopes string
	switch p {
	case "colab":
		scopes = ColabOAuthScopes
	case "gcp":
		scopes = GCPOAuthScopes
	default:
		return "", "", fmt.Errorf("unknown login provider %q (expected colab or gcp)", provider)
	}

	authDir, err := SubtrackAuthDir(p)
	if err != nil {
		return "", "", err
	}
	if err := os.MkdirAll(authDir, 0o700); err != nil {
		return "", "", fmt.Errorf("create auth dir %s: %w", authDir, err)
	}
	credsPath = filepath.Join(authDir, "application_default_credentials.json")
	_ = os.Remove(credsPath)

	gcloudArgs := []string{
		"auth", "application-default", "login",
		"--quiet",
		"--disable-quota-project",
		"--scopes=" + scopes,
	}

	var cmd *exec.Cmd
	if gcloudBin, lookErr := exec.LookPath("gcloud"); lookErr == nil {
		cmd = exec.CommandContext(ctx, gcloudBin, gcloudArgs...)
	} else if nixBin, nixErr := exec.LookPath("nix"); nixErr == nil {
		nixArgs := append([]string{"shell", "nixpkgs#google-cloud-sdk", "-c", "gcloud"}, gcloudArgs...)
		cmd = exec.CommandContext(ctx, nixBin, nixArgs...)
	} else {
		return "", "", fmt.Errorf("neither 'gcloud' nor 'nix' was found in PATH; install google-cloud-sdk to sign in")
	}

	cmd.Env = append(os.Environ(), "CLOUDSDK_CONFIG="+authDir)
	if stdout != nil {
		cmd.Stdout = stdout
	}
	if stderr != nil {
		cmd.Stderr = stderr
	}

	if err := cmd.Run(); err != nil {
		return "", "", fmt.Errorf("google %s OAuth login failed: %w", p, err)
	}

	if _, statErr := os.Stat(credsPath); statErr != nil {
		return "", "", fmt.Errorf("login completed but %s was not created", credsPath)
	}
	_ = os.Chmod(credsPath, 0o600)

	// Immediately exchange the saved refresh token and resolve the signed-in Google account email.
	httpClient := &http.Client{Timeout: 15 * time.Second}
	tok, _, tokErr := ResolveGoogleAccessToken(ctx, httpClient, defaultGoogleTokenURL, p)
	if tokErr != nil {
		return credsPath, "", fmt.Errorf("verify %s OAuth token: %w", p, tokErr)
	}
	if tok != "" {
		if em, uErr := FetchGoogleUserEmail(ctx, httpClient, defaultGoogleUserInfoURL, tok); uErr == nil {
			email = em
		}
	}

	return credsPath, email, nil
}

// LogoutGoogleProvider deletes the isolated OAuth directory for "colab" or "gcp".
func LogoutGoogleProvider(provider string) error {
	p := strings.ToLower(strings.TrimSpace(provider))
	if p != "colab" && p != "gcp" {
		return fmt.Errorf("unknown logout provider %q (expected colab or gcp)", provider)
	}
	authDir, err := SubtrackAuthDir(p)
	if err != nil {
		return err
	}
	if err := os.RemoveAll(authDir); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove %s auth dir: %w", p, err)
	}
	return nil
}

// FetchGoogleUserEmail retrieves the signed-in email from Google's OIDC userinfo endpoint.
func FetchGoogleUserEmail(ctx context.Context, httpClient *http.Client, userInfoURL, accessToken string) (string, error) {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	if strings.TrimSpace(userInfoURL) == "" {
		userInfoURL = defaultGoogleUserInfoURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, userInfoURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", err
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	if readErr != nil {
		return "", readErr
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("userinfo returned HTTP %d", resp.StatusCode)
	}
	var parsed struct {
		Email string `json:"email"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", err
	}
	return strings.TrimSpace(parsed.Email), nil
}

// InspectAuthStatus computes live connection status for Colab, GCP, Codex, and Google AI Plan
// (merging persisted email/pending/error info with actual on-disk credential presence).
func InspectAuthStatus(stateDir string) AuthStatusFile {
	now := time.Now().UTC()
	out := AuthStatusFile{
		UpdatedAt: now,
		Colab:     ProviderAuthState{State: "disconnected", UpdatedAt: now},
		GCP:       ProviderAuthState{State: "disconnected", UpdatedAt: now},
		Codex:     ProviderAuthState{State: "disconnected", UpdatedAt: now},
		GoogleAI:  ProviderAuthState{State: "disconnected", UpdatedAt: now},
	}

	if statusPath, err := AuthStatusPath(stateDir); err == nil {
		if raw, rErr := os.ReadFile(statusPath); rErr == nil {
			var saved AuthStatusFile
			if json.Unmarshal(raw, &saved) == nil {
				out = saved
			}
		}
	}

	reconcileGoogle := func(name string, cur *ProviderAuthState) {
		// Keep recent "pending" state (within 5 minutes) while browser sign-in is open.
		if cur.State == "pending" && time.Since(cur.UpdatedAt) < 5*time.Minute {
			return
		}
		if p, err := SubtrackProviderADCPath(name); err == nil {
			if _, statErr := os.Stat(p); statErr == nil {
				cur.State = "connected"
				cur.CredsPath = p
				cur.Managed = true
				cur.Error = ""
				return
			}
		}
		// Check if global gcloud ADC or env var is active.
		if name == "colab" {
			if strings.TrimSpace(os.Getenv("COLAB_ACCESS_TOKEN")) != "" {
				cur.State = "connected"
				cur.Detail = "COLAB_ACCESS_TOKEN"
				cur.Managed = false
				return
			}
			if _, err := exec.LookPath("colab"); err == nil {
				cur.State = "connected"
				cur.Detail = "colab CLI"
				cur.Managed = false
				return
			}
		}
		if name == "gcp" && strings.TrimSpace(os.Getenv("GCP_ACCESS_TOKEN")) != "" {
			cur.State = "connected"
			cur.Detail = "GCP_ACCESS_TOKEN"
			cur.Managed = false
			return
		}
		if cur.State != "error" {
			cur.State = "disconnected"
			cur.Email = ""
			cur.CredsPath = ""
			cur.Managed = false
		}
	}

	reconcileCodex := func(cur *ProviderAuthState) {
		if cur.State == "pending" && time.Since(cur.UpdatedAt) < 5*time.Minute {
			return
		}
		client := NewCodexClient(config.DefaultCodexSyncMode, config.DefaultCodexBaseURL)
		if cred, ok := client.discoverCredential(); ok {
			cur.State = "connected"
			cur.Managed = cred.Managed
			cur.CredsPath = cred.Path
			cur.Error = ""
			if cred.Email != "" {
				cur.Email = cred.Email
			}
			switch cred.Source {
			case "subtrack_oauth":
				if cur.Detail == "" || strings.HasPrefix(cur.Detail, "via ") || cur.Detail == "Waiting for browser sign-in…" {
					cur.Detail = "SubTrack OAuth"
				}
			case "codex_cli":
				cur.Detail = "via ~/.codex/auth.json"
			case "pi_agent":
				if !cred.ExpiresAt.IsZero() && now.After(cred.ExpiresAt) {
					cur.State = "error"
					cur.Detail = "via pi auth"
					cur.Error = "pi auth token expired — click Re-login for auto-refreshing OAuth"
					return
				}
				cur.Detail = "via pi auth"
			case "env":
				cur.Detail = "CODEX_ACCESS_TOKEN"
			}
			return
		}
		if cur.State != "error" {
			cur.State = "disconnected"
			cur.Email = ""
			cur.Detail = ""
			cur.CredsPath = ""
			cur.Managed = false
		}
	}

	reconcileGoogleAI := func(cur *ProviderAuthState) {
		if cur.State == "pending" && time.Since(cur.UpdatedAt) < 5*time.Minute {
			return
		}
		if bin := FindAgyBinary(""); bin != "" {
			cur.State = "connected"
			cur.Managed = false
			cur.CredsPath = bin
			cur.Error = ""
			if cur.Detail == "" || cur.Detail == "Waiting for browser sign-in…" {
				cur.Detail = "agy CLI"
			}
			return
		}
		if strings.TrimSpace(os.Getenv("GOOGLE_AI_ACCESS_TOKEN")) != "" {
			cur.State = "connected"
			cur.Managed = false
			cur.Detail = "GOOGLE_AI_ACCESS_TOKEN"
			cur.Error = ""
			return
		}
		if p, err := SubtrackProviderADCPath("google_ai"); err == nil {
			if _, statErr := os.Stat(p); statErr == nil {
				cur.State = "connected"
				cur.Managed = true
				cur.CredsPath = p
				cur.Detail = "Google OAuth"
				cur.Error = ""
				return
			}
		}
		if cur.State != "error" {
			cur.State = "disconnected"
			cur.Email = ""
			cur.Detail = ""
			cur.CredsPath = ""
			cur.Managed = false
		}
	}

	reconcileGoogle("colab", &out.Colab)
	reconcileGoogle("gcp", &out.GCP)
	reconcileCodex(&out.Codex)
	reconcileGoogleAI(&out.GoogleAI)
	out.UpdatedAt = now
	return out
}

func exchangeGoogleRefreshToken(ctx context.Context, httpClient *http.Client, tokenURL string, adc adcAuthorizedUser) (string, error) {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	if strings.TrimSpace(tokenURL) == "" {
		tokenURL = defaultGoogleTokenURL
	}

	form := url.Values{}
	form.Set("client_id", adc.ClientID)
	form.Set("client_secret", adc.ClientSecret)
	form.Set("refresh_token", adc.RefreshToken)
	form.Set("grant_type", "refresh_token")

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("build google oauth token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("refresh google oauth token: %w", err)
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	if readErr != nil {
		return "", fmt.Errorf("read google oauth response: %w", readErr)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("google oauth refresh returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var parsed struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", fmt.Errorf("decode google oauth token response: %w", err)
	}
	if strings.TrimSpace(parsed.AccessToken) == "" {
		return "", fmt.Errorf("google oauth response contained empty access_token")
	}
	return parsed.AccessToken, nil
}
