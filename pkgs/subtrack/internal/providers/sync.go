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
	Snapshot    ledger.StateSnapshot
	OpenAI      OpenAISpendResult
	OpenAIUsage OpenAIUsageResult
	GCP         GCPSpendResult
	Colab       ColabBalanceResult
	Initialized bool
	Warnings    []string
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
	gcpClient := NewGCPClient(cfg.GCPBillingMode, cfg.GCPBQTable)
	gcpRes, gcpErr := gcpClient.FetchMonthlySpend(ctx, nowUTC)
	summary.GCP = gcpRes
	if gcpErr != nil {
		summary.Warnings = append(summary.Warnings, fmt.Sprintf("gcp poll: %v", gcpErr))
	} else if gcpRes.Configured {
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

	snap, err := state.SaveAll(ledgerPath, statePath, l, nowUTC)
	if err != nil {
		return summary, fmt.Errorf("save state: %w", err)
	}
	summary.Snapshot = snap
	return summary, nil
}
