package providers_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/local/ai-subtrack/pkgs/subtrack/internal/config"
	"github.com/local/ai-subtrack/pkgs/subtrack/internal/providers"
	"github.com/local/ai-subtrack/pkgs/subtrack/internal/state"
)

func TestOpenAICostsPollerPaginationAndAuth(t *testing.T) {
	var seenAuth string
	pages := 0

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/organization/costs" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		seenAuth = r.Header.Get("Authorization")
		pages++

		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("page") == "" {
			_, _ = w.Write([]byte(`{
				"data": [
					{"start_time": 1, "end_time": 2, "results": [{"amount": {"value": 15.25, "currency": "usd"}}]},
					{"start_time": 2, "end_time": 3, "results": [{"amount": {"value": "10.55", "currency": "usd"}}]}
				],
				"has_more": true,
				"next_page": "page-2"
			}`))
			return
		}
		_, _ = w.Write([]byte(`{
			"data": [
				{"start_time": 3, "end_time": 4, "results": [{"amount": {"value": 10.00, "currency": "usd"}}]}
			],
			"has_more": false,
			"next_page": ""
		}`))
	}))
	defer srv.Close()

	client := providers.NewOpenAIClient("sk-admin-test", srv.URL)
	start := time.Date(2026, 11, 19, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC)

	res, err := client.FetchCycleSpend(context.Background(), start, end)
	if err != nil {
		t.Fatalf("FetchCycleSpend failed: %v", err)
	}
	if seenAuth != "Bearer sk-admin-test" {
		t.Fatalf("unexpected Authorization header: %q", seenAuth)
	}
	if pages != 2 {
		t.Fatalf("expected 2 paginated requests, got %d", pages)
	}
	if !res.Configured || res.SpendUSD != 35.80 || res.Buckets != 3 {
		t.Fatalf("unexpected OpenAI result: %+v", res)
	}
}

func TestOpenAIUsagePoller(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/organization/usage/completions" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"data": [
				{"results": [{"num_model_requests": 42, "input_tokens": 120000, "output_tokens": 35000}]},
				{"results": [{"num_model_requests": 8, "input_tokens": 10000, "output_tokens": 5000}]}
			],
			"has_more": false
		}`))
	}))
	defer srv.Close()

	client := providers.NewOpenAIClient("sk-admin-test", srv.URL)
	start := time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)

	res, err := client.FetchCycleUsage(context.Background(), start, end)
	if err != nil {
		t.Fatalf("FetchCycleUsage failed: %v", err)
	}
	if !res.Configured || res.Requests != 50 || res.InputTokens != 130000 || res.OutputTokens != 40000 {
		t.Fatalf("unexpected usage stats: %+v", res)
	}
}

func TestGCPBigQueryRESTAndSyncOnce(t *testing.T) {
	oaiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []any{
				map[string]any{
					"results": []any{
						map[string]any{"amount": map[string]any{"value": 35.80, "currency": "usd"}},
					},
				},
			},
			"has_more": false,
		})
	}))
	defer oaiSrv.Close()

	bqSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/bigquery/v2/projects/demo-proj/queries" {
			t.Errorf("unexpected BQ path: %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"rows":[{"f":[{"v":"8.50"}]}]}`))
	}))
	defer bqSrv.Close()

	t.Setenv("GCP_ACCESS_TOKEN", "ya29.fake-token")
	gcpClient := providers.NewGCPClient("bigquery", "demo-proj.billing.export_v1")
	gcpClient.BQBaseURL = bqSrv.URL

	now := time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC)
	gcpRes, err := gcpClient.FetchMonthlySpend(context.Background(), now)
	if err != nil {
		t.Fatalf("GCP FetchMonthlySpend failed: %v", err)
	}
	if !gcpRes.Configured || gcpRes.SpendUSD != 8.50 || gcpRes.MonthKey != "2026-12" {
		t.Fatalf("unexpected GCP result: %+v", gcpRes)
	}

	// End-to-end SyncOnce with mocked OpenAI server and manual GCP mode.
	tmp := t.TempDir()
	ledgerPath := filepath.Join(tmp, "ledger.json")
	statePath := filepath.Join(tmp, "state.json")

	cfg := config.Default()
	cfg.OpenAIAdminKey = "sk-test"
	cfg.OpenAIBaseURL = oaiSrv.URL
	cfg.OpenAICycleStartDay = 19
	cfg.ColabSyncMode = "manual"
	cfg.CodexSyncMode = "off"
	cfg.GoogleAIPlanSyncMode = "off"

	summary, err := providers.SyncOnce(context.Background(), cfg, ledgerPath, statePath, now)
	if err != nil {
		t.Fatalf("SyncOnce failed: %v", err)
	}
	if summary.Snapshot.Pools.OpenAIAPI.Remaining != 64.20 {
		t.Fatalf("expected OpenAI remaining 64.20 after SyncOnce, got %.2f", summary.Snapshot.Pools.OpenAIAPI.Remaining)
	}

	loaded, err := state.LoadState(statePath)
	if err != nil {
		t.Fatalf("LoadState failed: %v", err)
	}
	if loaded.Pools.OpenAIAPI.Remaining != 64.20 {
		t.Fatalf("expected persisted state.json remaining=64.20, got %.2f", loaded.Pools.OpenAIAPI.Remaining)
	}
}

func TestColabCCUInfoXSSIAndCLIParser(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/tun/m/ccu-info" || r.URL.Query().Get("authuser") != "0" {
			t.Errorf("unexpected path/query: %s?%s", r.URL.Path, r.URL.RawQuery)
		}
		if r.Header.Get("Authorization") != "Bearer ya29.colab-token" {
			t.Errorf("unexpected auth header: %q", r.Header.Get("Authorization"))
		}
		if r.Header.Get("X-Colab-Tunnel") != "Google" || r.Header.Get("X-Colab-Client-Agent") != "colab-cli" {
			t.Errorf("missing required colab headers: tunnel=%q agent=%q", r.Header.Get("X-Colab-Tunnel"), r.Header.Get("X-Colab-Client-Agent"))
		}
		// Real Colab endpoint prepends Google's XSSI protection prefix.
		_, _ = w.Write([]byte(")]}'\n{\"currentBalance\": 4840.5, \"consumptionRateHourly\": 14.0, \"assignmentsCount\": 1}"))
	}))
	defer srv.Close()

	t.Setenv("COLAB_ACCESS_TOKEN", "ya29.colab-token")
	client := providers.NewColabClient("auto")
	client.BaseURL = srv.URL

	res, err := client.FetchLiveBalance(context.Background())
	if err != nil {
		t.Fatalf("FetchLiveBalance failed: %v", err)
	}
	if !res.Configured || res.CurrentBalance != 4840.5 || res.ConsumptionRateHourly != 14.0 || res.AssignmentsCount != 1 {
		t.Fatalf("unexpected Colab result: %+v", res)
	}

	cliRes, err := providers.ParseColabCLIOutput("Current balance: 145.50 compute units, Usage rate: 4.80/hr, Active assignments: 2")
	if err != nil {
		t.Fatalf("ParseColabCLIOutput failed: %v", err)
	}
	if cliRes.CurrentBalance != 145.5 || cliRes.ConsumptionRateHourly != 4.8 || cliRes.AssignmentsCount != 2 {
		t.Fatalf("unexpected parsed CLI result: %+v", cliRes)
	}
}

func TestGoogleADCOAuthRefreshAndGCPPromotionalCredits(t *testing.T) {
	oauthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Errorf("parse oauth form: %v", err)
		}
		if r.FormValue("grant_type") != "refresh_token" || r.FormValue("refresh_token") != "1//fake-refresh" {
			t.Errorf("unexpected oauth form: %v", r.Form)
		}
		_, _ = w.Write([]byte(`{"access_token":"ya29.refreshed-adc-token","expires_in":3600}`))
	}))
	defer oauthSrv.Close()

	bqSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ya29.refreshed-adc-token" {
			t.Errorf("expected refreshed ADC token, got %q", r.Header.Get("Authorization"))
		}
		// Gross $15.00, promotional credits -$12.25 => credit drawdown = $12.25.
		_, _ = w.Write([]byte(`{"rows":[{"f":[{"v":"15.00"},{"v":"-12.25"}]}]}`))
	}))
	defer bqSrv.Close()

	adcFile := filepath.Join(t.TempDir(), "application_default_credentials.json")
	adcJSON := `{"type":"authorized_user","client_id":"cid","client_secret":"csec","refresh_token":"1//fake-refresh"}`
	if err := os.WriteFile(adcFile, []byte(adcJSON), 0o600); err != nil {
		t.Fatalf("write ADC file: %v", err)
	}

	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("SUBTRACK_CONFIG", "")
	t.Setenv("GCP_ACCESS_TOKEN", "")
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", adcFile)

	gcpClient := providers.NewGCPClient("bigquery", "demo-proj.billing.export_v1")
	gcpClient.BQBaseURL = bqSrv.URL
	gcpClient.GoogleTokenURL = oauthSrv.URL

	res, err := gcpClient.FetchMonthlySpend(context.Background(), time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("FetchMonthlySpend with ADC failed: %v", err)
	}
	if !res.Configured || res.GrossCostUSD != 15.00 || res.CreditsAppliedUSD != 12.25 || res.SpendUSD != 12.25 {
		t.Fatalf("unexpected GCP ADC/credits result: %+v", res)
	}
}

func TestPerProviderADCIsolationAndUserInfo(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("SUBTRACK_CONFIG", "")
	t.Setenv("COLAB_ACCESS_TOKEN", "")
	t.Setenv("GCP_ACCESS_TOKEN", "")
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "")

	colabPath, err := providers.SubtrackProviderADCPath("colab")
	if err != nil {
		t.Fatalf("SubtrackProviderADCPath failed: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(colabPath), 0o700); err != nil {
		t.Fatalf("mkdir colab auth dir: %v", err)
	}
	adcJSON := `{"type":"authorized_user","client_id":"cid","client_secret":"csec","refresh_token":"1//colab-only"}`
	if err := os.WriteFile(colabPath, []byte(adcJSON), 0o600); err != nil {
		t.Fatalf("write colab ADC: %v", err)
	}

	// Verify InspectAuthStatus sees Colab connected and GCP disconnected.
	st := providers.InspectAuthStatus(t.TempDir())
	if st.Colab.State != "connected" || st.GCP.State != "disconnected" {
		t.Fatalf("expected colab=connected gcp=disconnected, got colab=%s gcp=%s", st.Colab.State, st.GCP.State)
	}

	// Verify FetchGoogleUserEmail parses OIDC email cleanly.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ya29.test" {
			t.Errorf("unexpected auth: %q", r.Header.Get("Authorization"))
		}
		_, _ = w.Write([]byte(`{"email":"demo@example.com","email_verified":true}`))
	}))
	defer srv.Close()

	email, err := providers.FetchGoogleUserEmail(context.Background(), srv.Client(), srv.URL, "ya29.test")
	if err != nil || email != "demo@example.com" {
		t.Fatalf("unexpected userinfo result: email=%q err=%v", email, err)
	}

	// Verify LogoutGoogleProvider removes colab ADC cleanly.
	if err := providers.LogoutGoogleProvider("colab"); err != nil {
		t.Fatalf("LogoutGoogleProvider failed: %v", err)
	}
	if _, statErr := os.Stat(colabPath); !os.IsNotExist(statErr) {
		t.Fatalf("expected colab ADC removed after logout")
	}
}

func TestCodexUsageLimitsWhamAndManagedRefresh(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

	// 1. Test read-only Pi auth discovery with Pro Lite weekly-only payload.
	piDir := t.TempDir()
	piAuthPath := filepath.Join(piDir, "auth.json")
	if err := os.WriteFile(piAuthPath, []byte(`{
		"openai-codex": {
			"type": "oauth",
			"access": "tok-pi-readonly",
			"accountId": "acc-1234",
			"expires": 1797893548751
		}
	}`), 0o600); err != nil {
		t.Fatalf("write pi auth: %v", err)
	}

	whamSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/backend-api/wham/usage" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if r.Header.Get("ChatGPT-Account-Id") != "acc-1234" {
			t.Errorf("unexpected account header: %q", r.Header.Get("ChatGPT-Account-Id"))
		}
		switch r.Header.Get("Authorization") {
		case "Bearer tok-pi-readonly":
			_, _ = w.Write([]byte(`{
				"plan_type": "prolite",
				"rate_limit": {
					"allowed": true,
					"limit_reached": false,
					"primary_window": {
						"used_percent": 26,
						"limit_window_seconds": 604800,
						"reset_after_seconds": 522114,
						"reset_at": 1797678444
					},
					"secondary_window": null
				},
				"code_review_rate_limit": null,
				"credits": {"balance": "0"}
			}`))
		case "Bearer tok-expired":
			w.WriteHeader(http.StatusUnauthorized)
		case "Bearer tok-fresh":
			_, _ = w.Write([]byte(`{
				"plan_type": "pro",
				"rate_limit": {
					"allowed": true,
					"limit_reached": false,
					"primary_window": {
						"used_percent": 85,
						"limit_window_seconds": 18000,
						"reset_after_seconds": 3600,
						"reset_at": 1797166800
					},
					"secondary_window": {
						"used_percent": 40,
						"limit_window_seconds": 604800,
						"reset_after_seconds": 300000,
						"reset_at": 1797463200
					}
				},
				"code_review_rate_limit": {
					"allowed": true,
					"limit_reached": false,
					"primary_window": {
						"used_percent": 10,
						"limit_window_seconds": 604800,
						"reset_after_seconds": 400000
					}
				}
			}`))
		default:
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	defer whamSrv.Close()

	t.Setenv("CODEX_ACCESS_TOKEN", "")
	t.Setenv("CODEX_ACCOUNT_ID", "")

	client := providers.NewCodexClient("auto", whamSrv.URL)
	client.Now = func() time.Time { return now }
	client.ManagedCredPath = filepath.Join(t.TempDir(), "missing.json")
	client.CodexCLIPath = filepath.Join(t.TempDir(), "missing-cli.json")
	client.PiAuthPath = piAuthPath

	limits, err := client.FetchUsageLimits(context.Background())
	if err != nil {
		t.Fatalf("FetchUsageLimits (pi_agent) failed: %v", err)
	}
	if !limits.Configured || limits.Source != "pi_agent" || limits.PlanType != "prolite" {
		t.Fatalf("unexpected codex metadata: %+v", limits)
	}
	if len(limits.Windows) != 1 || limits.Windows[0].Label != "Weekly" || limits.Windows[0].RemainingPct != 74 {
		t.Fatalf("unexpected codex windows: %+v", limits.Windows)
	}

	// 2. Test SubTrack-managed OAuth auto-refresh on 401 and rotated token persistence.
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Errorf("parse refresh form: %v", err)
		}
		if r.FormValue("refresh_token") != "rt-old" {
			t.Errorf("unexpected refresh token: %q", r.FormValue("refresh_token"))
		}
		_, _ = w.Write([]byte(`{"access_token":"tok-fresh","refresh_token":"rt-new","expires_in":3600}`))
	}))
	defer tokenSrv.Close()

	managedPath := filepath.Join(t.TempDir(), "codex.json")
	if err := os.WriteFile(managedPath, []byte(`{
		"access_token": "tok-expired",
		"refresh_token": "rt-old",
		"account_id": "acc-1234",
		"expires_at": "2026-12-13T18:00:00Z"
	}`), 0o600); err != nil {
		t.Fatalf("write managed codex auth: %v", err)
	}

	managedClient := providers.NewCodexClient("auto", whamSrv.URL)
	managedClient.TokenURL = tokenSrv.URL
	managedClient.Now = func() time.Time { return now }
	managedClient.ManagedCredPath = managedPath

	refreshed, err := managedClient.FetchUsageLimits(context.Background())
	if err != nil {
		t.Fatalf("FetchUsageLimits (managed refresh) failed: %v", err)
	}
	if !refreshed.Configured || refreshed.Source != "subtrack_oauth" || len(refreshed.Windows) != 3 {
		t.Fatalf("unexpected refreshed codex limits: %+v", refreshed)
	}
	if refreshed.Windows[0].Label != "5h" || refreshed.Windows[0].Status != "HIGH_USAGE" {
		t.Fatalf("expected 5h window HIGH_USAGE, got %+v", refreshed.Windows[0])
	}
	if refreshed.Windows[2].Label != "Code Review" {
		t.Fatalf("expected Code Review window, got %+v", refreshed.Windows[2])
	}
	rawSaved, err := os.ReadFile(managedPath)
	if err != nil {
		t.Fatalf("read rotated codex creds: %v", err)
	}
	var saved map[string]any
	if err := json.Unmarshal(rawSaved, &saved); err != nil || saved["refresh_token"] != "rt-new" {
		t.Fatalf("expected rotated refresh_token saved to disk, got %s", string(rawSaved))
	}
}

func TestGoogleAIPlanLimitsAgyAndCloudCodeFallback(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

	// 1. Test `agy usage --json` parser including proto3 omitted 0% remaining_fraction
	//    and deterministic 5h-before-weekly ordering.
	agyJSON := []byte(`{
		"status": "SUCCESS",
		"command": {
			"name": "usage",
			"data": {
				"groups": [
					{
						"name": "Gemini Models",
						"description": "Gemini 4 models",
						"buckets": [
							{
								"id": "gemini-weekly",
								"name": "Weekly Limit Remaining",
								"window": "weekly",
								"remaining_fraction": 0.9338,
								"reset_time": "2026-12-18T19:28:52Z"
							},
							{
								"id": "gemini-5h",
								"name": "Five Hour Limit Remaining",
								"window": "5h",
								"remaining_fraction": 0.85,
								"reset_time": "2026-12-13T13:39:08Z"
							}
						]
					},
					{
						"name": "Claude and GPT models",
						"buckets": [
							{
								"id": "3p-5h",
								"name": "Five Hour Limit Remaining",
								"window": "5h",
								"reset_time": "2026-12-13T14:00:00Z"
							}
						]
					}
				]
			}
		}
	}`)

	client := providers.NewGoogleAIPlanClient("auto", "")
	client.Now = func() time.Time { return now }
	client.RunAgyCmd = func(_ context.Context, _ string) ([]byte, error) {
		return agyJSON, nil
	}

	res, err := client.FetchPlanLimits(context.Background())
	if err != nil {
		t.Fatalf("FetchPlanLimits (agy) failed: %v", err)
	}
	if !res.Configured || res.Source != "agy_cli" || len(res.Groups) != 2 {
		t.Fatalf("unexpected google ai plan limits: %+v", res)
	}
	// 5h must be sorted ahead of weekly.
	if res.Groups[0].Windows[0].Label != "5h" || res.Groups[0].Windows[1].Label != "Weekly" {
		t.Fatalf("expected 5h before Weekly, got %+v", res.Groups[0].Windows)
	}
	// Omitted remaining_fraction with active reset_time => 0% remaining / LIMIT_REACHED.
	if res.Groups[1].Windows[0].RemainingPct != 0 || res.Groups[1].Windows[0].Status != "LIMIT_REACHED" {
		t.Fatalf("expected omitted remaining_fraction to map to 0%% LIMIT_REACHED, got %+v", res.Groups[1].Windows[0])
	}

	// 2. Test direct cloudcode-pa HTTP fallback with camelCase fields.
	quotaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ya29.google-ai-test" {
			t.Errorf("unexpected auth header: %q", r.Header.Get("Authorization"))
		}
		_, _ = w.Write([]byte(`{
			"groups": [
				{
					"displayName": "Gemini Models",
					"buckets": [
						{"bucketId": "gemini-5h", "displayName": "Five Hour Limit", "window": "5h", "remainingFraction": 0.72, "resetTime": "2026-12-13T15:00:00Z"}
					]
				}
			]
		}`))
	}))
	defer quotaSrv.Close()

	t.Setenv("GOOGLE_AI_ACCESS_TOKEN", "ya29.google-ai-test")
	fallbackClient := providers.NewGoogleAIPlanClient("auto", "/nonexistent/agy")
	fallbackClient.QuotaURL = quotaSrv.URL
	fallbackClient.Now = func() time.Time { return now }
	fallbackClient.RunAgyCmd = func(_ context.Context, _ string) ([]byte, error) {
		return nil, os.ErrNotExist
	}

	fbRes, err := fallbackClient.FetchPlanLimits(context.Background())
	if err != nil {
		t.Fatalf("FetchPlanLimits (cloudcode fallback) failed: %v", err)
	}
	if !fbRes.Configured || fbRes.Source != "cloudcode_api" || len(fbRes.Groups) != 1 || fbRes.Groups[0].Windows[0].RemainingPct != 72 {
		t.Fatalf("unexpected cloudcode fallback limits: %+v", fbRes)
	}
}

func TestGCPBigQueryAutoDiscoveryAndCachedRetry(t *testing.T) {
	now := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)

	fixtureToken := t.Name()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+fixtureToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/bigquery/v2/projects":
			_, _ = w.Write([]byte(`{"projects":[{"projectReference":{"projectId":"proj-bq"}}]}`))
		case "/v1/projects":
			_, _ = w.Write([]byte(`{"projects":[{"projectId":"proj-disabled","lifecycleState":"ACTIVE"},{"projectId":"proj-crm","lifecycleState":"ACTIVE"}]}`))
		case "/bigquery/v2/projects/proj-disabled/datasets":
			w.WriteHeader(http.StatusForbidden)
		case "/bigquery/v2/projects/proj-crm/datasets":
			_, _ = w.Write([]byte(`{"datasets":[{"datasetReference":{"datasetId":"detailed_ds"}}]}`))
		case "/bigquery/v2/projects/proj-crm/datasets/detailed_ds/tables":
			_, _ = w.Write([]byte(`{"tables":[{"tableReference":{"tableId":"gcp_billing_export_resource_v1_012345_ABCDEF_678901"}}]}`))
		case "/bigquery/v2/projects/proj-bq/datasets":
			_, _ = w.Write([]byte(`{"datasets":[{"datasetReference":{"datasetId":"billing_ds"}}]}`))
		case "/bigquery/v2/projects/proj-bq/datasets/billing_ds/tables":
			_, _ = w.Write([]byte(`{"tables":[{"tableReference":{"tableId":"other_table"}},{"tableReference":{"tableId":"gcp_billing_export_v1_012345_ABCDEF_678901"}}]}`))
		case "/bigquery/v2/projects/old-proj/queries":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":404,"message":"Not found"}}`))
		case "/bigquery/v2/projects/proj-bq/queries":
			_, _ = w.Write([]byte(`{"rows":[{"f":[{"v":"18.50"},{"v":"-14.25"}]}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("GCP_ACCESS_TOKEN", fixtureToken)
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "")

	// 1. Blank BQTable triggers auto-discovery, prefers standard v1 table over detailed resource table, and queries credits applied ($14.25).
	client := providers.NewGCPClient("bigquery", "")
	client.HTTPClient = srv.Client()
	client.BQBaseURL = srv.URL
	client.CRMBaseURL = srv.URL

	res, err := client.FetchMonthlySpend(context.Background(), now)
	if err != nil {
		t.Fatalf("FetchMonthlySpend auto-discovery failed: %v", err)
	}
	wantTable := "proj-bq.billing_ds.gcp_billing_export_v1_012345_ABCDEF_678901"
	if !res.Configured || !res.Discovered || res.Table != wantTable {
		t.Fatalf("expected discovered table %q, got %+v", wantTable, res)
	}
	if res.SpendUSD != 14.25 || res.GrossCostUSD != 18.50 || res.CreditsAppliedUSD != 14.25 {
		t.Fatalf("unexpected auto-discovered spend result: %+v", res)
	}

	// 2. Stale CachedBQTable returning 404 automatically re-discovers and retries cleanly.
	staleClient := providers.NewGCPClient("bigquery", "")
	staleClient.CachedBQTable = "old-proj.old_ds.gcp_billing_export_v1_000000"
	staleClient.HTTPClient = srv.Client()
	staleClient.BQBaseURL = srv.URL
	staleClient.CRMBaseURL = srv.URL

	retryRes, err := staleClient.FetchMonthlySpend(context.Background(), now)
	if err != nil {
		t.Fatalf("FetchMonthlySpend stale cache retry failed: %v", err)
	}
	if !retryRes.Discovered || retryRes.Table != wantTable || retryRes.SpendUSD != 14.25 {
		t.Fatalf("expected stale cache recovery to %q ($14.25), got %+v", wantTable, retryRes)
	}
}

func TestGCPSetupBigQueryExportEndToEnd(t *testing.T) {
	now := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
	apiEnabled := false
	datasetCreated := false

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ya29.bq-setup" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/bigquery/v2/projects":
			_, _ = w.Write([]byte(`{}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/projects":
			_, _ = w.Write([]byte(`{"projects":[{"projectId":"gen-lang-123","lifecycleState":"ACTIVE"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/billingAccounts":
			_, _ = w.Write([]byte(`{"billingAccounts":[{"name":"billingAccounts/012345-ABCDEF-678901","open":true}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/projects/gen-lang-123/billingInfo":
			_, _ = w.Write([]byte(`{"projectId":"gen-lang-123","billingAccountName":"billingAccounts/012345-ABCDEF-678901","billingEnabled":true}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/projects/gen-lang-123/services/bigquery.googleapis.com":
			if apiEnabled {
				_, _ = w.Write([]byte(`{"state":"ENABLED"}`))
			} else {
				_, _ = w.Write([]byte(`{"state":"DISABLED"}`))
			}
		case r.Method == http.MethodPost && r.URL.Path == "/v1/projects/gen-lang-123/services/bigquery.googleapis.com:enable":
			apiEnabled = true
			_, _ = w.Write([]byte(`{"name":"operations/enable-bq-1","done":true}`))
		case r.Method == http.MethodPost && r.URL.Path == "/bigquery/v2/projects/gen-lang-123/datasets":
			if !apiEnabled {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			datasetCreated = true
			_, _ = w.Write([]byte(`{"datasetReference":{"projectId":"gen-lang-123","datasetId":"billing_export"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/bigquery/v2/projects/gen-lang-123/datasets":
			if !apiEnabled {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"datasets":[{"datasetReference":{"datasetId":"billing_export"}}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/bigquery/v2/projects/gen-lang-123/datasets/billing_export/tables":
			_, _ = w.Write([]byte(`{}`))
		case r.Method == http.MethodPost && r.URL.Path == "/bigquery/v2/projects/gen-lang-123/queries":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":404,"message":"Not found: Table gen-lang-123:billing_export.gcp_billing_export_v1_012345_ABCDEF_678901"}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("GCP_ACCESS_TOKEN", "ya29.bq-setup")
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "")

	client := providers.NewGCPClient("bigquery", "")
	client.HTTPClient = srv.Client()
	client.BQBaseURL = srv.URL
	client.CRMBaseURL = srv.URL
	client.BillingBaseURL = srv.URL
	client.ServiceUsageBaseURL = srv.URL

	setupRes, err := client.SetupBigQueryExport(context.Background(), "ya29.bq-setup", "", "")
	if err != nil {
		t.Fatalf("SetupBigQueryExport failed: %v", err)
	}
	wantTable := "gen-lang-123.billing_export.gcp_billing_export_v1_012345_ABCDEF_678901"
	wantURL := "https://console.cloud.google.com/billing/012345-ABCDEF-678901/export/bigquery?project=gen-lang-123"
	if !apiEnabled || !datasetCreated || !setupRes.EnabledAPI || !setupRes.CreatedDataset {
		t.Fatalf("expected API enabled and dataset created, got %+v", setupRes)
	}
	if setupRes.ExpectedTable != wantTable || setupRes.ConsoleURL != wantURL {
		t.Fatalf("unexpected setup targets: table=%q url=%q", setupRes.ExpectedTable, setupRes.ConsoleURL)
	}

	// Polling before Google's first export flush creates the table must degrade gracefully (no error).
	client.BQTable = setupRes.ExpectedTable
	spendRes, err := client.FetchMonthlySpend(context.Background(), now)
	if err != nil {
		t.Fatalf("expected graceful pending wait on 404 table, got error: %v", err)
	}
	if spendRes.Configured || !strings.Contains(spendRes.Fallback, "waiting for Google Cloud") {
		t.Fatalf("expected pending flush fallback, got %+v", spendRes)
	}
}
