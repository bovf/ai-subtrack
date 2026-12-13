package ledger

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

const (
	SchemaVersion = 1

	OpenAIMonthlyGrantUSD = 100.00
	GCPMonthlyGrantUSD    = 40.00
	ColabMonthlyGrantCCU  = 2000.0

	OpenAIClaimGraceDays = 7
	GCPRolloverMonths    = 12
	ColabRolloverDays    = 90

	OpenAIBillingURL = "https://platform.openai.com/settings/organization/billing/overview"
	GCPBillingURL    = "https://console.cloud.google.com/billing"
	ColabBillingURL  = "https://colab.research.google.com/"

	StatusOK           = "OK"
	StatusUnderBurning = "UNDER_BURNING"
	StatusClaimPending = "CLAIM_PENDING"
	StatusDepleted     = "DEPLETED"
	StatusExpiringSoon = "EXPIRING_SOON"
)

// Bucket represents a single time-bound credit grant depleted FIFO.
type Bucket struct {
	ID        string    `json:"id"`
	GrantedAt time.Time `json:"granted_at"`
	ExpiresAt time.Time `json:"expires_at"`
	Total     float64   `json:"total"`
	Remaining float64   `json:"remaining"`
}

// OpenAILedger tracks the ChatGPT Pro $100/mo API credit pool (hard cycle reset, no rollover).
type OpenAILedger struct {
	SubscriptionStartedAt time.Time  `json:"subscription_started_at"`
	CycleStartDay         int        `json:"cycle_start_day"`
	CurrentCycleStart     time.Time  `json:"current_cycle_start"`
	CurrentCycleResetAt   time.Time  `json:"current_cycle_reset_at"`
	MonthlyGrantUSD       float64    `json:"monthly_grant_usd"`
	SpentUSD              float64    `json:"spent_usd"`
	Claimed               bool       `json:"claimed"`
	ClaimedAt             *time.Time `json:"claimed_at,omitempty"`
}

// GCPLedger tracks the Google AI Ultra $40/mo Cloud credits (12-month FIFO rollover).
type GCPLedger struct {
	CycleStartDay   int        `json:"cycle_start_day"`
	MonthlyGrantUSD float64    `json:"monthly_grant_usd"`
	Claimed         bool       `json:"claimed"`
	ClaimedAt       *time.Time `json:"claimed_at,omitempty"`
	LastGrantedAt   time.Time  `json:"last_granted_at"`
	LastSyncedSpend float64    `json:"last_synced_spend"`
	LastSyncedMonth string     `json:"last_synced_month,omitempty"`
	Buckets         []Bucket   `json:"buckets"`
}

// ColabLedger tracks the Google AI Ultra 2,000 CCU/mo Colab pool (90-day FIFO rollover).
type ColabLedger struct {
	CycleStartDay   int       `json:"cycle_start_day"`
	MonthlyGrantCCU float64   `json:"monthly_grant_ccu"`
	LastGrantedAt   time.Time `json:"last_granted_at"`
	Buckets         []Bucket  `json:"buckets"`
}

// Ledger is the durable backing model persisted to ~/.local/state/subtrack/ledger.json.
type Ledger struct {
	Version int          `json:"version"`
	OpenAI  OpenAILedger `json:"openai_api"`
	GCP     GCPLedger    `json:"gcp_credits"`
	Colab   ColabLedger  `json:"colab_ccu"`
}

// StateSnapshot is the shared contract written atomically to ~/.local/state/subtrack/state.json.
type StateSnapshot struct {
	UpdatedAt time.Time `json:"updated_at"`
	Alerts    []Alert   `json:"alerts"`
	Pools     Pools     `json:"pools"`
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
	OpenAIAPI  OpenAIPool `json:"openai_api"`
	GCPCredits GCPPool    `json:"gcp_credits"`
	ColabCCU   ColabPool  `json:"colab_ccu"`
}

// BucketSummary exposes active FIFO batches in state.json for CLI/UI inspection.
type BucketSummary struct {
	Remaining float64   `json:"remaining"`
	Total     float64   `json:"total"`
	GrantedAt time.Time `json:"granted_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// OpenAIPool is the state.json representation of ChatGPT Pro's $100/mo API credit pool.
type OpenAIPool struct {
	Label          string    `json:"label"`
	Remaining      float64   `json:"remaining"`
	Total          float64   `json:"total"`
	UsedPct        float64   `json:"used_pct"`
	PaceTargetUSD  float64   `json:"pace_target_usd"`
	DailyTargetUSD float64   `json:"daily_target_usd"`
	Unit           string    `json:"unit"`
	ResetAt        time.Time `json:"reset_at"`
	DaysLeft       int       `json:"days_left"`
	Rollover       bool      `json:"rollover"`
	Claimed        bool      `json:"claimed"`
	Status         string    `json:"status"`
}

// GCPPool is the state.json representation of Google AI Ultra's $40/mo GCP credit pool.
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
	Label          string          `json:"label"`
	Remaining      int             `json:"remaining"`
	Total          int             `json:"total"`
	BankedExtra    int             `json:"banked_extra"`
	UsedPct        float64         `json:"used_pct"`
	DailyTargetCCU int             `json:"daily_target_ccu"`
	Unit           string          `json:"unit"`
	NextExpiryAt   time.Time       `json:"next_expiry_at"`
	Rollover       bool            `json:"rollover"`
	Claimed        bool            `json:"claimed"`
	Status         string          `json:"status"`
	Buckets        []BucketSummary `json:"buckets,omitempty"`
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

	l := &Ledger{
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
	}
	return l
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

	// 1. OpenAI: hard reset at cycle end (rollover = false). Claim persists once claimed.
	l.OpenAI.CycleStartDay = clampDay(l.OpenAI.CycleStartDay)
	if l.OpenAI.MonthlyGrantUSD <= 0 {
		l.OpenAI.MonthlyGrantUSD = OpenAIMonthlyGrantUSD
	}
	oaiStart, oaiReset := CycleBounds(nowUTC, l.OpenAI.CycleStartDay)
	if l.OpenAI.CurrentCycleResetAt.IsZero() || !nowUTC.Before(l.OpenAI.CurrentCycleResetAt) || !oaiStart.Equal(l.OpenAI.CurrentCycleStart) {
		if !l.OpenAI.CurrentCycleResetAt.IsZero() && !nowUTC.Before(l.OpenAI.CurrentCycleResetAt) {
			// Hard reset forfeits unused balance and resets spend for the fresh cycle.
			l.OpenAI.SpentUSD = 0
		}
		l.OpenAI.CurrentCycleStart = oaiStart
		l.OpenAI.CurrentCycleResetAt = oaiReset
	}

	// 2. GCP: 12-month expiration FIFO rollover ($40/mo).
	l.GCP.CycleStartDay = clampDay(l.GCP.CycleStartDay)
	if l.GCP.MonthlyGrantUSD <= 0 {
		l.GCP.MonthlyGrantUSD = GCPMonthlyGrantUSD
	}
	gcpCurStart, _ := CycleBounds(nowUTC, l.GCP.CycleStartDay)
	if l.GCP.LastGrantedAt.IsZero() {
		l.GCP.LastGrantedAt = gcpCurStart.AddDate(0, -1, 0)
	}
	// Issue any monthly grants missed since LastGrantedAt (cap lookback to 12 months).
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

	// 3. Colab: 90-day FIFO rollover (2,000 CCU/mo).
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
}

// ApplyOpenAISpend sets the observed cumulative spend for the current OpenAI billing cycle.
func (l *Ledger) ApplyOpenAISpend(spentUSD float64, now time.Time) {
	l.AdvanceCycles(now)
	if spentUSD < 0 {
		spentUSD = 0
	}
	if spentUSD > l.OpenAI.MonthlyGrantUSD {
		spentUSD = l.OpenAI.MonthlyGrantUSD
	}
	l.OpenAI.SpentUSD = round2(spentUSD)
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

	// Keep non-empty batches; if all batches reached 0, retain the newest unexpired batch as 0/total.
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

	// ── OpenAI API pool ─────────────────────────────────────────────────────
	oaiTotal := l.OpenAI.MonthlyGrantUSD
	if oaiTotal <= 0 {
		oaiTotal = OpenAIMonthlyGrantUSD
	}
	oaiRemaining := round2(clampFloat(oaiTotal-l.OpenAI.SpentUSD, 0, oaiTotal))
	oaiUsed := round2(oaiTotal - oaiRemaining)
	oaiUsedPct := round1((oaiUsed / oaiTotal) * 100.0)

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
			Title:     "Manual Claim Pending · $100 OpenAI API Grant",
			DueInDays: claimDue,
			ActionURL: OpenAIBillingURL,
		})
	}

	oaiPool := OpenAIPool{
		Label:          "OpenAI API",
		Remaining:      oaiRemaining,
		Total:          round2(oaiTotal),
		UsedPct:        oaiUsedPct,
		PaceTargetUSD:  idealSpend,
		DailyTargetUSD: dailyTargetUSD,
		Unit:           "USD",
		ResetAt:        l.OpenAI.CurrentCycleResetAt,
		DaysLeft:       daysLeft,
		Rollover:       false,
		Claimed:        l.OpenAI.Claimed,
		Status:         oaiStatus,
	}

	// ── GCP Ultra pool (12-month FIFO) ──────────────────────────────────────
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
			Title:     "Link Google Developer Benefit · $40/mo GCP Credits",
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

	// ── Colab CCU pool (90-day FIFO) ────────────────────────────────────────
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

		// Find earliest non-empty batch for next expiry and daily burn target.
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
		Label:          "Colab CCUs",
		Remaining:      colabRemaining,
		Total:          colabTotal,
		BankedExtra:    bankedExtra,
		UsedPct:        colabUsedPct,
		DailyTargetCCU: dailyTargetCCU,
		Unit:           "CCU",
		NextExpiryAt:   colabNextExpiry,
		Rollover:       true,
		Claimed:        true,
		Status:         colabStatus,
		Buckets:        colabSummaries,
	}

	return StateSnapshot{
		UpdatedAt: nowUTC,
		Alerts:    alerts,
		Pools: Pools{
			OpenAIAPI:  oaiPool,
			GCPCredits: gcpPool,
			ColabCCU:   colabPool,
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
