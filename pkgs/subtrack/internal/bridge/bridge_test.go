package bridge_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/local/ai-subtrack/pkgs/subtrack/internal/bridge"
	"github.com/local/ai-subtrack/pkgs/subtrack/internal/state"
)

func TestParseFlowNzlxgEnvelope(t *testing.T) {
	raw := ")]}'\n\n71\n[[\"wrb.fr\",\"nzlxg\",\"[24350,3,8,1,null,25000,[1798761600]]\",null,null,null,\"generic\"]]\n"
	parsed, err := bridge.ParseFlowNzlxgEnvelope(raw)
	if err != nil {
		t.Fatalf("ParseFlowNzlxgEnvelope failed: %v", err)
	}
	if parsed.Remaining != 24350 {
		t.Fatalf("expected remaining 24350, got %.2f", parsed.Remaining)
	}
	if parsed.MonthlyTotal != 25000 {
		t.Fatalf("expected monthly total 25000, got %.2f", parsed.MonthlyTotal)
	}
	if parsed.ResetAt.Unix() != 1798761600 {
		t.Fatalf("expected reset_at 1798761600, got %d", parsed.ResetAt.Unix())
	}
}

func TestParseOpenAICreditGrants(t *testing.T) {
	now := time.Date(2026, 12, 13, 19, 0, 0, 0, time.UTC)
	raw := []byte(`{
		"total_available": 51.48,
		"grants": {
			"data": [
				{
					"grant_amount": 47.00,
					"used_amount": 0.00,
					"effective_at": 1797019528.544168,
					"expires_at": 1798156800.0
				},
				{
					"grant_amount": 5.00,
					"used_amount": 0.52,
					"effective_at": 1790812800,
					"expires_at": 1822348800
				}
			]
		}
	}`)
	parsed, err := bridge.ParseOpenAICreditGrants(raw, now)
	if err != nil {
		t.Fatalf("ParseOpenAICreditGrants failed: %v", err)
	}
	if parsed.ExpiringRemaining != 47.00 || parsed.PrepaidRemaining != 4.48 {
		t.Fatalf("expected $47.00 expiring + $4.48 prepaid, got %+v", parsed)
	}
}

func TestBridgeLoopbackGuardAndEndToEndPush(t *testing.T) {
	if bridge.IsLoopbackAddr("0.0.0.0:47821") {
		t.Fatalf("0.0.0.0 must not be treated as loopback")
	}
	if !bridge.IsLoopbackAddr("127.0.0.1:47821") || !bridge.IsLoopbackAddr("localhost:47821") {
		t.Fatalf("expected 127.0.0.1 and localhost to pass loopback check")
	}

	tmp := t.TempDir()
	ledgerPath := filepath.Join(tmp, "ledger.json")
	statePath := filepath.Join(tmp, "state.json")
	cfgPath := filepath.Join(tmp, "config.toml")
	now := time.Date(2026, 12, 13, 19, 0, 0, 0, time.UTC)

	srv, err := bridge.Start(bridge.Options{
		Addr:       "127.0.0.1:0",
		ConfigPath: cfgPath,
		LedgerPath: ledgerPath,
		StatePath:  statePath,
		Now:        func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("bridge.Start failed: %v", err)
	}
	defer func() { _ = srv.Close(context.Background()) }()

	baseURL := "http://" + srv.Addr()
	if !bridge.CheckHealth(context.Background(), srv.Addr()) {
		t.Fatalf("expected bridge health check to succeed")
	}

	// 1. Disallowed cross-site Origin must be rejected with HTTP 403.
	badReq, _ := http.NewRequest(http.MethodPost, baseURL+"/v1/bridge/google-ai-credits", bytes.NewReader([]byte(`{"remaining":1}`)))
	badReq.Header.Set("Content-Type", "application/json")
	badReq.Header.Set("Origin", "https://evil.example")
	badResp, err := http.DefaultClient.Do(badReq)
	if err != nil {
		t.Fatalf("do bad origin request: %v", err)
	}
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for disallowed origin, got %d", badResp.StatusCode)
	}

	// 2. Allowed labs.google origin pushing raw nzlxg envelope updates state.json atomically.
	body, _ := json.Marshal(map[string]any{
		"raw_envelope": ")]}'\n\n[[\"wrb.fr\",\"nzlxg\",\"[9947,3,8,1,null,10000,[1798761600]]\",null,null,null,\"generic\"]]\n",
		"source":       "labs.google",
	})
	req, _ := http.NewRequest(http.MethodPost, baseURL+"/v1/bridge/google-ai-credits", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://labs.google")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("post google-ai-credits: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}

	snap, err := state.LoadState(statePath)
	if err != nil {
		t.Fatalf("LoadState failed: %v", err)
	}
	if snap.Pools.GoogleAICredits.Remaining != 9947 {
		t.Fatalf("expected state.json Google AI Credits remaining=9947, got %d", snap.Pools.GoogleAICredits.Remaining)
	}

	// 3. Allowed platform.openai.com origin pushing credit_grants updates remaining, prepaid, reset_at, and claimed.
	oaiBody, _ := json.Marshal(map[string]any{
		"raw_grants": `{"total_available":51.48,"grants":{"data":[{"grant_amount":47.0,"used_amount":0,"effective_at":1795564800,"expires_at":1798156800},{"grant_amount":5.0,"used_amount":0.52,"effective_at":1790812800,"expires_at":1822348800}]}}`,
		"source":     "platform.openai.com",
	})
	oaiReq, _ := http.NewRequest(http.MethodPost, baseURL+"/v1/bridge/openai-grants", bytes.NewReader(oaiBody))
	oaiReq.Header.Set("Content-Type", "application/json")
	oaiReq.Header.Set("Origin", "https://platform.openai.com")
	oaiResp, err := http.DefaultClient.Do(oaiReq)
	if err != nil {
		t.Fatalf("post openai-grants: %v", err)
	}
	_ = oaiResp.Body.Close()
	if oaiResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK for openai-grants, got %d", oaiResp.StatusCode)
	}
	snap, err = state.LoadState(statePath)
	if err != nil {
		t.Fatalf("LoadState after openai-grants failed: %v", err)
	}
	if snap.Pools.OpenAIAPI.Remaining != 47.00 || snap.Pools.OpenAIAPI.PrepaidBalanceUSD != 4.48 || !snap.Pools.OpenAIAPI.Claimed {
		t.Fatalf("unexpected OpenAI pool after bridge push: %+v", snap.Pools.OpenAIAPI)
	}
	if snap.Pools.OpenAIAPI.ResetAt.Unix() != 1798156800 {
		t.Fatalf("expected OpenAI ResetAt=1798156800, got %d", snap.Pools.OpenAIAPI.ResetAt.Unix())
	}

	// 3b. Overlapping Pro $200 upgrade push ($47 exp Dec 25 + $200 exp Jan 19 + $4.48 prepaid)
	// must NOT clip to default $100 MonthlyGrantUSD.
	upgradeGrants := `{"total_available":251.48,"grants":{"data":[{"grant_amount":47.0,"used_amount":0.0,"effective_at":1797019528.544168,"expires_at":1798156800.0},{"grant_amount":200.0,"used_amount":0.0,"effective_at":1797685000.125,"expires_at":1800363400.0},{"grant_amount":5.0,"used_amount":0.52,"effective_at":1791331200,"expires_at":1825027200}]}}`
	upBody, _ := json.Marshal(map[string]any{"raw_grants": upgradeGrants, "source": "platform.openai.com"})
	upReq, _ := http.NewRequest(http.MethodPost, baseURL+"/v1/bridge/openai-grants", bytes.NewReader(upBody))
	upReq.Header.Set("Content-Type", "application/json")
	upReq.Header.Set("Origin", "https://platform.openai.com")
	upResp, err := http.DefaultClient.Do(upReq)
	if err != nil {
		t.Fatalf("post upgrade openai-grants: %v", err)
	}
	_ = upResp.Body.Close()
	if upResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for upgrade openai-grants push, got %d", upResp.StatusCode)
	}
	snap, err = state.LoadState(statePath)
	if err != nil {
		t.Fatalf("LoadState after upgrade openai-grants failed: %v", err)
	}
	if snap.Pools.OpenAIAPI.Remaining != 247.00 || snap.Pools.OpenAIAPI.Total != 247.00 || snap.Pools.OpenAIAPI.PrepaidBalanceUSD != 4.48 {
		t.Fatalf("expected $247/$247 + $4.48 prepaid after upgrade bridge push, got %+v", snap.Pools.OpenAIAPI)
	}
	if snap.Pools.OpenAIAPI.ResetAt.Unix() != 1798156800 {
		t.Fatalf("expected soonest OpenAI ResetAt=1798156800, got %d", snap.Pools.OpenAIAPI.ResetAt.Unix())
	}

	// 4. Userscript install endpoint serves valid JavaScript.
	usResp, err := http.Get(baseURL + "/v1/bridge/install/subtrack-bridge.user.js")
	if err != nil {
		t.Fatalf("get userscript: %v", err)
	}
	_ = usResp.Body.Close()
	if usResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for userscript install endpoint, got %d", usResp.StatusCode)
	}
}
