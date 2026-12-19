package ledger_test

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/local/ai-subtrack/pkgs/subtrack/internal/config"
	"github.com/local/ai-subtrack/pkgs/subtrack/internal/ledger"
	"github.com/local/ai-subtrack/pkgs/subtrack/internal/state"
)

func TestOpenAIHardResetAndBurnPace(t *testing.T) {
	// Cycle anchored on the 19th: Nov 19 00:00Z -> Dec 19 00:00Z (30 days).
	cycleStart := time.Date(2026, 11, 19, 0, 0, 0, 0, time.UTC)
	now := time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC)

	l := ledger.NewDefault(cycleStart, 19, 1, 1)
	if err := l.SetClaim("openai_api", true, cycleStart.Add(8*24*time.Hour)); err != nil {
		t.Fatalf("SetClaim failed: %v", err)
	}
	l.ApplyOpenAISpend(35.80, now)

	snap := l.Snapshot(now)
	oai := snap.Pools.OpenAIAPI

	if oai.Remaining != 64.20 {
		t.Fatalf("expected remaining 64.20, got %.2f", oai.Remaining)
	}
	if oai.Total != 100.00 {
		t.Fatalf("expected total 100.00, got %.2f", oai.Total)
	}
	if oai.UsedPct != 35.8 {
		t.Fatalf("expected used_pct 35.8, got %.1f", oai.UsedPct)
	}
	if oai.DaysLeft != 7 {
		t.Fatalf("expected days_left 7, got %d", oai.DaysLeft)
	}
	if math.Abs(oai.DailyTargetUSD-9.17) > 0.01 {
		t.Fatalf("expected daily_target_usd ~9.17, got %.2f", oai.DailyTargetUSD)
	}
	if oai.PaceTargetUSD < 75.0 || oai.PaceTargetUSD > 80.0 {
		t.Fatalf("expected pace_target_usd in [75, 80], got %.2f", oai.PaceTargetUSD)
	}
	if oai.Rollover {
		t.Fatalf("expected openai_api rollover=false")
	}
	if oai.Status != ledger.StatusUnderBurning {
		t.Fatalf("expected status UNDER_BURNING, got %s", oai.Status)
	}
	if len(snap.Alerts) != 0 {
		t.Fatalf("expected 0 alerts after claim, got %+v", snap.Alerts)
	}

	// Verify mid-cycle behind-pace (>15%) triggers UNDER_BURNING even with >7 days left.
	midCycle := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC) // 15/30 days = $50 ideal spend
	lMid := ledger.NewDefault(cycleStart, 19, 1, 1)
	_ = lMid.SetClaim("openai_api", true, cycleStart)
	lMid.ApplyOpenAISpend(30.00, midCycle) // $20 behind ideal $50 (>15%)
	if got := lMid.Snapshot(midCycle).Pools.OpenAIAPI.Status; got != ledger.StatusUnderBurning {
		t.Fatalf("expected UNDER_BURNING when >15%% behind pace mid-cycle, got %s", got)
	}

	// Verify on-pace spend produces OK.
	lMid.ApplyOpenAISpend(45.00, midCycle) // only $5 behind ideal $50
	if got := lMid.Snapshot(midCycle).Pools.OpenAIAPI.Status; got != ledger.StatusOK {
		t.Fatalf("expected OK when on pace, got %s", got)
	}

	// Verify hard end-of-cycle reset forfeits unused $64.20 and auto-renews claimed=true!
	afterReset := time.Date(2026, 12, 19, 0, 1, 0, 0, time.UTC)
	snapAfter := l.Snapshot(afterReset)
	oaiAfter := snapAfter.Pools.OpenAIAPI

	if oaiAfter.Remaining != 100.00 {
		t.Fatalf("expected hard reset remaining=100.00 (no rollover), got %.2f", oaiAfter.Remaining)
	}
	if oaiAfter.UsedPct != 0.0 {
		t.Fatalf("expected hard reset used_pct=0.0, got %.1f", oaiAfter.UsedPct)
	}
	if !oaiAfter.Claimed {
		t.Fatalf("expected claimed=true to persist across monthly auto-renewal")
	}
	expectedNextReset := time.Date(2027, 1, 19, 0, 0, 0, 0, time.UTC)
	if !oaiAfter.ResetAt.Equal(expectedNextReset) {
		t.Fatalf("expected next reset %s, got %s", expectedNextReset, oaiAfter.ResetAt)
	}
}

func TestOpenAIUnclaimedAlertAndGraceCountdown(t *testing.T) {
	subStart := time.Date(2026, 12, 9, 18, 0, 0, 0, time.UTC)
	now := time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC) // 3 days in -> 4 days left to 7d mark

	l := ledger.NewDefault(subStart, 1, 1, 1)
	snap := l.Snapshot(now)

	if snap.Pools.OpenAIAPI.Claimed {
		t.Fatalf("expected initial openai_api claimed=false")
	}
	if snap.Pools.OpenAIAPI.Status != ledger.StatusClaimPending {
		t.Fatalf("expected CLAIM_PENDING status, got %s", snap.Pools.OpenAIAPI.Status)
	}
	if len(snap.Alerts) != 1 {
		t.Fatalf("expected 1 alert, got %d", len(snap.Alerts))
	}
	alert := snap.Alerts[0]
	if alert.ID != "oai_claim" || alert.DueInDays != 4 || alert.ActionURL != ledger.OpenAIBillingURL {
		t.Fatalf("unexpected alert payload: %+v", alert)
	}
}

func TestColab90DayFIFODepletionAcrossBatches(t *testing.T) {
	// Seed 3 monthly 2,000 CCU grants: Oct 1, Nov 1, Dec 1 (up to 6,000 CCU banked).
	oct1 := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	dec12 := time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC)
	rates := config.DefaultGPURates()

	l := ledger.NewDefault(oct1, 1, 1, 1)
	l.AdvanceCycles(dec12)

	if len(l.Colab.Buckets) != 3 {
		t.Fatalf("expected 3 active 90-day Colab batches on Dec 12, got %d: %+v", len(l.Colab.Buckets), l.Colab.Buckets)
	}

	snap0 := l.Snapshot(dec12)
	if snap0.Pools.ColabCCU.Remaining != 2000 || snap0.Pools.ColabCCU.BankedExtra != 4000 {
		t.Fatalf("expected 2000 remaining + 4000 banked across 3 cycles, got %d + %d",
			snap0.Pools.ColabCCU.Remaining, snap0.Pools.ColabCCU.BankedExtra)
	}

	// Deduct 100 hours on A100 (14.0 CCU/hr = 1,400 CCU) -> depletes ONLY oldest (Oct 1) batch.
	deducted, rate, shortfall, err := l.LogColabUsage("a100", 100, rates, dec12)
	if err != nil {
		t.Fatalf("LogColabUsage failed: %v", err)
	}
	if deducted != 1400 || rate != 14.0 || shortfall != 0 {
		t.Fatalf("unexpected deduction result: deducted=%.2f rate=%.1f shortfall=%.2f", deducted, rate, shortfall)
	}
	if len(l.Colab.Buckets) != 3 {
		t.Fatalf("expected 3 batches still active, got %d", len(l.Colab.Buckets))
	}
	if l.Colab.Buckets[0].Remaining != 600 || l.Colab.Buckets[1].Remaining != 2000 || l.Colab.Buckets[2].Remaining != 2000 {
		t.Fatalf("expected FIFO [600, 2000, 2000], got [%.1f, %.1f, %.1f]",
			l.Colab.Buckets[0].Remaining, l.Colab.Buckets[1].Remaining, l.Colab.Buckets[2].Remaining)
	}

	// Deduct another 100 hours on A100 (1,400 CCU) -> drains remaining 600 from Oct 1 and spills 800 into Nov 1!
	deducted, _, shortfall, err = l.LogColabUsage("a100", 100, rates, dec12)
	if err != nil {
		t.Fatalf("second LogColabUsage failed: %v", err)
	}
	if deducted != 1400 || shortfall != 0 {
		t.Fatalf("unexpected second deduction: deducted=%.2f shortfall=%.2f", deducted, shortfall)
	}
	if len(l.Colab.Buckets) != 2 {
		t.Fatalf("expected empty oldest batch pruned leaving 2 batches, got %d: %+v", len(l.Colab.Buckets), l.Colab.Buckets)
	}
	if l.Colab.Buckets[0].Remaining != 1200 || l.Colab.Buckets[1].Remaining != 2000 {
		t.Fatalf("expected FIFO spillover [1200, 2000], got [%.1f, %.1f]",
			l.Colab.Buckets[0].Remaining, l.Colab.Buckets[1].Remaining)
	}

	// Verify 90-day expiration prunes Nov 1 batch once past Jan 30 (Nov 1 + 90d = Jan 30 00:00Z).
	feb2 := time.Date(2027, 2, 2, 0, 0, 0, 0, time.UTC)
	l.AdvanceCycles(feb2)
	for _, b := range l.Colab.Buckets {
		if !b.ExpiresAt.After(feb2) {
			t.Fatalf("expired batch was not pruned: %+v", b)
		}
		if b.ID == "colab-2026-11-01" {
			t.Fatalf("Nov 1 batch should have expired after 90 days by Feb 2")
		}
	}
}

func TestGCP12MonthFIFORollover(t *testing.T) {
	nov1 := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	dec12 := time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC)

	l := ledger.NewDefault(nov1, 1, 1, 1)
	l.AdvanceCycles(dec12)
	if len(l.GCP.Buckets) != 2 {
		t.Fatalf("expected 2 GCP monthly buckets (Nov & Dec), got %d", len(l.GCP.Buckets))
	}

	// Spend $45 -> consumes all $40 from Nov 2026 bucket and $5 from Dec 2026 bucket.
	deducted, shortfall, err := l.ApplyGCPSpend(45.00, dec12)
	if err != nil {
		t.Fatalf("ApplyGCPSpend failed: %v", err)
	}
	if deducted != 45.00 || shortfall != 0 {
		t.Fatalf("expected deducted=45.00 shortfall=0, got %.2f / %.2f", deducted, shortfall)
	}
	if len(l.GCP.Buckets) != 1 || l.GCP.Buckets[0].Remaining != 35.00 {
		t.Fatalf("expected 1 remaining GCP bucket with $35.00, got %+v", l.GCP.Buckets)
	}
}

func TestAtomicStateJSONSerialization(t *testing.T) {
	tmpDir := t.TempDir()
	statePath := filepath.Join(tmpDir, "state.json")
	ledgerPath := filepath.Join(tmpDir, "ledger.json")

	now := time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC)
	l := ledger.NewDefault(time.Date(2026, 11, 19, 0, 0, 0, 0, time.UTC), 19, 1, 1)
	_ = l.SetClaim("openai_api", true, now)
	l.ApplyOpenAISpend(35.80, now)

	snap, err := state.SaveAll(ledgerPath, statePath, l, now)
	if err != nil {
		t.Fatalf("SaveAll failed: %v", err)
	}

	// Verify no leftover temp files remain in tmpDir after atomic rename.
	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		t.Fatalf("ReadDir failed: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected exactly 2 files (ledger.json, state.json), got %d", len(entries))
	}

	// Verify raw JSON contract structure matches the shared state schema.
	raw, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("ReadFile state.json failed: %v", err)
	}
	var generic map[string]any
	if err := json.Unmarshal(raw, &generic); err != nil {
		t.Fatalf("state.json is invalid JSON: %v", err)
	}

	if _, ok := generic["updated_at"]; !ok {
		t.Fatalf("missing top-level updated_at")
	}
	alertsVal, ok := generic["alerts"].([]any)
	if !ok {
		t.Fatalf("expected alerts to be a JSON array, got %T", generic["alerts"])
	}
	if len(alertsVal) != 0 {
		t.Fatalf("expected empty alerts slice, got %v", alertsVal)
	}
	pools, ok := generic["pools"].(map[string]any)
	if !ok {
		t.Fatalf("missing pools object")
	}
	for _, key := range []string{"openai_api", "gcp_credits", "colab_ccu"} {
		if _, exists := pools[key]; !exists {
			t.Fatalf("missing required pool %q in state.json", key)
		}
	}

	// Round-trip deserialize and verify values match.
	loaded, err := state.LoadState(statePath)
	if err != nil {
		t.Fatalf("LoadState failed: %v", err)
	}
	if loaded.Pools.OpenAIAPI.Remaining != snap.Pools.OpenAIAPI.Remaining {
		t.Fatalf("round-trip mismatch: got %.2f want %.2f", loaded.Pools.OpenAIAPI.Remaining, snap.Pools.OpenAIAPI.Remaining)
	}
	if loaded.Pools.OpenAIAPI.Status != ledger.StatusUnderBurning {
		t.Fatalf("expected UNDER_BURNING after round-trip, got %s", loaded.Pools.OpenAIAPI.Status)
	}
}

func TestGoogleAICreditsHardResetAndTopUpSpillover(t *testing.T) {
	dec1 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	dec13 := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)

	l := ledger.NewDefault(dec1, 1, 1, 1)
	if err := l.SetBalance("google_ai_credits", 10000, 5000, dec13); err != nil {
		t.Fatalf("SetBalance google_ai_credits failed: %v", err)
	}

	// Deduct 12,000 credits: consumes all 10,000 monthly + 2,000 from non-expiring top-up.
	fromMonthly, fromTopUp, shortfall, err := l.LogGoogleAICredits(12000, dec13)
	if err != nil {
		t.Fatalf("LogGoogleAICredits failed: %v", err)
	}
	if fromMonthly != 10000 || fromTopUp != 2000 || shortfall != 0 {
		t.Fatalf("unexpected deduction split: monthly=%.0f topup=%.0f shortfall=%.0f", fromMonthly, fromTopUp, shortfall)
	}

	snap := l.Snapshot(dec13)
	if snap.Pools.GoogleAICredits.Remaining != 0 || snap.Pools.GoogleAICredits.TopUpCredits != 3000 {
		t.Fatalf("expected 0 monthly + 3000 top-up, got %+v", snap.Pools.GoogleAICredits)
	}

	// Hard monthly reset on Jan 1 refills monthly allotment (10,000) while preserving 3,000 top-up.
	jan2 := time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)
	snapAfter := l.Snapshot(jan2)
	if snapAfter.Pools.GoogleAICredits.Remaining != 10000 || snapAfter.Pools.GoogleAICredits.TopUpCredits != 3000 {
		t.Fatalf("expected monthly reset to 10000 preserving 3000 top-up, got %+v", snapAfter.Pools.GoogleAICredits)
	}
}

func TestGoogleAICreditsLiveResetAndGrantTierChange(t *testing.T) {
	dec13 := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
	jan11 := time.Date(2027, 1, 11, 12, 44, 49, 0, time.UTC)

	tmp := t.TempDir()
	ledgerPath := filepath.Join(tmp, "ledger.json")
	statePath := filepath.Join(tmp, "state.json")

	// Start on 25,000 tier with 9,947 remaining (15,053 spent) and a live Jan 11 reset timestamp.
	cfg25 := config.Default()
	cfg25.GoogleAIMonthlyGrantCred = 25000
	l, _, err := state.LoadOrInitLedger(ledgerPath, cfg25, dec13)
	if err != nil {
		t.Fatalf("LoadOrInitLedger failed: %v", err)
	}
	if err := l.SetBalance("google_ai_credits", 9947, 0, dec13); err != nil {
		t.Fatalf("SetBalance failed: %v", err)
	}
	l.GoogleAICredits.LiveResetAt = jan11
	l.GoogleAICredits.CurrentCycleResetAt = jan11
	l.GoogleAICredits.CurrentCycleStart = jan11.AddDate(0, -1, 0)
	if _, err := state.SaveAll(ledgerPath, statePath, l, dec13); err != nil {
		t.Fatalf("SaveAll failed: %v", err)
	}

	// Switch config to Ultra 5x (10,000/mo): remaining 9,947 and Jan 11 reset must be preserved!
	cfg10 := config.Default()
	cfg10.GoogleAIMonthlyGrantCred = 10000
	reloaded, _, err := state.LoadOrInitLedger(ledgerPath, cfg10, dec13.Add(15*time.Minute))
	if err != nil {
		t.Fatalf("reload failed: %v", err)
	}
	snap := reloaded.Snapshot(dec13.Add(15 * time.Minute))
	if snap.Pools.GoogleAICredits.Remaining != 9947 || snap.Pools.GoogleAICredits.Total != 10000 {
		t.Fatalf("expected 9947/10000 preserved across tier switch, got %d/%d",
			snap.Pools.GoogleAICredits.Remaining, snap.Pools.GoogleAICredits.Total)
	}
	if !snap.Pools.GoogleAICredits.ResetAt.Equal(jan11) {
		t.Fatalf("expected live reset %s preserved, got %s", jan11, snap.Pools.GoogleAICredits.ResetAt)
	}

	// After Jan 11 reset passes, monthly grant refills to 10,000.
	snapAfter := reloaded.Snapshot(jan11.Add(time.Hour))
	if snapAfter.Pools.GoogleAICredits.Remaining != 10000 {
		t.Fatalf("expected refill to 10000 after live reset passed, got %d", snapAfter.Pools.GoogleAICredits.Remaining)
	}
}

func TestSetBalanceAndAddBucketAccumulatedRollover(t *testing.T) {
	dec13 := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	l := ledger.NewDefault(dec13, 1, 1, 1)

	// Seed $120 accumulated GCP credits -> splits into 3 monthly $40 FIFO buckets.
	if err := l.SetBalance("gcp_credits", 120.00, 0, dec13); err != nil {
		t.Fatalf("SetBalance gcp_credits failed: %v", err)
	}
	snap := l.Snapshot(dec13)
	if snap.Pools.GCPCredits.Remaining != 120.00 || len(snap.Pools.GCPCredits.Buckets) != 3 {
		t.Fatalf("expected $120 across 3 GCP FIFO buckets, got $%.2f (%d buckets)",
			snap.Pools.GCPCredits.Remaining, len(snap.Pools.GCPCredits.Buckets))
	}

	// Seed 4,840 accumulated Colab CCUs -> splits into 2,000 current + 2,840 banked across older 90-day batches.
	if err := l.SetBalance("colab_ccu", 4840, 0, dec13); err != nil {
		t.Fatalf("SetBalance colab_ccu failed: %v", err)
	}
	snap = l.Snapshot(dec13)
	if snap.Pools.ColabCCU.Remaining != 2000 || snap.Pools.ColabCCU.BankedExtra != 2840 {
		t.Fatalf("expected 2000 current + 2840 banked CCU, got %d + %d",
			snap.Pools.ColabCCU.Remaining, snap.Pools.ColabCCU.BankedExtra)
	}

	// Add explicit extra GCP bucket expiring in 6 months.
	if err := l.AddBucket("gcp_credits", 25.00, time.Date(2027, 6, 1, 0, 0, 0, 0, time.UTC), dec13); err != nil {
		t.Fatalf("AddBucket failed: %v", err)
	}
	snap = l.Snapshot(dec13)
	if snap.Pools.GCPCredits.Remaining != 145.00 {
		t.Fatalf("expected $145.00 total GCP after AddBucket, got $%.2f", snap.Pools.GCPCredits.Remaining)
	}
}

func TestSyncColabLiveBalanceReconciliation(t *testing.T) {
	dec13 := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	l := ledger.NewDefault(dec13, 1, 1, 1)

	// 1. Live balance higher than fresh 2,000 CCU -> expands banked 90-day batches cleanly.
	l.SyncColabLiveBalance(4840, 14.0, 1, dec13)
	snap := l.Snapshot(dec13)
	if snap.Pools.ColabCCU.Remaining != 2000 || snap.Pools.ColabCCU.BankedExtra != 2840 {
		t.Fatalf("expected 2000 + 2840 banked after upward sync, got %d + %d",
			snap.Pools.ColabCCU.Remaining, snap.Pools.ColabCCU.BankedExtra)
	}
	if snap.Pools.ColabCCU.ActiveRatePerHr != 14.0 || snap.Pools.ColabCCU.ActiveVMs != 1 {
		t.Fatalf("expected live rate 14.0 and 1 active VM, got %.1f / %d",
			snap.Pools.ColabCCU.ActiveRatePerHr, snap.Pools.ColabCCU.ActiveVMs)
	}

	// 2. Live balance drops by 100 CCU -> deducts FIFO from oldest banked batch first!
	l.SyncColabLiveBalance(4740, 0.0, 0, dec13)
	snap2 := l.Snapshot(dec13)
	if snap2.Pools.ColabCCU.Remaining != 2000 || snap2.Pools.ColabCCU.BankedExtra != 2740 {
		t.Fatalf("expected FIFO depletion from banked batch (2000 + 2740), got %d + %d",
			snap2.Pools.ColabCCU.Remaining, snap2.Pools.ColabCCU.BankedExtra)
	}
}

func TestUsageLimitsPersistenceAndStatus(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	l := ledger.NewDefault(now, 1, 1, 1)

	l.ApplyCodexUsageLimits(ledger.CodexUsageLimits{
		Configured: true,
		Source:     "pi_agent",
		PlanType:   "prolite",
		Allowed:    true,
		Windows: []ledger.UsageWindow{
			{ID: "primary", Label: "Weekly", WindowSeconds: 604800, UsedPct: 26, ResetAt: now.Add(5 * 24 * time.Hour)},
		},
	}, now)

	l.ApplyGoogleAIPlanLimits(ledger.GoogleAIPlanLimits{
		Configured: true,
		Source:     "agy_cli",
		PlanTier:   "Google AI Ultra",
		Groups: []ledger.GoogleAIPlanGroup{
			{
				Name: "Gemini Models",
				Windows: []ledger.UsageWindow{
					{ID: "gemini-5h", Label: "5h", WindowSeconds: 18000, UsedPct: 85.4, ResetAt: now.Add(3 * time.Hour)},
					{ID: "gemini-weekly", Label: "Weekly", WindowSeconds: 604800, UsedPct: 6.6, ResetAt: now.Add(5 * 24 * time.Hour)},
				},
			},
		},
	}, now)

	tmpDir := t.TempDir()
	ledgerPath := filepath.Join(tmpDir, "ledger.json")
	statePath := filepath.Join(tmpDir, "state.json")

	snap, err := state.SaveAll(ledgerPath, statePath, l, now)
	if err != nil {
		t.Fatalf("SaveAll failed: %v", err)
	}
	if snap.UsageLimits.Codex.Status != ledger.StatusOK || snap.UsageLimits.Codex.Windows[0].RemainingPct != 74 {
		t.Fatalf("unexpected codex snapshot: %+v", snap.UsageLimits.Codex)
	}
	if snap.UsageLimits.GoogleAIPlan.Status != ledger.StatusHighUsage || snap.UsageLimits.GoogleAIPlan.Groups[0].Windows[0].RemainingPct != 14.6 {
		t.Fatalf("unexpected google ai plan snapshot: %+v", snap.UsageLimits.GoogleAIPlan)
	}

	loaded, err := state.LoadState(statePath)
	if err != nil {
		t.Fatalf("LoadState failed: %v", err)
	}
	if !loaded.UsageLimits.Codex.Configured || !loaded.UsageLimits.GoogleAIPlan.Configured {
		t.Fatalf("expected usage_limits round-trip preserved: %+v", loaded.UsageLimits)
	}
}

func TestOpenAIProratedGrantSurvivesLiveCostSyncAndResetsNextCycle(t *testing.T) {
	dec13 := time.Date(2026, 12, 13, 19, 0, 0, 0, time.UTC)
	l := ledger.NewDefault(dec13, 25, 1, 1)
	_ = l.SetClaim("openai_api", true, dec13)

	// Seed real pro-rated cycle grant ($47.00 expiring Dec 25) + $4.48 prepaid balance ($51.48 total).
	if err := l.SetBalance("openai_api", 47.00, 4.48, dec13); err != nil {
		t.Fatalf("SetBalance openai_api failed: %v", err)
	}

	// Live /v1/organization/costs returns $0.00 spend -> must preserve $47.00 grant and $4.48 prepaid!
	l.ApplyOpenAISpend(0.00, dec13)
	snap := l.Snapshot(dec13)
	if snap.Pools.OpenAIAPI.Remaining != 47.00 || snap.Pools.OpenAIAPI.Total != 47.00 || snap.Pools.OpenAIAPI.PrepaidBalanceUSD != 4.48 {
		t.Fatalf("expected $47/$47 + $4.48 prepaid after $0 sync, got %+v", snap.Pools.OpenAIAPI)
	}

	// Real API spend of $10.00 deducts from the $47.00 grant -> $37.00 left + $4.48 prepaid.
	l.ApplyOpenAISpend(10.00, dec13)
	snap2 := l.Snapshot(dec13)
	if snap2.Pools.OpenAIAPI.Remaining != 37.00 || snap2.Pools.OpenAIAPI.PrepaidBalanceUSD != 4.48 {
		t.Fatalf("expected $37/$47 + $4.48 prepaid after $10 spend, got %+v", snap2.Pools.OpenAIAPI)
	}

	// Spend of $49.00 exhausts the $47.00 grant and spills $2.00 into prepaid -> $0 left + $2.48 prepaid.
	l.ApplyOpenAISpend(49.00, dec13)
	snap3 := l.Snapshot(dec13)
	if snap3.Pools.OpenAIAPI.Remaining != 0 || snap3.Pools.OpenAIAPI.PrepaidBalanceUSD != 2.48 {
		t.Fatalf("expected $0/$47 + $2.48 prepaid after $49 spend, got %+v", snap3.Pools.OpenAIAPI)
	}

	// After Dec 25 hard reset: reverts to full $100.00 monthly grant while preserving remaining $2.48 prepaid.
	dec26 := time.Date(2026, 12, 26, 1, 0, 0, 0, time.UTC)
	snap4 := l.Snapshot(dec26)
	if snap4.Pools.OpenAIAPI.Total != 100.00 || snap4.Pools.OpenAIAPI.Remaining != 100.00 || snap4.Pools.OpenAIAPI.PrepaidBalanceUSD != 2.48 {
		t.Fatalf("expected full $100/$100 + $2.48 prepaid after Dec 25 reset, got %+v", snap4.Pools.OpenAIAPI)
	}
}

func TestOpenAIUpgradeAndOverlappingGrantsNotClipped(t *testing.T) {
	dec19 := time.Date(2026, 12, 19, 13, 30, 0, 0, time.UTC)
	l := ledger.NewDefault(dec19, 25, 1, 1)
	_ = l.SetClaim("openai_api", true, dec19)

	// 1. User upgrades Pro $100 -> Pro $200 while config still has MonthlyGrantUSD=100:
	// live grant sync ($200 + $4.48 prepaid) must NOT clip to $100.
	if err := l.SetBalance("openai_api", 200.00, 4.48, dec19); err != nil {
		t.Fatalf("SetBalance upgrade failed: %v", err)
	}
	snap := l.Snapshot(dec19)
	if snap.Pools.OpenAIAPI.Remaining != 200.00 || snap.Pools.OpenAIAPI.Total != 200.00 || snap.Pools.OpenAIAPI.PrepaidBalanceUSD != 4.48 {
		t.Fatalf("expected $200/$200 + $4.48 prepaid without clipping, got %+v", snap.Pools.OpenAIAPI)
	}

	// 2. Overlapping grants ($47 exp Dec 25 + $200 exp Jan 19 = $247) with MonthlyGrantUSD=200.
	l.OpenAI.MonthlyGrantUSD = 200.00
	if err := l.SetBalance("openai_api", 247.00, 4.48, dec19); err != nil {
		t.Fatalf("SetBalance overlapping failed: %v", err)
	}
	l.ApplyOpenAISpend(12.00, dec19)
	snap2 := l.Snapshot(dec19)
	if snap2.Pools.OpenAIAPI.Total != 247.00 || snap2.Pools.OpenAIAPI.Remaining != 235.00 || snap2.Pools.OpenAIAPI.PrepaidBalanceUSD != 4.48 {
		t.Fatalf("expected $235/$247 + $4.48 prepaid after $12 spend, got %+v", snap2.Pools.OpenAIAPI)
	}

	// 3. Explicitly depleted expiring grant ($0) still preserves prepaid balance and reports DEPLETED.
	if err := l.SetBalance("openai_api", 0, 4.48, dec19); err != nil {
		t.Fatalf("SetBalance depleted failed: %v", err)
	}
	snap3 := l.Snapshot(dec19)
	if snap3.Pools.OpenAIAPI.Remaining != 0 || snap3.Pools.OpenAIAPI.Status != ledger.StatusDepleted || snap3.Pools.OpenAIAPI.PrepaidBalanceUSD != 4.48 {
		t.Fatalf("expected DEPLETED $0 + $4.48 prepaid, got %+v", snap3.Pools.OpenAIAPI)
	}
}
