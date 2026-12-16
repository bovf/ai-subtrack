package providers

import (
	"context"
	"fmt"
	"sync"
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

// SyncOnce loads/advances the ledger, polls all configured providers concurrently
// with per-provider timeouts so one slow API never starves the rest, and atomically
// writes both ledger.json and state.json.
func SyncOnce(ctx context.Context, cfg config.Config, ledgerPath, statePath string, now time.Time) (SyncSummary, error) {
	nowUTC := now.UTC()
	var summary SyncSummary

	l, created, err := state.LoadOrInitLedger(ledgerPath, cfg, nowUTC)
	if err != nil {
		return summary, fmt.Errorf("load ledger: %w", err)
	}
	summary.Initialized = created

	oaiCycleStart := l.OpenAI.CurrentCycleStart
	cachedBQTable := l.GCP.DiscoveredBQTable

	var (
		oaiRes     OpenAISpendResult
		oaiErr     error
		usageRes   OpenAIUsageResult
		usageErr   error
		gcpRes     GCPSpendResult
		gcpErr     error
		colabRes   ColabBalanceResult
		colabErr   error
		codexRes   ledger.CodexUsageLimits
		codexErr   error
		planRes    ledger.GoogleAIPlanLimits
		planErr    error
	)

	var wg sync.WaitGroup

	// 1a. OpenAI Organization Costs API.
	wg.Add(1)
	go func() {
		defer wg.Done()
		pCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		oaiClient := NewOpenAIClient(cfg.OpenAIAdminKey, cfg.OpenAIBaseURL)
		oaiRes, oaiErr = oaiClient.FetchCycleSpend(pCtx, oaiCycleStart, nowUTC)
	}()

	// 1b. OpenAI Completions Usage API (optional — bounded so slow responses never starve other polls).
	wg.Add(1)
	go func() {
		defer wg.Done()
		pCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		oaiClient := NewOpenAIClient(cfg.OpenAIAdminKey, cfg.OpenAIBaseURL)
		usageRes, usageErr = oaiClient.FetchCycleUsage(pCtx, oaiCycleStart, nowUTC)
	}()

	// 2. GCP billing export (BigQuery) if enabled.
	wg.Add(1)
	go func() {
		defer wg.Done()
		pCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		gcpClient := NewGCPClient(cfg.GCPBillingMode, cfg.GCPBQTable)
		if cfg.GCPBQTable == "" && cachedBQTable != "" {
			gcpClient.CachedBQTable = cachedBQTable
		}
		gcpRes, gcpErr = gcpClient.FetchMonthlySpend(pCtx, nowUTC)
	}()

	// 3. Google Colab live CCU balance.
	wg.Add(1)
	go func() {
		defer wg.Done()
		pCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		colabClient := NewColabClient(cfg.ColabSyncMode)
		colabRes, colabErr = colabClient.FetchLiveBalance(pCtx)
	}()

	// 4. OpenAI ChatGPT Pro / Codex subscription usage limits (/backend-api/wham/usage).
	wg.Add(1)
	go func() {
		defer wg.Done()
		pCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		codexClient := NewCodexClient(cfg.CodexSyncMode, cfg.CodexBaseURL)
		codexRes, codexErr = codexClient.FetchUsageLimits(pCtx)
	}()

	// 5. Google AI Ultra / Antigravity plan quota limits (`agy usage --json` or Cloud Code API).
	wg.Add(1)
	go func() {
		defer wg.Done()
		pCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		planClient := NewGoogleAIPlanClient(cfg.GoogleAIPlanSyncMode, cfg.AgyBin)
		planRes, planErr = planClient.FetchPlanLimits(pCtx)
	}()

	wg.Wait()

	summary.OpenAI = oaiRes
	if oaiErr != nil {
		summary.Warnings = append(summary.Warnings, fmt.Sprintf("openai poll: %v", oaiErr))
	} else if oaiRes.Configured {
		l.ApplyOpenAISpend(oaiRes.SpendUSD, nowUTC)
	}

	summary.OpenAIUsage = usageRes
	if usageErr != nil {
		summary.Warnings = append(summary.Warnings, fmt.Sprintf("openai usage poll: %v", usageErr))
	} else if usageRes.Configured {
		l.ApplyOpenAIUsage(ledger.OpenAIUsageStats{
			Requests:     usageRes.Requests,
			InputTokens:  usageRes.InputTokens,
			OutputTokens: usageRes.OutputTokens,
		}, nowUTC)
	}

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

	summary.Colab = colabRes
	if colabErr != nil {
		summary.Warnings = append(summary.Warnings, fmt.Sprintf("colab poll: %v", colabErr))
	} else if colabRes.Configured {
		l.SyncColabLiveBalance(colabRes.CurrentBalance, colabRes.ConsumptionRateHourly, colabRes.AssignmentsCount, nowUTC)
	}

	summary.Codex = codexRes
	if codexErr != nil {
		summary.Warnings = append(summary.Warnings, fmt.Sprintf("codex limits poll: %v", codexErr))
		l.CodexLimits.Error = codexErr.Error()
	} else if codexRes.Configured {
		l.ApplyCodexUsageLimits(codexRes, nowUTC)
	}

	summary.GoogleAIPlan = planRes
	if planErr != nil {
		summary.Warnings = append(summary.Warnings, fmt.Sprintf("google ai plan poll: %v", planErr))
		l.GoogleAILimits.Error = planErr.Error()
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
