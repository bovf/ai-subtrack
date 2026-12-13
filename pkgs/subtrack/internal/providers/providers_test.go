package providers_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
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
