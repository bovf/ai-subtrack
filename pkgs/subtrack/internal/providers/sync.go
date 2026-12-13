package providers

import (
	"context"
	"fmt"
	"time"

	"github.com/local/ai-subtrack/pkgs/subtrack/internal/config"
	"github.com/local/ai-subtrack/pkgs/subtrack/internal/ledger"
	"github.com/local/ai-subtrack/pkgs/subtrack/internal/state"
)

// SyncSummary captures the outcome of a single sync cycle.
type SyncSummary struct {
	Snapshot     ledger.StateSnapshot
	OpenAI       OpenAISpendResult
	OpenAIUsage  OpenAIUsageResult
	Codex        ledger.CodexUsageLimits
	GCP          GCPSpendResult
	Colab        ColabBalanceResult
	GoogleAIPlan ledger.GoogleAIPlanLimits
	Initialized  bool
	Warnings     []string
}

// SyncOnce loads/advances the ledger, polls configured providers (OpenAI & GCP),
// and atomically writes both ledger.json and state.json.
func SyncOnce(ctx context.Context, cfg config.Config, ledgerPath, statePath string, now time.Time) (SyncSummary, error) {
	nowUTC := now.UTC()
	var summary SyncSummary

	l, created, err := state.LoadOrInitLedger(ledgerPath, cfg, nowUTC)
	if err != nil {
		return summary, fmt.Errorf("load ledger: %w", err)
	}
	summary.Initialized = created

	// 1. Poll OpenAI Organization Costs & Completions Usage APIs if admin key is configured.
	oaiClient := NewOpenAIClient(cfg.OpenAIAdminKey, cfg.OpenAIBaseURL)
	oaiRes, oaiErr := oaiClient.FetchCycleSpend(ctx, l.OpenAI.CurrentCycleStart, nowUTC)
	summary.OpenAI = oaiRes
	if oaiErr != nil {
		summary.Warnings = append(summary.Warnings, fmt.Sprintf("openai poll: %v", oaiErr))
	} else if oaiRes.Configured {
		l.ApplyOpenAISpend(oaiRes.SpendUSD, nowUTC)
	}

	usageRes, usageErr := oaiClient.FetchCycleUsage(ctx, l.OpenAI.CurrentCycleStart, nowUTC)
	summary.OpenAIUsage = usageRes
	if usageErr != nil {
		// Usage endpoint is optional (some restricted admin keys only allow billing/costs).
		summary.Warnings = append(summary.Warnings, fmt.Sprintf("openai usage poll: %v", usageErr))
	} else if usageRes.Configured {
		l.ApplyOpenAIUsage(ledger.OpenAIUsageStats{
			Requests:     usageRes.Requests,
			InputTokens:  usageRes.InputTokens,
			OutputTokens: usageRes.OutputTokens,
		}, nowUTC)
	}

	// 2. Poll GCP billing export (BigQuery) if enabled; manual mode is a clean no-op.
	// When gcp_bq_table is blank, GCPClient auto-discovers gcp_billing_export_v1_* via OAuth
	// and caches the discovered table in ledger.json for fast subsequent 15-minute polls.
	gcpClient := NewGCPClient(cfg.GCPBillingMode, cfg.GCPBQTable)
	if cfg.GCPBQTable == "" && l.GCP.DiscoveredBQTable != "" {
		gcpClient.CachedBQTable = l.GCP.DiscoveredBQTable
	}
	gcpRes, gcpErr := gcpClient.FetchMonthlySpend(ctx, nowUTC)
	summary.GCP = gcpRes
	if gcpErr != nil {
		summary.Warnings = append(summary.Warnings, fmt.Sprintf("gcp poll: %v", gcpErr))
	} else if gcpRes.Configured {
		if cfg.GCPBQTable == "" && gcpRes.Table != "" {
			l.GCP.DiscoveredBQTable = gcpRes.Table
		}
		l.SyncGCPMonthlySpend(gcpRes.MonthKey, gcpRes.SpendUSD, nowUTC)
	} else if gcpRes.Fallback != "" {
		summary.Warnings = append(summary.Warnings, "gcp: "+gcpRes.Fallback)
	}

	// 3. Poll Google Colab live CCU balance if `colab` CLI or Google OAuth credentials exist.
	colabClient := NewColabClient(cfg.ColabSyncMode)
	colabRes, colabErr := colabClient.FetchLiveBalance(ctx)
	summary.Colab = colabRes
	if colabErr != nil {
		summary.Warnings = append(summary.Warnings, fmt.Sprintf("colab poll: %v", colabErr))
	} else if colabRes.Configured {
		l.SyncColabLiveBalance(colabRes.CurrentBalance, colabRes.ConsumptionRateHourly, colabRes.AssignmentsCount, nowUTC)
	}

	// 4. Poll OpenAI ChatGPT Pro / Codex subscription usage limits (/backend-api/wham/usage).
	codexClient := NewCodexClient(cfg.CodexSyncMode, cfg.CodexBaseURL)
	codexRes, codexErr := codexClient.FetchUsageLimits(ctx)
	summary.Codex = codexRes
	if codexErr != nil {
		summary.Warnings = append(summary.Warnings, fmt.Sprintf("codex limits poll: %v", codexErr))
		if l.CodexLimits.Configured {
			l.CodexLimits.Error = codexErr.Error()
		}
	} else if codexRes.Configured {
		l.ApplyCodexUsageLimits(codexRes, nowUTC)
	}

	// 5. Poll Google AI Ultra / Antigravity plan quota limits (`agy usage --json` or Cloud Code API).
	planClient := NewGoogleAIPlanClient(cfg.GoogleAIPlanSyncMode, cfg.AgyBin)
	planRes, planErr := planClient.FetchPlanLimits(ctx)
	summary.GoogleAIPlan = planRes
	if planErr != nil {
		summary.Warnings = append(summary.Warnings, fmt.Sprintf("google ai plan poll: %v", planErr))
		if l.GoogleAILimits.Configured {
			l.GoogleAILimits.Error = planErr.Error()
		}
	} else if planRes.Configured {
		l.ApplyGoogleAIPlanLimits(planRes, nowUTC)
	}

	snap, err := state.SaveAll(ledgerPath, statePath, l, nowUTC)
	if err != nil {
		return summary, fmt.Errorf("save state: %w", err)
	}
	summary.Snapshot = snap
	return summary, nil
}
