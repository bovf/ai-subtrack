package ledger

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

const (
	SchemaVersion = 2

	OpenAIMonthlyGrantUSD       = 100.00
	GCPMonthlyGrantUSD          = 40.00
	ColabMonthlyGrantCCU        = 2000.0
	GoogleAIMonthlyGrantCredits = 10000.0

	OpenAIClaimGraceDays = 7
	GCPRolloverMonths    = 12
	ColabRolloverDays    = 90

	OpenAIBillingURL      = "https://platform.openai.com/settings/organization/billing/overview"
	OpenAICreditGrantsURL = "https://platform.openai.com/settings/organization/billing/credit-grants"
	GCPBillingURL      = "https://console.cloud.google.com/billing"
	ColabBillingURL    = "https://colab.research.google.com/"
	GoogleAICreditsURL = "https://one.google.com/ai"

	StatusOK           = "OK"
	StatusUnderBurning = "UNDER_BURNING"
	StatusClaimPending = "CLAIM_PENDING"
	StatusDepleted     = "DEPLETED"
	StatusExpiringSoon = "EXPIRING_SOON"
	StatusHighUsage    = "HIGH_USAGE"
	StatusLimitReached = "LIMIT_REACHED"
	StatusUnconfigured = "UNCONFIGURED"
)

// Bucket represents a single time-bound credit grant depleted FIFO.
type Bucket struct {
	ID        string    `json:"id"`
	GrantedAt time.Time `json:"granted_at"`
	ExpiresAt time.Time `json:"expires_at"`
	Total     float64   `json:"total"`
	Remaining float64   `json:"remaining"`
}

// OpenAIUsageStats tracks cycle token and request counts polled from /v1/organization/usage/completions.
type OpenAIUsageStats struct {
	Requests     int64 `json:"requests"`
	InputTokens  int64 `json:"input_tokens"`
	OutputTokens int64 `json:"output_tokens"`
}

// OpenAILedger tracks the ChatGPT Pro monthly API credit pool (hard cycle reset, no rollover).
type OpenAILedger struct {
	SubscriptionStartedAt time.Time        `json:"subscription_started_at"`
	CycleStartDay         int              `json:"cycle_start_day"`
	CurrentCycleStart     time.Time        `json:"current_cycle_start"`
	CurrentCycleResetAt   time.Time        `json:"current_cycle_reset_at"`
	LiveResetAt           time.Time        `json:"live_reset_at,omitempty"`
	MonthlyGrantUSD       float64          `json:"monthly_grant_usd"`
	CurrentCycleGrantUSD  float64          `json:"current_cycle_grant_usd,omitempty"`
	PrepaidBalanceUSD     float64          `json:"prepaid_balance_usd,omitempty"`
	SpentUSD              float64          `json:"spent_usd"`
	CycleUsage            OpenAIUsageStats `json:"cycle_usage,omitempty"`
	Claimed               bool             `json:"claimed"`
	ClaimedAt             *time.Time       `json:"claimed_at,omitempty"`
}

// GCPLedger tracks the Google AI Ultra monthly Cloud credits (12-month FIFO rollover).
type GCPLedger struct {
	CycleStartDay     int        `json:"cycle_start_day"`
	MonthlyGrantUSD   float64    `json:"monthly_grant_usd"`
	Claimed           bool       `json:"claimed"`
	ClaimedAt         *time.Time `json:"claimed_at,omitempty"`
	LastGrantedAt     time.Time  `json:"last_granted_at"`
	LastSyncedSpend   float64    `json:"last_synced_spend"`
	LastSyncedMonth   string     `json:"last_synced_month,omitempty"`
	DiscoveredBQTable string     `json:"discovered_bq_table,omitempty"`
	Buckets           []Bucket   `json:"buckets"`
}

// ColabLedger tracks the Google AI Ultra 2,000 CCU/mo Colab pool (90-day FIFO rollover).
type ColabLedger struct {
	CycleStartDay   int       `json:"cycle_start_day"`
	MonthlyGrantCCU float64   `json:"monthly_grant_ccu"`
	LastGrantedAt   time.Time `json:"last_granted_at"`
	ActiveRatePerHr float64   `json:"active_rate_per_hr,omitempty"`
	ActiveVMs       int       `json:"active_vms,omitempty"`
	Buckets         []Bucket  `json:"buckets"`
}

// GoogleAICreditsLedger tracks Google AI Ultra monthly AI Credits (Flow/Whisk/Veo:
// hard monthly reset on plan credits + non-expiring purchased/accumulated top-up credits).
type GoogleAICreditsLedger struct {
	CycleStartDay       int       `json:"cycle_start_day"`
	CurrentCycleStart   time.Time `json:"current_cycle_start"`
	CurrentCycleResetAt time.Time `json:"current_cycle_reset_at"`
	LiveResetAt         time.Time `json:"live_reset_at,omitempty"`
	MonthlyGrantCredits float64   `json:"monthly_grant_credits"`
	SpentMonthlyCredits float64   `json:"spent_monthly_credits"`
	TopUpCredits        float64   `json:"topup_credits"`
}

// UsageWindow models a single rolling or fixed rate-limit window (e.g., 5h or Weekly).
type UsageWindow struct {
	ID            string    `json:"id"`
	Label         string    `json:"label"`
	Group         string    `json:"group,omitempty"`
	WindowSeconds int       `json:"window_seconds,omitempty"`
	UsedPct       float64   `json:"used_pct"`
	RemainingPct  float64   `json:"remaining_pct"`
	ResetAt       time.Time `json:"reset_at,omitempty"`
	Status        string    `json:"status"`
}

// CodexUsageLimits tracks ChatGPT Pro / Codex subscription rate-limit windows
// polled from https://chatgpt.com/backend-api/wham/usage.
type CodexUsageLimits struct {
	Configured   bool          `json:"configured"`
	Source       string        `json:"source,omitempty"`
	PlanType     string        `json:"plan_type,omitempty"`
	Allowed      bool          `json:"allowed"`
	LimitReached bool          `json:"limit_reached"`
	Windows      []UsageWindow `json:"windows,omitempty"`
	Status       string        `json:"status"`
	UpdatedAt    time.Time     `json:"updated_at,omitempty"`
	Error        string        `json:"error,omitempty"`
}

// GoogleAIPlanGroup groups models that share 5h and weekly quota windows
// on Google AI Ultra / Antigravity (e.g., "Gemini Models", "Claude and GPT models").
type GoogleAIPlanGroup struct {
	Name        string        `json:"name"`
	Description string        `json:"description,omitempty"`
	Windows     []UsageWindow `json:"windows,omitempty"`
}

// GoogleAIPlanLimits tracks Google AI plan subscription quota windows polled via
// `agy usage --json` or Google Cloud Code Assist retrieveUserQuotaSummary.
type GoogleAIPlanLimits struct {
	Configured bool                `json:"configured"`
	Source     string              `json:"source,omitempty"`
	PlanTier   string              `json:"plan_tier,omitempty"`
	Groups     []GoogleAIPlanGroup `json:"groups,omitempty"`
	Status     string              `json:"status"`
	UpdatedAt  time.Time           `json:"updated_at,omitempty"`
	Error      string              `json:"error,omitempty"`
}

// UsageLimits aggregates live subscription usage limits across AI plans.
type UsageLimits struct {
	Codex        CodexUsageLimits   `json:"codex"`
	GoogleAIPlan GoogleAIPlanLimits `json:"google_ai_plan"`
}

// Ledger is the durable backing model persisted to ~/.local/state/subtrack/ledger.json.
type Ledger struct {
	Version         int                   `json:"version"`
	OpenAI          OpenAILedger          `json:"openai_api"`
	GCP             GCPLedger             `json:"gcp_credits"`
	Colab           ColabLedger           `json:"colab_ccu"`
	GoogleAICredits GoogleAICreditsLedger `json:"google_ai_credits"`
	CodexLimits     CodexUsageLimits      `json:"codex_limits,omitempty"`
	GoogleAILimits  GoogleAIPlanLimits    `json:"google_ai_limits,omitempty"`
}

// StateSnapshot is the shared contract written atomically to ~/.local/state/subtrack/state.json.
type StateSnapshot struct {
	UpdatedAt   time.Time   `json:"updated_at"`
	Alerts      []Alert     `json:"alerts"`
	Pools       Pools       `json:"pools"`
	UsageLimits UsageLimits `json:"usage_limits"`
}

// Alert models an actionable user alert consumed by Noctalia Shell and the CLI/TUI.
type Alert struct {
	ID        string `json:"id"`
	Severity  string `json:"severity"`
	Title     string `json:"title"`
	DueInDays int    `json:"due_in_days"`
	ActionURL string `json:"action_url"`
}

// Pools groups all tracked AI subscription pools.
type Pools struct {
	OpenAIAPI       OpenAIPool          `json:"openai_api"`
	GCPCredits      GCPPool             `json:"gcp_credits"`
	ColabCCU        ColabPool           `json:"colab_ccu"`
	GoogleAICredits GoogleAICreditsPool `json:"google_ai_credits"`
}

// BucketSummary exposes active FIFO batches in state.json for CLI/UI inspection.
type BucketSummary struct {
	Remaining float64   `json:"remaining"`
	Total     float64   `json:"total"`
	GrantedAt time.Time `json:"granted_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// OpenAIPool is the state.json representation of ChatGPT Pro's monthly API credit pool.
type OpenAIPool struct {
	Label             string           `json:"label"`
	Remaining         float64          `json:"remaining"`
	Total             float64          `json:"total"`
	PrepaidBalanceUSD float64          `json:"prepaid_balance_usd,omitempty"`
	UsedPct           float64          `json:"used_pct"`
	PaceTargetUSD     float64          `json:"pace_target_usd"`
	DailyTargetUSD    float64          `json:"daily_target_usd"`
	Unit              string           `json:"unit"`
	ResetAt           time.Time        `json:"reset_at"`
	DaysLeft          int              `json:"days_left"`
	Rollover          bool             `json:"rollover"`
	Claimed           bool             `json:"claimed"`
	Status            string           `json:"status"`
	Usage             OpenAIUsageStats `json:"usage,omitempty"`
}

// GCPPool is the state.json representation of Google AI Ultra's monthly GCP credit pool.
type GCPPool struct {
	Label        string          `json:"label"`
	Remaining    float64         `json:"remaining"`
	Total        float64         `json:"total"`
	UsedPct      float64         `json:"used_pct"`
	Unit         string          `json:"unit"`
	NextExpiryAt time.Time       `json:"next_expiry_at"`
	Rollover     bool            `json:"rollover"`
	Claimed      bool            `json:"claimed"`
	Status       string          `json:"status"`
	Buckets      []BucketSummary `json:"buckets,omitempty"`
}

// ColabPool is the state.json representation of Google AI Ultra's 2,000 CCU/mo Colab pool.
type ColabPool struct {
	Label           string          `json:"label"`
	Remaining       int             `json:"remaining"`
	Total           int             `json:"total"`
	BankedExtra     int             `json:"banked_extra"`
	UsedPct         float64         `json:"used_pct"`
	DailyTargetCCU  int             `json:"daily_target_ccu"`
	ActiveRatePerHr float64         `json:"active_rate_per_hr,omitempty"`
	ActiveVMs       int             `json:"active_vms,omitempty"`
	Unit            string          `json:"unit"`
	NextExpiryAt    time.Time       `json:"next_expiry_at"`
	Rollover        bool            `json:"rollover"`
	Claimed         bool            `json:"claimed"`
	Status          string          `json:"status"`
	Buckets         []BucketSummary `json:"buckets,omitempty"`
}

// GoogleAICreditsPool is the state.json representation of Google AI Ultra's monthly AI Credits
// (Flow / Whisk / Veo) plus any non-expiring top-up/accumulated AI Credits.
type GoogleAICreditsPool struct {
	Label              string    `json:"label"`
	Remaining          int       `json:"remaining"`
	Total              int       `json:"total"`
	TopUpCredits       int       `json:"topup_credits"`
	UsedPct            float64   `json:"used_pct"`
	PaceTargetCredits  int       `json:"pace_target_credits"`
	DailyTargetCredits int       `json:"daily_target_credits"`
	Unit               string    `json:"unit"`
	ResetAt            time.Time `json:"reset_at"`
	DaysLeft           int       `json:"days_left"`
	Rollover           bool      `json:"rollover"`
	Claimed            bool      `json:"claimed"`
	Status             string    `json:"status"`
}

// NewDefault creates an initialized ledger anchored at now using the given cycle start days.
func NewDefault(now time.Time, openaiStartDay, gcpStartDay, colabStartDay int) *Ledger {
	nowUTC := now.UTC()
	openaiStartDay = clampDay(openaiStartDay)
	gcpStartDay = clampDay(gcpStartDay)
	colabStartDay = clampDay(colabStartDay)

	oaiStart, oaiReset := CycleBounds(nowUTC, openaiStartDay)
	gcpStart, _ := CycleBounds(nowUTC, gcpStartDay)
	colabStart, _ := CycleBounds(nowUTC, colabStartDay)
	aiStart, aiReset := CycleBounds(nowUTC, gcpStartDay)

	return &Ledger{
		Version: SchemaVersion,
		OpenAI: OpenAILedger{
			SubscriptionStartedAt: nowUTC,
			CycleStartDay:         openaiStartDay,
			CurrentCycleStart:     oaiStart,
			CurrentCycleResetAt:   oaiReset,
			MonthlyGrantUSD:       OpenAIMonthlyGrantUSD,
			SpentUSD:              0,
			Claimed:               false,
		},
		GCP: GCPLedger{
			CycleStartDay:   gcpStartDay,
			MonthlyGrantUSD: GCPMonthlyGrantUSD,
			Claimed:         true,
			LastGrantedAt:   gcpStart,
			Buckets: []Bucket{
				{
					ID:        fmt.Sprintf("gcp-%s", gcpStart.Format("2006-01-02")),
					GrantedAt: gcpStart,
					ExpiresAt: gcpStart.AddDate(0, GCPRolloverMonths, 0),
					Total:     GCPMonthlyGrantUSD,
					Remaining: GCPMonthlyGrantUSD,
				},
			},
		},
		Colab: ColabLedger{
			CycleStartDay:   colabStartDay,
			MonthlyGrantCCU: ColabMonthlyGrantCCU,
			LastGrantedAt:   colabStart,
			Buckets: []Bucket{
				{
					ID:        fmt.Sprintf("colab-%s", colabStart.Format("2006-01-02")),
					GrantedAt: colabStart,
					ExpiresAt: colabStart.Add(ColabRolloverDays * 24 * time.Hour),
					Total:     ColabMonthlyGrantCCU,
					Remaining: ColabMonthlyGrantCCU,
				},
			},
		},
		GoogleAICredits: GoogleAICreditsLedger{
			CycleStartDay:       gcpStartDay,
			CurrentCycleStart:   aiStart,
			CurrentCycleResetAt: aiReset,
			MonthlyGrantCredits: GoogleAIMonthlyGrantCredits,
			SpentMonthlyCredits: 0,
			TopUpCredits:        0,
		},
	}
}

// CycleBounds returns [start, resetAt) in UTC for the monthly cycle containing now,
// anchored on startDay (1..28).
func CycleBounds(now time.Time, startDay int) (time.Time, time.Time) {
	nowUTC := now.UTC()
	startDay = clampDay(startDay)

	candidate := time.Date(nowUTC.Year(), nowUTC.Month(), startDay, 0, 0, 0, 0, time.UTC)
	if !nowUTC.Before(candidate) {
		return candidate, candidate.AddDate(0, 1, 0)
	}
	prev := candidate.AddDate(0, -1, 0)
	return prev, candidate
}

// AdvanceCycles updates cycle resets, drops expired FIFO buckets, and issues any
// newly due monthly rollover grants up to now.
func (l *Ledger) AdvanceCycles(now time.Time) {
	nowUTC := now.UTC()
	l.Version = SchemaVersion

	// 1. OpenAI: hard reset at cycle end (rollover = false). Claim persists once claimed.
	l.OpenAI.CycleStartDay = clampDay(l.OpenAI.CycleStartDay)
	if l.OpenAI.MonthlyGrantUSD <= 0 {
		l.OpenAI.MonthlyGrantUSD = OpenAIMonthlyGrantUSD
	}
	if !l.OpenAI.LiveResetAt.IsZero() {
		if nowUTC.Before(l.OpenAI.LiveResetAt) {
			l.OpenAI.CurrentCycleResetAt = l.OpenAI.LiveResetAt
			l.OpenAI.CurrentCycleStart = l.OpenAI.LiveResetAt.AddDate(0, -1, 0)
		} else {
			if overflow := l.OpenAI.SpentUSD - l.effectiveOpenAIGrant(); overflow > 0 {
				l.OpenAI.PrepaidBalanceUSD = round2(math.Max(0, l.OpenAI.PrepaidBalanceUSD-overflow))
			}
			l.OpenAI.LiveResetAt = time.Time{}
			l.OpenAI.SpentUSD = 0
			l.OpenAI.CurrentCycleGrantUSD = 0
			l.OpenAI.CycleUsage = OpenAIUsageStats{}
		}
	}
	if l.OpenAI.LiveResetAt.IsZero() {
		oaiStart, oaiReset := CycleBounds(nowUTC, l.OpenAI.CycleStartDay)
		if l.OpenAI.CurrentCycleResetAt.IsZero() || !nowUTC.Before(l.OpenAI.CurrentCycleResetAt) || !oaiStart.Equal(l.OpenAI.CurrentCycleStart) {
			if !l.OpenAI.CurrentCycleResetAt.IsZero() && !nowUTC.Before(l.OpenAI.CurrentCycleResetAt) {
				// Commit any cycle spend that spilled into prepaid credits before resetting.
				if overflow := l.OpenAI.SpentUSD - l.effectiveOpenAIGrant(); overflow > 0 {
					l.OpenAI.PrepaidBalanceUSD = round2(math.Max(0, l.OpenAI.PrepaidBalanceUSD-overflow))
				}
				l.OpenAI.SpentUSD = 0
				l.OpenAI.CurrentCycleGrantUSD = 0
				l.OpenAI.CycleUsage = OpenAIUsageStats{}
			}
			l.OpenAI.CurrentCycleStart = oaiStart
			l.OpenAI.CurrentCycleResetAt = oaiReset
		}
	}

	// 2. GCP: 12-month expiration FIFO rollover.
	l.GCP.CycleStartDay = clampDay(l.GCP.CycleStartDay)
	if l.GCP.MonthlyGrantUSD <= 0 {
		l.GCP.MonthlyGrantUSD = GCPMonthlyGrantUSD
	}
	gcpCurStart, _ := CycleBounds(nowUTC, l.GCP.CycleStartDay)
	if l.GCP.LastGrantedAt.IsZero() {
		l.GCP.LastGrantedAt = gcpCurStart.AddDate(0, -1, 0)
	}
	minGCPGrant := gcpCurStart.AddDate(0, -GCPRolloverMonths, 0)
	nextGCP := l.GCP.LastGrantedAt.UTC().AddDate(0, 1, 0)
	if nextGCP.Before(minGCPGrant) {
		nextGCP = minGCPGrant
	}
	for !nextGCP.After(gcpCurStart) {
		exp := nextGCP.AddDate(0, GCPRolloverMonths, 0)
		if exp.After(nowUTC) {
			l.GCP.Buckets = append(l.GCP.Buckets, Bucket{
				ID:        fmt.Sprintf("gcp-%s", nextGCP.Format("2006-01-02")),
				GrantedAt: nextGCP,
				ExpiresAt: exp,
				Total:     l.GCP.MonthlyGrantUSD,
				Remaining: l.GCP.MonthlyGrantUSD,
			})
		}
		l.GCP.LastGrantedAt = nextGCP
		nextGCP = nextGCP.AddDate(0, 1, 0)
	}
	l.GCP.Buckets = pruneAndSortBuckets(l.GCP.Buckets, nowUTC)

	// 3. Colab: 90-day FIFO rollover.
	l.Colab.CycleStartDay = clampDay(l.Colab.CycleStartDay)
	if l.Colab.MonthlyGrantCCU <= 0 {
		l.Colab.MonthlyGrantCCU = ColabMonthlyGrantCCU
	}
	colabCurStart, _ := CycleBounds(nowUTC, l.Colab.CycleStartDay)
	if l.Colab.LastGrantedAt.IsZero() {
		l.Colab.LastGrantedAt = colabCurStart.AddDate(0, -1, 0)
	}
	minColabGrant := colabCurStart.AddDate(0, -4, 0)
	nextColab := l.Colab.LastGrantedAt.UTC().AddDate(0, 1, 0)
	if nextColab.Before(minColabGrant) {
		nextColab = minColabGrant
	}
	for !nextColab.After(colabCurStart) {
		exp := nextColab.Add(ColabRolloverDays * 24 * time.Hour)
		if exp.After(nowUTC) {
			l.Colab.Buckets = append(l.Colab.Buckets, Bucket{
				ID:        fmt.Sprintf("colab-%s", nextColab.Format("2006-01-02")),
				GrantedAt: nextColab,
				ExpiresAt: exp,
				Total:     l.Colab.MonthlyGrantCCU,
				Remaining: l.Colab.MonthlyGrantCCU,
			})
		}
		l.Colab.LastGrantedAt = nextColab
		nextColab = nextColab.AddDate(0, 1, 0)
	}
	l.Colab.Buckets = pruneAndSortBuckets(l.Colab.Buckets, nowUTC)

	// 4. Google AI Credits (Flow / Whisk / Veo): hard monthly reset on plan credits,
	// while TopUpCredits persist across billing cycles.
	l.GoogleAICredits.CycleStartDay = clampDay(l.GoogleAICredits.CycleStartDay)
	if l.GoogleAICredits.MonthlyGrantCredits <= 0 {
		l.GoogleAICredits.MonthlyGrantCredits = GoogleAIMonthlyGrantCredits
	}
	if !l.GoogleAICredits.LiveResetAt.IsZero() {
		if nowUTC.Before(l.GoogleAICredits.LiveResetAt) {
			l.GoogleAICredits.CurrentCycleResetAt = l.GoogleAICredits.LiveResetAt
			l.GoogleAICredits.CurrentCycleStart = l.GoogleAICredits.LiveResetAt.AddDate(0, -1, 0)
			return
		}
		// The live-synced reset boundary passed: clear it and roll over cleanly.
		l.GoogleAICredits.LiveResetAt = time.Time{}
		l.GoogleAICredits.SpentMonthlyCredits = 0
	}
	aiStart, aiReset := CycleBounds(nowUTC, l.GoogleAICredits.CycleStartDay)
	if l.GoogleAICredits.CurrentCycleResetAt.IsZero() || !nowUTC.Before(l.GoogleAICredits.CurrentCycleResetAt) || !aiStart.Equal(l.GoogleAICredits.CurrentCycleStart) {
		if !l.GoogleAICredits.CurrentCycleResetAt.IsZero() && !nowUTC.Before(l.GoogleAICredits.CurrentCycleResetAt) {
			l.GoogleAICredits.SpentMonthlyCredits = 0
		}
		l.GoogleAICredits.CurrentCycleStart = aiStart
		l.GoogleAICredits.CurrentCycleResetAt = aiReset
	}
}

func (l *Ledger) effectiveOpenAIGrant() float64 {
	if l.OpenAI.CurrentCycleGrantUSD > 0 {
		return l.OpenAI.CurrentCycleGrantUSD
	}
	if l.OpenAI.MonthlyGrantUSD > 0 {
		return l.OpenAI.MonthlyGrantUSD
	}
	return OpenAIMonthlyGrantUSD
}

// ApplyOpenAISpend sets the observed cumulative spend for the current OpenAI billing cycle.
func (l *Ledger) ApplyOpenAISpend(spentUSD float64, now time.Time) {
	l.AdvanceCycles(now)
	if spentUSD < 0 {
		spentUSD = 0
	}
	maxSpend := l.effectiveOpenAIGrant() + math.Max(0, l.OpenAI.PrepaidBalanceUSD)
	if spentUSD > maxSpend {
		spentUSD = maxSpend
	}
	l.OpenAI.SpentUSD = round2(spentUSD)
}

// ApplyOpenAIUsage records cycle token/request usage returned by /v1/organization/usage/completions.
func (l *Ledger) ApplyOpenAIUsage(stats OpenAIUsageStats, now time.Time) {
	l.AdvanceCycles(now)
	l.OpenAI.CycleUsage = stats
}

// ApplyCodexUsageLimits persists the latest polled OpenAI ChatGPT/Codex subscription rate limits.
func (l *Ledger) ApplyCodexUsageLimits(limits CodexUsageLimits, now time.Time) {
	nowUTC := now.UTC()
	l.AdvanceCycles(nowUTC)
	if limits.UpdatedAt.IsZero() && limits.Configured {
		limits.UpdatedAt = nowUTC
	}
	l.CodexLimits = normalizeCodexLimits(limits)
}

// ApplyGoogleAIPlanLimits persists the latest polled Google AI Ultra / Antigravity plan limits.
func (l *Ledger) ApplyGoogleAIPlanLimits(limits GoogleAIPlanLimits, now time.Time) {
	nowUTC := now.UTC()
	l.AdvanceCycles(nowUTC)
	if limits.UpdatedAt.IsZero() && limits.Configured {
		limits.UpdatedAt = nowUTC
	}
	l.GoogleAILimits = normalizeGoogleAIPlanLimits(limits)
}

// WindowStatus classifies a usage-limit window from its used percentage.
func WindowStatus(usedPct float64) string {
	switch {
	case usedPct >= 99.95:
		return StatusLimitReached
	case usedPct >= 80.0:
		return StatusHighUsage
	default:
		return StatusOK
	}
}

func normalizeUsageWindow(w UsageWindow) UsageWindow {
	w.UsedPct = round1(clampFloat(w.UsedPct, 0, 100))
	w.RemainingPct = round1(clampFloat(100.0-w.UsedPct, 0, 100))
	if w.Status == "" {
		w.Status = WindowStatus(w.UsedPct)
	}
	return w
}

func normalizeCodexLimits(in CodexUsageLimits) CodexUsageLimits {
	out := in
	if !out.Configured {
		out.Status = StatusUnconfigured
		return out
	}
	windows := make([]UsageWindow, 0, len(in.Windows))
	worst := StatusOK
	if out.LimitReached || !out.Allowed {
		worst = StatusLimitReached
	}
	for _, w := range in.Windows {
		nw := normalizeUsageWindow(w)
		windows = append(windows, nw)
		worst = worseLimitStatus(worst, nw.Status)
	}
	out.Windows = windows
	out.Status = worst
	return out
}

func normalizeGoogleAIPlanLimits(in GoogleAIPlanLimits) GoogleAIPlanLimits {
	out := in
	if !out.Configured {
		out.Status = StatusUnconfigured
		return out
	}
	groups := make([]GoogleAIPlanGroup, 0, len(in.Groups))
	worst := StatusOK
	for _, g := range in.Groups {
		ng := GoogleAIPlanGroup{
			Name:        g.Name,
			Description: g.Description,
			Windows:     make([]UsageWindow, 0, len(g.Windows)),
		}
		for _, w := range g.Windows {
			nw := normalizeUsageWindow(w)
			ng.Windows = append(ng.Windows, nw)
			worst = worseLimitStatus(worst, nw.Status)
		}
		groups = append(groups, ng)
	}
	out.Groups = groups
	out.Status = worst
	return out
}

func worseLimitStatus(a, b string) string {
	rank := func(s string) int {
		switch s {
		case StatusLimitReached:
			return 3
		case StatusHighUsage:
			return 2
		case StatusOK:
			return 1
		default:
			return 0
		}
	}
	if rank(b) > rank(a) {
		return b
	}
	return a
}

// AddOpenAISpend increments OpenAI spend for the current cycle (for manual logging).
func (l *Ledger) AddOpenAISpend(deltaUSD float64, now time.Time) error {
	if deltaUSD <= 0 || math.IsNaN(deltaUSD) || math.IsInf(deltaUSD, 0) {
		return fmt.Errorf("spend amount must be a positive number")
	}
	l.AdvanceCycles(now)
	l.ApplyOpenAISpend(l.OpenAI.SpentUSD+deltaUSD, now)
	return nil
}

// ApplyGCPSpend deducts USD spend FIFO from the oldest active 12-month GCP credit bucket.
func (l *Ledger) ApplyGCPSpend(amountUSD float64, now time.Time) (float64, float64, error) {
	if amountUSD <= 0 || math.IsNaN(amountUSD) || math.IsInf(amountUSD, 0) {
		return 0, 0, fmt.Errorf("gcp spend must be a positive number")
	}
	l.AdvanceCycles(now)
	updated, deducted, shortfall := DepleteFIFO(l.GCP.Buckets, amountUSD, now.UTC())
	l.GCP.Buckets = updated
	return round2(deducted), round2(shortfall), nil
}

// SyncGCPMonthlySpend idempotently applies cumulative monthly spend returned by BigQuery.
func (l *Ledger) SyncGCPMonthlySpend(monthKey string, cumulativeUSD float64, now time.Time) float64 {
	l.AdvanceCycles(now)
	if cumulativeUSD < 0 {
		cumulativeUSD = 0
	}
	var delta float64
	if l.GCP.LastSyncedMonth == monthKey {
		delta = cumulativeUSD - l.GCP.LastSyncedSpend
	} else {
		delta = cumulativeUSD
		l.GCP.LastSyncedMonth = monthKey
		l.GCP.LastSyncedSpend = 0
	}
	if delta > 0.0001 {
		updated, _, _ := DepleteFIFO(l.GCP.Buckets, delta, now.UTC())
		l.GCP.Buckets = updated
		l.GCP.LastSyncedSpend = round2(cumulativeUSD)
		return round2(delta)
	}
	return 0
}

// LogColabUsage computes CCUs for <gpu> * <hours> and deducts them FIFO from the oldest active 90-day batch.
func (l *Ledger) LogColabUsage(gpu string, hours float64, rates map[string]float64, now time.Time) (deducted float64, rate float64, shortfall float64, err error) {
	key := strings.ToLower(strings.TrimSpace(gpu))
	rate, ok := rates[key]
	if !ok || rate <= 0 {
		return 0, 0, 0, fmt.Errorf("unknown GPU %q (supported: %s)", gpu, formatRateKeys(rates))
	}
	if hours <= 0 || math.IsNaN(hours) || math.IsInf(hours, 0) {
		return 0, 0, 0, fmt.Errorf("hours must be a positive number (got %v)", hours)
	}
	l.AdvanceCycles(now)
	ccuNeeded := round2(rate * hours)
	updated, dec, short := DepleteFIFO(l.Colab.Buckets, ccuNeeded, now.UTC())
	l.Colab.Buckets = updated
	return round2(dec), rate, round2(short), nil
}

// SyncColabLiveBalance reconciles Colab FIFO buckets with an authoritative live
// CCU balance reported by /tun/m/ccu-info or `colab usage`:
//   - If liveBalance < tracked total: depletes the difference FIFO from oldest 90-day batch.
//   - If liveBalance > tracked total: seeds/expands FIFO batches so accumulated CCUs appear accurately.
func (l *Ledger) SyncColabLiveBalance(liveBalance, hourlyRate float64, activeVMs int, now time.Time) {
	nowUTC := now.UTC()
	l.AdvanceCycles(nowUTC)

	if liveBalance < 0 {
		liveBalance = 0
	}
	l.Colab.ActiveRatePerHr = round2(math.Max(0, hourlyRate))
	if activeVMs < 0 {
		activeVMs = 0
	}
	l.Colab.ActiveVMs = activeVMs

	tracked := 0.0
	for _, b := range l.Colab.Buckets {
		tracked += b.Remaining
	}
	diff := round2(tracked - liveBalance)
	if diff > 0.01 {
		updated, _, _ := DepleteFIFO(l.Colab.Buckets, diff, nowUTC)
		l.Colab.Buckets = updated
	} else if diff < -0.01 {
		_ = l.SetBalance("colab_ccu", liveBalance, 0, nowUTC)
	}
}

// LogGoogleAICredits deducts AI Credits from the monthly expiring pool first,
// spilling over into non-expiring TopUpCredits if monthly credits are exhausted.
func (l *Ledger) LogGoogleAICredits(amount float64, now time.Time) (fromMonthly, fromTopUp, shortfall float64, err error) {
	if amount <= 0 || math.IsNaN(amount) || math.IsInf(amount, 0) {
		return 0, 0, 0, fmt.Errorf("credits must be a positive number (got %v)", amount)
	}
	l.AdvanceCycles(now)

	monthlyRem := math.Max(0, l.GoogleAICredits.MonthlyGrantCredits-l.GoogleAICredits.SpentMonthlyCredits)
	takeMonthly := math.Min(monthlyRem, amount)
	l.GoogleAICredits.SpentMonthlyCredits = round2(l.GoogleAICredits.SpentMonthlyCredits + takeMonthly)
	need := round2(amount - takeMonthly)

	takeTopUp := math.Min(math.Max(0, l.GoogleAICredits.TopUpCredits), need)
	l.GoogleAICredits.TopUpCredits = round2(math.Max(0, l.GoogleAICredits.TopUpCredits-takeTopUp))
	short := round2(math.Max(0, need-takeTopUp))

	return round2(takeMonthly), round2(takeTopUp), short, nil
}

// AddBucket inserts a manually seeded FIFO rollover bucket (for previously accumulated
// GCP 12-month credits or Colab 90-day CCUs) with an explicit expiry date.
func (l *Ledger) AddBucket(pool string, amount float64, expiresAt time.Time, now time.Time) error {
	if amount <= 0 || math.IsNaN(amount) || math.IsInf(amount, 0) {
		return fmt.Errorf("bucket amount must be positive (got %v)", amount)
	}
	nowUTC := now.UTC()
	expUTC := expiresAt.UTC()
	if !expUTC.After(nowUTC) {
		return fmt.Errorf("expiry date %s must be in the future", expUTC.Format("2006-01-02"))
	}
	l.AdvanceCycles(nowUTC)

	switch strings.ToLower(strings.TrimSpace(pool)) {
	case "gcp_credits":
		grantedAt := expUTC.AddDate(0, -GCPRolloverMonths, 0)
		l.GCP.Buckets = append(l.GCP.Buckets, Bucket{
			ID:        fmt.Sprintf("gcp-seed-%s", expUTC.Format("2006-01-02")),
			GrantedAt: grantedAt,
			ExpiresAt: expUTC,
			Total:     round2(math.Max(amount, l.GCP.MonthlyGrantUSD)),
			Remaining: round2(amount),
		})
		l.GCP.Buckets = pruneAndSortBuckets(l.GCP.Buckets, nowUTC)
		return nil
	case "colab_ccu":
		grantedAt := expUTC.Add(-ColabRolloverDays * 24 * time.Hour)
		l.Colab.Buckets = append(l.Colab.Buckets, Bucket{
			ID:        fmt.Sprintf("colab-seed-%s", expUTC.Format("2006-01-02")),
			GrantedAt: grantedAt,
			ExpiresAt: expUTC,
			Total:     round2(math.Max(amount, l.Colab.MonthlyGrantCCU)),
			Remaining: round2(amount),
		})
		l.Colab.Buckets = pruneAndSortBuckets(l.Colab.Buckets, nowUTC)
		return nil
	default:
		return fmt.Errorf("add-bucket supports gcp_credits or colab_ccu (got %q)", pool)
	}
}

// SetBalance sets the current observed balance of a pool directly so users can seed
// previously accumulated credits (GCP 12m buckets, Colab 90d banked CCUs, Google AI Credits,
// or OpenAI remaining/prepaid balance) without manually crafting ledger.json.
func (l *Ledger) SetBalance(pool string, remaining float64, extra float64, now time.Time) error {
	if remaining < 0 || math.IsNaN(remaining) || math.IsInf(remaining, 0) {
		return fmt.Errorf("balance must be >= 0 (got %v)", remaining)
	}
	if extra < 0 || math.IsNaN(extra) || math.IsInf(extra, 0) {
		return fmt.Errorf("extra/top-up balance must be >= 0 (got %v)", extra)
	}
	nowUTC := now.UTC()
	l.AdvanceCycles(nowUTC)

	switch strings.ToLower(strings.TrimSpace(pool)) {
	case "openai_api":
		if remaining > l.OpenAI.MonthlyGrantUSD {
			// Overflow above the monthly grant is treated as prepaid balance unless extra was specified.
			l.OpenAI.CurrentCycleGrantUSD = 0
			l.OpenAI.SpentUSD = 0
			if extra > 0 {
				l.OpenAI.PrepaidBalanceUSD = round2(extra)
			} else {
				l.OpenAI.PrepaidBalanceUSD = round2(remaining - l.OpenAI.MonthlyGrantUSD)
			}
		} else {
			// Anchor this cycle's effective grant to (remaining + live API spend) so subsequent
			// /v1/organization/costs syncs preserve pro-rated grants and accurately deduct new spend.
			effective := round2(remaining + l.OpenAI.SpentUSD)
			if math.Abs(effective-l.OpenAI.MonthlyGrantUSD) < 0.005 {
				l.OpenAI.CurrentCycleGrantUSD = 0
			} else {
				l.OpenAI.CurrentCycleGrantUSD = effective
			}
			l.OpenAI.PrepaidBalanceUSD = round2(extra)
		}
		return nil

	case "gcp_credits":
		grant := l.GCP.MonthlyGrantUSD
		if grant <= 0 {
			grant = GCPMonthlyGrantUSD
		}
		curStart, _ := CycleBounds(nowUTC, l.GCP.CycleStartDay)
		buckets := buildSeededMonthlyBuckets("gcp", remaining, grant, curStart, 12, func(g time.Time) time.Time {
			return g.AddDate(0, GCPRolloverMonths, 0)
		})
		l.GCP.Buckets = pruneAndSortBuckets(buckets, nowUTC)
		l.GCP.LastGrantedAt = curStart
		return nil

	case "colab_ccu":
		grant := l.Colab.MonthlyGrantCCU
		if grant <= 0 {
			grant = ColabMonthlyGrantCCU
		}
		totalCCU := round2(remaining + extra)
		curStart, _ := CycleBounds(nowUTC, l.Colab.CycleStartDay)
		buckets := buildSeededMonthlyBuckets("colab", totalCCU, grant, curStart, 3, func(g time.Time) time.Time {
			return g.Add(ColabRolloverDays * 24 * time.Hour)
		})
		l.Colab.Buckets = pruneAndSortBuckets(buckets, nowUTC)
		l.Colab.LastGrantedAt = curStart
		return nil

	case "google_ai_credits":
		grant := l.GoogleAICredits.MonthlyGrantCredits
		if grant <= 0 {
			grant = GoogleAIMonthlyGrantCredits
		}
		if remaining > grant {
			l.GoogleAICredits.SpentMonthlyCredits = 0
			if extra > 0 {
				l.GoogleAICredits.TopUpCredits = round2(extra)
			} else {
				l.GoogleAICredits.TopUpCredits = round2(remaining - grant)
			}
		} else {
			l.GoogleAICredits.SpentMonthlyCredits = round2(grant - remaining)
			l.GoogleAICredits.TopUpCredits = round2(extra)
		}
		return nil

	default:
		return fmt.Errorf("unknown pool %q (expected openai_api, gcp_credits, colab_ccu, or google_ai_credits)", pool)
	}
}

// buildSeededMonthlyBuckets distributes an accumulated balance across newest -> older monthly
// FIFO batches (up to maxMonths) so older banked credits sit at the front of the FIFO queue.
func buildSeededMonthlyBuckets(prefix string, totalRemaining, monthlyGrant float64, curStart time.Time, maxMonths int, expiryFn func(time.Time) time.Time) []Bucket {
	if totalRemaining <= 0 {
		return []Bucket{
			{
				ID:        fmt.Sprintf("%s-%s", prefix, curStart.Format("2006-01-02")),
				GrantedAt: curStart,
				ExpiresAt: expiryFn(curStart),
				Total:     round2(monthlyGrant),
				Remaining: 0,
			},
		}
	}

	buckets := make([]Bucket, 0, maxMonths)
	left := round2(totalRemaining)
	for m := 0; m < maxMonths && left > 0; m++ {
		grantedAt := curStart.AddDate(0, -m, 0)
		var alloc float64
		if m == maxMonths-1 {
			// Put any remaining balance into the oldest slot so totalRemaining is preserved verbatim.
			alloc = left
		} else {
			alloc = math.Min(monthlyGrant, left)
		}
		totalCap := math.Max(monthlyGrant, alloc)
		buckets = append(buckets, Bucket{
			ID:        fmt.Sprintf("%s-%s", prefix, grantedAt.Format("2006-01-02")),
			GrantedAt: grantedAt,
			ExpiresAt: expiryFn(grantedAt),
			Total:     round2(totalCap),
			Remaining: round2(alloc),
		})
		left = round2(left - alloc)
	}
	return buckets
}

// SetClaim updates the claim flag on openai_api or gcp_credits.
func (l *Ledger) SetClaim(pool string, claimed bool, now time.Time) error {
	nowUTC := now.UTC()
	switch strings.ToLower(strings.TrimSpace(pool)) {
	case "openai_api":
		l.OpenAI.Claimed = claimed
		if claimed {
			t := nowUTC
			l.OpenAI.ClaimedAt = &t
		} else {
			l.OpenAI.ClaimedAt = nil
		}
		return nil
	case "gcp_credits":
		l.GCP.Claimed = claimed
		if claimed {
			t := nowUTC
			l.GCP.ClaimedAt = &t
		} else {
			l.GCP.ClaimedAt = nil
		}
		return nil
	default:
		return fmt.Errorf("unknown claimable pool %q (expected openai_api or gcp_credits)", pool)
	}
}

// ToggleClaim flips the claim state of openai_api or gcp_credits and returns the new value.
func (l *Ledger) ToggleClaim(pool string, now time.Time) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(pool)) {
	case "openai_api":
		next := !l.OpenAI.Claimed
		return next, l.SetClaim("openai_api", next, now)
	case "gcp_credits":
		next := !l.GCP.Claimed
		return next, l.SetClaim("gcp_credits", next, now)
	default:
		return false, fmt.Errorf("pool %q does not support manual claim toggling", pool)
	}
}

// DepleteFIFO removes expired buckets, sorts remaining batches by earliest expiry first,
// and depletes `amount` FIFO across batches.
func DepleteFIFO(buckets []Bucket, amount float64, now time.Time) (updated []Bucket, deducted float64, shortfall float64) {
	active := pruneAndSortBuckets(buckets, now.UTC())
	if len(active) == 0 {
		return active, 0, amount
	}

	need := amount
	for i := range active {
		if need <= 0 {
			break
		}
		if active[i].Remaining <= 0 {
			continue
		}
		take := math.Min(active[i].Remaining, need)
		active[i].Remaining = round4(active[i].Remaining - take)
		if active[i].Remaining < 0.0001 {
			active[i].Remaining = 0
		}
		deducted += take
		need = round4(need - take)
	}

	if need < 0.0001 {
		need = 0
	}

	kept := make([]Bucket, 0, len(active))
	for _, b := range active {
		if b.Remaining > 0 {
			kept = append(kept, b)
		}
	}
	if len(kept) == 0 && len(active) > 0 {
		kept = append(kept, active[len(active)-1])
	}

	return kept, round4(deducted), round4(need)
}

// Snapshot computes the shared state.json contract at timestamp now.
func (l *Ledger) Snapshot(now time.Time) StateSnapshot {
	nowUTC := now.UTC()
	l.AdvanceCycles(nowUTC)

	alerts := make([]Alert, 0)

	// ── 1. OpenAI API pool ──────────────────────────────────────────────────
	oaiTotal := l.effectiveOpenAIGrant()
	oaiRemaining := round2(clampFloat(oaiTotal-l.OpenAI.SpentUSD, 0, oaiTotal))
	oaiUsed := round2(oaiTotal - oaiRemaining)
	oaiUsedPct := round1((oaiUsed / oaiTotal) * 100.0)
	oaiOverflow := math.Max(0, l.OpenAI.SpentUSD-oaiTotal)
	oaiPrepaid := round2(math.Max(0, l.OpenAI.PrepaidBalanceUSD-oaiOverflow))

	cycleDur := l.OpenAI.CurrentCycleResetAt.Sub(l.OpenAI.CurrentCycleStart).Hours() / 24.0
	if cycleDur <= 0 {
		cycleDur = 30.0
	}
	elapsedDays := clampFloat(nowUTC.Sub(l.OpenAI.CurrentCycleStart).Hours()/24.0, 0, cycleDur)
	idealSpend := round2(oaiTotal * (elapsedDays / cycleDur))

	remHours := l.OpenAI.CurrentCycleResetAt.Sub(nowUTC).Hours()
	daysLeft := int(math.Ceil(remHours / 24.0))
	if daysLeft < 0 {
		daysLeft = 0
	}

	dailyTargetUSD := 0.0
	if oaiRemaining > 0 {
		denom := math.Max(float64(daysLeft), 1.0)
		dailyTargetUSD = round2(oaiRemaining / denom)
	}

	oaiStatus := StatusOK
	if oaiRemaining <= 0 {
		oaiStatus = StatusDepleted
	} else if !l.OpenAI.Claimed {
		oaiStatus = StatusClaimPending
	} else if (daysLeft <= 7 && oaiRemaining > oaiTotal*0.20) || (idealSpend-oaiUsed > oaiTotal*0.15) {
		oaiStatus = StatusUnderBurning
	}

	if !l.OpenAI.Claimed {
		claimDue := 0
		if !l.OpenAI.SubscriptionStartedAt.IsZero() {
			claimReadyAt := l.OpenAI.SubscriptionStartedAt.Add(OpenAIClaimGraceDays * 24 * time.Hour)
			claimDue = int(math.Ceil(claimReadyAt.Sub(nowUTC).Hours() / 24.0))
			if claimDue < 0 {
				claimDue = 0
			}
		}
		alerts = append(alerts, Alert{
			ID:        "oai_claim",
			Severity:  "warn",
			Title:     fmt.Sprintf("Manual Claim Pending · $%.0f OpenAI API Grant", oaiTotal),
			DueInDays: claimDue,
			ActionURL: OpenAIBillingURL,
		})
	}

	oaiPool := OpenAIPool{
		Label:             "OpenAI API",
		Remaining:         oaiRemaining,
		Total:             round2(oaiTotal),
		PrepaidBalanceUSD: oaiPrepaid,
		UsedPct:           oaiUsedPct,
		PaceTargetUSD:     idealSpend,
		DailyTargetUSD:    dailyTargetUSD,
		Unit:              "USD",
		ResetAt:           l.OpenAI.CurrentCycleResetAt,
		DaysLeft:          daysLeft,
		Rollover:          false,
		Claimed:           l.OpenAI.Claimed,
		Status:            oaiStatus,
		Usage:             l.OpenAI.CycleUsage,
	}

	// ── 2. GCP Ultra pool (12-month FIFO) ───────────────────────────────────
	gcpBuckets := pruneAndSortBuckets(l.GCP.Buckets, nowUTC)
	gcpRemaining := 0.0
	gcpTotal := 0.0
	var gcpNextExpiry time.Time
	gcpSummaries := make([]BucketSummary, 0, len(gcpBuckets))

	for _, b := range gcpBuckets {
		gcpRemaining += b.Remaining
		gcpTotal += b.Total
		if b.Remaining > 0 {
			if gcpNextExpiry.IsZero() {
				gcpNextExpiry = b.ExpiresAt
			}
			gcpSummaries = append(gcpSummaries, BucketSummary{
				Remaining: round2(b.Remaining),
				Total:     round2(b.Total),
				GrantedAt: b.GrantedAt,
				ExpiresAt: b.ExpiresAt,
			})
		}
	}
	if gcpTotal <= 0 {
		gcpTotal = l.GCP.MonthlyGrantUSD
	}
	if gcpNextExpiry.IsZero() && len(gcpBuckets) > 0 {
		gcpNextExpiry = gcpBuckets[len(gcpBuckets)-1].ExpiresAt
	}
	if gcpNextExpiry.IsZero() {
		gcpNextExpiry = nowUTC.AddDate(0, GCPRolloverMonths, 0)
	}

	gcpRemaining = round2(gcpRemaining)
	gcpTotal = round2(gcpTotal)
	gcpUsedPct := round1(clampFloat(((gcpTotal-gcpRemaining)/gcpTotal)*100.0, 0, 100))

	gcpStatus := StatusOK
	if !l.GCP.Claimed {
		gcpStatus = StatusClaimPending
		alerts = append(alerts, Alert{
			ID:        "gcp_claim",
			Severity:  "warn",
			Title:     fmt.Sprintf("Link Google Developer Benefit · $%.0f/mo GCP Credits", l.GCP.MonthlyGrantUSD),
			DueInDays: 0,
			ActionURL: GCPBillingURL,
		})
	} else if gcpRemaining <= 0 {
		gcpStatus = StatusDepleted
	} else if gcpNextExpiry.Sub(nowUTC) <= 14*24*time.Hour {
		gcpStatus = StatusExpiringSoon
	}

	gcpPool := GCPPool{
		Label:        "GCP Ultra",
		Remaining:    gcpRemaining,
		Total:        gcpTotal,
		UsedPct:      gcpUsedPct,
		Unit:         "USD",
		NextExpiryAt: gcpNextExpiry,
		Rollover:     true,
		Claimed:      l.GCP.Claimed,
		Status:       gcpStatus,
		Buckets:      gcpSummaries,
	}

	// ── 3. Colab CCU pool (90-day FIFO) ─────────────────────────────────────
	colabBuckets := pruneAndSortBuckets(l.Colab.Buckets, nowUTC)
	colabSummaries := make([]BucketSummary, 0, len(colabBuckets))
	for _, b := range colabBuckets {
		if b.Remaining > 0 {
			colabSummaries = append(colabSummaries, BucketSummary{
				Remaining: round2(b.Remaining),
				Total:     round2(b.Total),
				GrantedAt: b.GrantedAt,
				ExpiresAt: b.ExpiresAt,
			})
		}
	}

	colabTotal := int(math.Round(l.Colab.MonthlyGrantCCU))
	colabRemaining := 0
	bankedExtra := 0
	var colabNextExpiry time.Time
	dailyTargetCCU := 0
	colabUsedPct := 0.0

	if len(colabBuckets) > 0 {
		newest := colabBuckets[len(colabBuckets)-1]
		colabTotal = int(math.Round(newest.Total))
		colabRemaining = int(math.Round(newest.Remaining))

		olderSum := 0.0
		for i := 0; i < len(colabBuckets)-1; i++ {
			olderSum += colabBuckets[i].Remaining
		}
		bankedExtra = int(math.Round(olderSum))

		if newest.Total > 0 {
			colabUsedPct = round1(clampFloat(((newest.Total-newest.Remaining)/newest.Total)*100.0, 0, 100))
		}

		var earliest *Bucket
		for i := range colabBuckets {
			if colabBuckets[i].Remaining > 0 {
				earliest = &colabBuckets[i]
				break
			}
		}
		if earliest != nil {
			colabNextExpiry = earliest.ExpiresAt
			daysToExp := math.Max(math.Ceil(earliest.ExpiresAt.Sub(nowUTC).Hours()/24.0), 1.0)
			dailyTargetCCU = int(math.Round(earliest.Remaining / daysToExp))
			if dailyTargetCCU < 1 {
				dailyTargetCCU = 1
			}
		} else {
			colabNextExpiry = newest.ExpiresAt
		}
	} else {
		colabNextExpiry = nowUTC.Add(ColabRolloverDays * 24 * time.Hour)
	}

	colabStatus := StatusOK
	if colabRemaining+bankedExtra <= 0 {
		colabStatus = StatusDepleted
	} else if !colabNextExpiry.IsZero() && colabNextExpiry.Sub(nowUTC) <= 7*24*time.Hour {
		colabStatus = StatusExpiringSoon
	}

	colabPool := ColabPool{
		Label:           "Colab CCUs",
		Remaining:       colabRemaining,
		Total:           colabTotal,
		BankedExtra:     bankedExtra,
		UsedPct:         colabUsedPct,
		DailyTargetCCU:  dailyTargetCCU,
		ActiveRatePerHr: round2(l.Colab.ActiveRatePerHr),
		ActiveVMs:       l.Colab.ActiveVMs,
		Unit:            "CCU",
		NextExpiryAt:    colabNextExpiry,
		Rollover:        true,
		Claimed:         true,
		Status:          colabStatus,
		Buckets:         colabSummaries,
	}

	// ── 4. Google AI Credits (Flow / Whisk / Veo — hard monthly reset + top-up) ──
	aiTotal := l.GoogleAICredits.MonthlyGrantCredits
	if aiTotal <= 0 {
		aiTotal = GoogleAIMonthlyGrantCredits
	}
	aiRemFloat := clampFloat(aiTotal-l.GoogleAICredits.SpentMonthlyCredits, 0, aiTotal)
	aiUsedFloat := aiTotal - aiRemFloat
	aiUsedPct := round1((aiUsedFloat / aiTotal) * 100.0)

	aiCycleDur := l.GoogleAICredits.CurrentCycleResetAt.Sub(l.GoogleAICredits.CurrentCycleStart).Hours() / 24.0
	if aiCycleDur <= 0 {
		aiCycleDur = 30.0
	}
	aiElapsed := clampFloat(nowUTC.Sub(l.GoogleAICredits.CurrentCycleStart).Hours()/24.0, 0, aiCycleDur)
	aiIdealSpend := aiTotal * (aiElapsed / aiCycleDur)
	aiDaysLeft := int(math.Ceil(l.GoogleAICredits.CurrentCycleResetAt.Sub(nowUTC).Hours() / 24.0))
	if aiDaysLeft < 0 {
		aiDaysLeft = 0
	}
	aiDailyTarget := 0
	if aiRemFloat > 0 {
		aiDailyTarget = int(math.Round(aiRemFloat / math.Max(float64(aiDaysLeft), 1.0)))
	}

	aiStatus := StatusOK
	if aiRemFloat <= 0 && l.GoogleAICredits.TopUpCredits <= 0 {
		aiStatus = StatusDepleted
	} else if (aiDaysLeft <= 7 && aiRemFloat > aiTotal*0.20) || (aiIdealSpend-aiUsedFloat > aiTotal*0.15) {
		aiStatus = StatusUnderBurning
	}

	aiPool := GoogleAICreditsPool{
		Label:              "AI Credits",
		Remaining:          int(math.Round(aiRemFloat)),
		Total:              int(math.Round(aiTotal)),
		TopUpCredits:       int(math.Round(math.Max(0, l.GoogleAICredits.TopUpCredits))),
		UsedPct:            aiUsedPct,
		PaceTargetCredits:  int(math.Round(aiIdealSpend)),
		DailyTargetCredits: aiDailyTarget,
		Unit:               "CREDITS",
		ResetAt:            l.GoogleAICredits.CurrentCycleResetAt,
		DaysLeft:           aiDaysLeft,
		Rollover:           false,
		Claimed:            true,
		Status:             aiStatus,
	}

	return StateSnapshot{
		UpdatedAt: nowUTC,
		Alerts:    alerts,
		Pools: Pools{
			OpenAIAPI:       oaiPool,
			GCPCredits:      gcpPool,
			ColabCCU:        colabPool,
			GoogleAICredits: aiPool,
		},
		UsageLimits: UsageLimits{
			Codex:        normalizeCodexLimits(l.CodexLimits),
			GoogleAIPlan: normalizeGoogleAIPlanLimits(l.GoogleAILimits),
		},
	}
}

func pruneAndSortBuckets(buckets []Bucket, nowUTC time.Time) []Bucket {
	active := make([]Bucket, 0, len(buckets))
	for _, b := range buckets {
		if b.ExpiresAt.After(nowUTC) {
			active = append(active, b)
		}
	}
	sort.Slice(active, func(i, j int) bool {
		if active[i].ExpiresAt.Equal(active[j].ExpiresAt) {
			return active[i].GrantedAt.Before(active[j].GrantedAt)
		}
		return active[i].ExpiresAt.Before(active[j].ExpiresAt)
	})
	return active
}

func clampDay(day int) int {
	if day < 1 {
		return 1
	}
	if day > 28 {
		return 28
	}
	return day
}

func clampFloat(v, minV, maxV float64) float64 {
	if v < minV {
		return minV
	}
	if v > maxV {
		return maxV
	}
	return v
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}

func formatRateKeys(rates map[string]float64) string {
	keys := make([]string, 0, len(rates))
	for k := range rates {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return strings.Join(keys, ", ")
}
