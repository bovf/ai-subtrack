package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const defaultGoogleTokenURL = "https://oauth2.googleapis.com/token"

// adcAuthorizedUser matches ~/.config/gcloud/application_default_credentials.json
// produced by `gcloud auth application-default login` (or compatible OAuth flows).
type adcAuthorizedUser struct {
	Type         string `json:"type"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	RefreshToken string `json:"refresh_token"`
}

// GoogleADCPath locates the user's Application Default Credentials JSON file if present.
func GoogleADCPath() string {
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
//  2. Pure-Go OAuth refresh exchange using Application Default Credentials JSON
//  3. `gcloud auth application-default print-access-token` / `gcloud auth print-access-token`
//
// Returns ("", "", nil) when no Google credentials are configured so callers can fall back cleanly.
func ResolveGoogleAccessToken(ctx context.Context, httpClient *http.Client, tokenURL string, envVars ...string) (token string, source string, err error) {
	for _, envName := range envVars {
		if v := strings.TrimSpace(os.Getenv(envName)); v != "" {
			return v, "env:" + envName, nil
		}
	}

	// Strategy 2: Pure-Go refresh-token exchange from ADC JSON (works even without gcloud installed).
	if adcPath := GoogleADCPath(); adcPath != "" {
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
				return tok, "adc", nil
			}
		}
	}

	// Strategy 3: gcloud CLI if installed on PATH.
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
