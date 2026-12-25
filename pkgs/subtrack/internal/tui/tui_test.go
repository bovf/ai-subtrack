package tui_test

import (
	"strings"
	"testing"
	"time"

	"github.com/local/ai-subtrack/pkgs/subtrack/internal/ledger"
	"github.com/local/ai-subtrack/pkgs/subtrack/internal/tui"
)

func TestRenderTablePlainAndWatchCursor(t *testing.T) {
	now := time.Date(2026, 12, 12, 18, 1, 0, 0, time.UTC)
	snap := ledger.StateSnapshot{
		UpdatedAt: time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC),
		Alerts:    []ledger.Alert{},
		Pools: ledger.Pools{
			OpenAIAPI: ledger.OpenAIPool{
				Label:          "OpenAI API",
				Remaining:      64.20,
				Total:          100.00,
				UsedPct:        35.8,
				PaceTargetUSD:  76.60,
				DailyTargetUSD: 9.17,
				Unit:           "USD",
				ResetAt:        time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC),
				DaysLeft:       7,
				Rollover:       false,
				Claimed:        true,
				Status:         ledger.StatusUnderBurning,
			},
			GCPCredits: ledger.GCPPool{
				Label:        "GCP Ultra",
				Remaining:    31.50,
				Total:        40.00,
				UsedPct:      21.3,
				Unit:         "USD",
				NextExpiryAt: time.Date(2027, 11, 1, 0, 0, 0, 0, time.UTC),
				Rollover:     true,
				Claimed:      true,
				Status:       ledger.StatusOK,
			},
			ColabCCU: ledger.ColabPool{
				Label:          "Colab CCUs",
				Remaining:      1840,
				Total:          2000,
				BankedExtra:    1200,
				UsedPct:        8.0,
				DailyTargetCCU: 23,
				Unit:           "CCU",
				NextExpiryAt:   time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC),
				Rollover:       true,
				Claimed:        true,
				Status:         ledger.StatusOK,
				Buckets: []ledger.BucketSummary{
					{Remaining: 1200, Total: 2000, ExpiresAt: time.Date(2027, 1, 30, 0, 0, 0, 0, time.UTC)},
					{Remaining: 1840, Total: 2000, ExpiresAt: time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC)},
				},
			},
		},
	}

	plain := tui.RenderTable(snap, now, -1, false)
	for _, needle := range []string{
		"SUBTRACK ·",
		"(Synced 1m ago)",
		"| POOL",
		"$64.20 / $100.00",
		"$9.17 / day",
		"Dec 19 (7d · HARD)",
		"! UNDER-BURNING",
		"$31.50 / $40.00",
		"Nov 01, 2027 (12m)",
		"1,840 / 2,000",
		"23 CCU / day",
		"OK (+1,200 bank)",
		"ACTIONS & FIFO BUCKETS",
		"Burn $64.20 in 7 days (unused balance forfeits Dec 19)",
		"1,200 CCU (exp Jan 30) -> 1,840 CCU (exp Mar 01)",
	} {
		if !strings.Contains(plain, needle) {
			t.Errorf("plain RenderTable missing %q:\n%s", needle, plain)
		}
	}

	watch := tui.RenderTable(snap, now, 1, true)
	if !strings.Contains(watch, "| > GCP Ultra") {
		t.Errorf("expected watch cursor on GCP Ultra row:\n%s", watch)
	}
}

func TestRenderTableIncludesSubscriptionUsageLimits(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	snap := ledger.StateSnapshot{
		UpdatedAt: now,
		Pools: ledger.Pools{
			OpenAIAPI:  ledger.OpenAIPool{Label: "OpenAI API", Remaining: 200, Total: 200, ResetAt: now.Add(12 * 24 * time.Hour), DaysLeft: 12, Claimed: true, Status: ledger.StatusOK},
			GCPCredits: ledger.GCPPool{Label: "GCP Ultra", Remaining: 100, Total: 100, NextExpiryAt: now.AddDate(1, 0, 0), Claimed: true, Status: ledger.StatusOK},
			ColabCCU:   ledger.ColabPool{Label: "Colab CCUs", Remaining: 2000, Total: 2000, NextExpiryAt: now.Add(90 * 24 * time.Hour), Claimed: true, Status: ledger.StatusOK},
		},
		UsageLimits: ledger.UsageLimits{
			Codex: ledger.CodexUsageLimits{
				Configured: true,
				PlanType:   "prolite",
				Allowed:    true,
				Status:     ledger.StatusOK,
				Windows: []ledger.UsageWindow{
					{ID: "primary", Label: "Weekly", UsedPct: 26, RemainingPct: 74, ResetAt: now.Add(6*24*time.Hour + 2*time.Hour), Status: ledger.StatusOK},
				},
			},
			GoogleAIPlan: ledger.GoogleAIPlanLimits{
				Configured: true,
				PlanTier:   "Google AI Ultra",
				Status:     ledger.StatusHighUsage,
				Groups: []ledger.GoogleAIPlanGroup{
					{
						Name: "Gemini Models",
						Windows: []ledger.UsageWindow{
							{ID: "gemini-5h", Label: "5h", UsedPct: 85, RemainingPct: 15, ResetAt: now.Add(2*time.Hour + 15*time.Minute), Status: ledger.StatusHighUsage},
							{ID: "gemini-weekly", Label: "Weekly", UsedPct: 6.6, RemainingPct: 93.4, ResetAt: now.Add(5*24*time.Hour + 9*time.Hour), Status: ledger.StatusOK},
						},
					},
					{
						Name: "Claude and GPT models",
						Windows: []ledger.UsageWindow{
							{ID: "3p-5h", Label: "5h", UsedPct: 0, RemainingPct: 100, Status: ledger.StatusOK},
						},
					},
				},
			},
		},
	}

	out := tui.RenderTable(snap, now, -1, false)
	for _, needle := range []string{
		"SUBSCRIPTION USAGE LIMITS",
		"Codex (Pro Lite)",
		"74.0%",
		"26.0%",
		"Google AI · Gemini",
		"15.0%",
		"! HIGH USAGE",
		"Google AI · Claude & GPT",
		"100.0%",
		"$100.00/mo auto-credited",
	} {
		if !strings.Contains(out, needle) {
			t.Errorf("RenderTable missing usage limit %q:\n%s", needle, out)
		}
	}
}
