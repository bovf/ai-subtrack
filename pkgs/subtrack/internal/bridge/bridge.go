package bridge

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/local/ai-subtrack/pkgs/subtrack/internal/config"
	"github.com/local/ai-subtrack/pkgs/subtrack/internal/ledger"
	"github.com/local/ai-subtrack/pkgs/subtrack/internal/state"
)

//go:embed assets/subtrack-bridge.user.js
var embeddedUserscript []byte

var allowedWebOrigins = map[string]bool{
	"https://labs.google":                true,
	"https://flow.google.com":            true,
	"https://platform.openai.com":        true,
	"https://console.cloud.google.com":   true,
	"https://accounts.google.com":        false,
}

// Options configures the local loopback browser-bridge HTTP server.
type Options struct {
	Addr        string
	Token       string
	ConfigPath  string
	LedgerPath  string
	StatePath   string
	Lock        *sync.Mutex
	Now         func() time.Time
	Logf        func(format string, args ...any)
	OnUpdate    func(kind string, snap ledger.StateSnapshot)
}

// Server hosts the loopback-only HTTP receiver that lets any $BROWSER (via the
// tiny unpacked WebExtension or cross-browser Userscript) push live Flow AI Credits
// or OpenAI credit grants into ledger.json and state.json.
type Server struct {
	opts     Options
	httpSrv  *http.Server
	listener net.Listener
}

// FlowCreditsPayload holds the normalized result decoded from a Google Labs Flow
// `batchexecute?rpcids=nzlxg` response frame or direct JSON push.
type FlowCreditsPayload struct {
	Remaining    float64
	TopUp        float64
	MonthlyTotal float64
	ResetAt      time.Time
	Source       string
}

// OpenAIGrantsPayload holds the normalized result decoded from OpenAI's
// `/v1/dashboard/billing/credit_grants` response or direct JSON push.
type OpenAIGrantsPayload struct {
	ExpiringRemaining float64
	PrepaidRemaining  float64
	ResetAt           time.Time
	Source            string
}

// IsLoopbackAddr verifies that addr resolves strictly to a loopback host (127.0.0.1, ::1, localhost).
func IsLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Start binds the loopback HTTP listener and serves requests in a background goroutine.
func Start(opts Options) (*Server, error) {
	addr := strings.TrimSpace(opts.Addr)
	if addr == "" {
		return nil, fmt.Errorf("bridge address is empty")
	}
	if !IsLoopbackAddr(addr) {
		return nil, fmt.Errorf("refusing non-loopback bridge_addr %q (must bind 127.0.0.1, ::1, or localhost)", addr)
	}
	if opts.Lock == nil {
		opts.Lock = &sync.Mutex{}
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("listen bridge %s: %w", addr, err)
	}

	s := &Server{
		opts:     opts,
		listener: ln,
	}
	s.httpSrv = &http.Server{
		Handler:           s.routes(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
	}

	go func() {
		if err := s.httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.logf("bridge server stopped: %v", err)
		}
	}()

	return s, nil
}

// Addr returns the bound listener address (useful in tests with :0).
func (s *Server) Addr() string {
	if s.listener == nil {
		return ""
	}
	return s.listener.Addr().String()
}

// Close shuts down the HTTP server gracefully.
func (s *Server) Close(ctx context.Context) error {
	if s.httpSrv == nil {
		return nil
	}
	return s.httpSrv.Shutdown(ctx)
}

func (s *Server) logf(format string, args ...any) {
	if s.opts.Logf != nil {
		s.opts.Logf(format, args...)
	}
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/bridge/health", s.withCORS(s.handleHealth))
	mux.HandleFunc("/v1/bridge/google-ai-credits", s.withCORS(s.handleGoogleAICredits))
	mux.HandleFunc("/v1/bridge/openai-grants", s.withCORS(s.handleOpenAIGrants))
	mux.HandleFunc("/v1/bridge/install/subtrack-bridge.user.js", s.handleInstallUserscript)
	return mux
}

func isAllowedOrigin(origin string) bool {
	o := strings.TrimSpace(origin)
	if o == "" {
		return true
	}
	if allowedWebOrigins[o] {
		return true
	}
	if strings.HasPrefix(o, "chrome-extension://") ||
		strings.HasPrefix(o, "moz-extension://") ||
		strings.HasPrefix(o, "safari-web-extension://") {
		return true
	}
	return false
}

func (s *Server) withCORS(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		origin := strings.TrimSpace(r.Header.Get("Origin"))
		if !isAllowedOrigin(origin) {
			http.Error(w, "origin not allowed", http.StatusForbidden)
			return
		}
		if origin != "" {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
		}
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-Subtrack-Token")
		w.Header().Set("Access-Control-Allow-Private-Network", "true")

		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if s.opts.Token != "" && r.URL.Path != "/v1/bridge/health" {
			got := strings.TrimSpace(r.Header.Get("X-Subtrack-Token"))
			if got != s.opts.Token {
				http.Error(w, "invalid bridge token", http.StatusUnauthorized)
				return
			}
		}
		next(w, r)
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"service": "ai-subtrack",
	})
}

func (s *Server) handleInstallUserscript(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Content-Disposition", `inline; filename="subtrack-bridge.user.js"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(embeddedUserscript)
}

func (s *Server) handleGoogleAICredits(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !strings.Contains(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		http.Error(w, "expected application/json", http.StatusUnsupportedMediaType)
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
	if err != nil {
		http.Error(w, "read error", http.StatusBadRequest)
		return
	}

	var req struct {
		Remaining   *float64 `json:"remaining"`
		TopUp       *float64 `json:"topup"`
		ResetAt     int64    `json:"reset_at"`
		RawEnvelope string   `json:"raw_envelope"`
		Source      string   `json:"source"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}

	var parsed FlowCreditsPayload
	switch {
	case strings.TrimSpace(req.RawEnvelope) != "":
		p, pErr := ParseFlowNzlxgEnvelope(req.RawEnvelope)
		if pErr != nil {
			http.Error(w, "failed to parse nzlxg envelope: "+pErr.Error(), http.StatusBadRequest)
			return
		}
		parsed = p
	case req.Remaining != nil:
		parsed.Remaining = *req.Remaining
		if req.TopUp != nil {
			parsed.TopUp = *req.TopUp
		}
		if req.ResetAt > 1_700_000_000 {
			parsed.ResetAt = time.Unix(req.ResetAt, 0).UTC()
		}
	default:
		http.Error(w, "expected remaining or raw_envelope", http.StatusBadRequest)
		return
	}

	if math.IsNaN(parsed.Remaining) || math.IsInf(parsed.Remaining, 0) || parsed.Remaining < 0 || parsed.Remaining > 10_000_000 {
		http.Error(w, "remaining out of bounds", http.StatusBadRequest)
		return
	}
	if parsed.TopUp < 0 || parsed.TopUp > 10_000_000 {
		http.Error(w, "topup out of bounds", http.StatusBadRequest)
		return
	}
	parsed.Source = strings.TrimSpace(req.Source)

	now := s.opts.Now().UTC()
	s.opts.Lock.Lock()
	cfg, cfgErr := config.Load(s.opts.ConfigPath)
	if cfgErr != nil {
		cfg = config.Default()
	}
	l, _, lErr := state.LoadOrInitLedger(s.opts.LedgerPath, cfg, now)
	if lErr != nil {
		s.opts.Lock.Unlock()
		http.Error(w, "load ledger failed", http.StatusInternalServerError)
		return
	}

	topup := parsed.TopUp
	if topup == 0 && req.TopUp == nil && l.GoogleAICredits.TopUpCredits > 0 && parsed.Remaining <= l.GoogleAICredits.MonthlyGrantCredits {
		topup = l.GoogleAICredits.TopUpCredits
	}
	if err := l.SetBalance("google_ai_credits", parsed.Remaining, topup, now); err != nil {
		s.opts.Lock.Unlock()
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if !parsed.ResetAt.IsZero() && parsed.ResetAt.After(now) {
		l.GoogleAICredits.LiveResetAt = parsed.ResetAt
		l.GoogleAICredits.CurrentCycleResetAt = parsed.ResetAt
		l.GoogleAICredits.CurrentCycleStart = parsed.ResetAt.AddDate(0, -1, 0)
	}
	snap, saveErr := state.SaveAll(s.opts.LedgerPath, s.opts.StatePath, l, now)
	s.opts.Lock.Unlock()
	if saveErr != nil {
		http.Error(w, "save state failed", http.StatusInternalServerError)
		return
	}

	s.logf("bridge synced google_ai_credits from %q: remaining=%d/%d (+%d top-up)",
		parsed.Source, snap.Pools.GoogleAICredits.Remaining, snap.Pools.GoogleAICredits.Total, snap.Pools.GoogleAICredits.TopUpCredits)

	if s.opts.OnUpdate != nil {
		s.opts.OnUpdate("google_ai_credits", snap)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"remaining": snap.Pools.GoogleAICredits.Remaining,
		"total":     snap.Pools.GoogleAICredits.Total,
		"topup":     snap.Pools.GoogleAICredits.TopUpCredits,
	})
}

func (s *Server) handleOpenAIGrants(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !strings.Contains(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		http.Error(w, "expected application/json", http.StatusUnsupportedMediaType)
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
	if err != nil {
		http.Error(w, "read error", http.StatusBadRequest)
		return
	}

	var req struct {
		Remaining *float64 `json:"remaining"`
		Prepaid   *float64 `json:"prepaid"`
		RawGrants string   `json:"raw_grants"`
		Source    string   `json:"source"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}

	now := s.opts.Now().UTC()
	var parsed OpenAIGrantsPayload
	switch {
	case strings.TrimSpace(req.RawGrants) != "":
		p, pErr := ParseOpenAICreditGrants([]byte(req.RawGrants), now)
		if pErr != nil {
			http.Error(w, "failed to parse openai credit_grants: "+pErr.Error(), http.StatusBadRequest)
			return
		}
		parsed = p
	case req.Remaining != nil:
		parsed.ExpiringRemaining = *req.Remaining
		if req.Prepaid != nil {
			parsed.PrepaidRemaining = *req.Prepaid
		}
	default:
		http.Error(w, "expected remaining or raw_grants", http.StatusBadRequest)
		return
	}

	if parsed.ExpiringRemaining < 0 || parsed.ExpiringRemaining > 100_000 || parsed.PrepaidRemaining < 0 || parsed.PrepaidRemaining > 100_000 {
		http.Error(w, "grant amount out of bounds", http.StatusBadRequest)
		return
	}

	s.opts.Lock.Lock()
	cfg, cfgErr := config.Load(s.opts.ConfigPath)
	if cfgErr != nil {
		cfg = config.Default()
	}
	l, _, lErr := state.LoadOrInitLedger(s.opts.LedgerPath, cfg, now)
	if lErr != nil {
		s.opts.Lock.Unlock()
		http.Error(w, "load ledger failed", http.StatusInternalServerError)
		return
	}
	if err := l.SetBalance("openai_api", parsed.ExpiringRemaining, parsed.PrepaidRemaining, now); err != nil {
		s.opts.Lock.Unlock()
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if parsed.ExpiringRemaining > 0 && !l.OpenAI.Claimed {
		_ = l.SetClaim("openai_api", true, now)
	}
	if !parsed.ResetAt.IsZero() && parsed.ResetAt.After(now) {
		l.OpenAI.LiveResetAt = parsed.ResetAt
		l.OpenAI.CurrentCycleResetAt = parsed.ResetAt
		l.OpenAI.CurrentCycleStart = parsed.ResetAt.AddDate(0, -1, 0)
	}
	snap, saveErr := state.SaveAll(s.opts.LedgerPath, s.opts.StatePath, l, now)
	s.opts.Lock.Unlock()
	if saveErr != nil {
		http.Error(w, "save state failed", http.StatusInternalServerError)
		return
	}

	s.logf("bridge synced openai_api grants from %q: remaining=$%.2f (+$%.2f prepaid)",
		strings.TrimSpace(req.Source), snap.Pools.OpenAIAPI.Remaining, snap.Pools.OpenAIAPI.PrepaidBalanceUSD)

	if s.opts.OnUpdate != nil {
		s.opts.OnUpdate("openai_api", snap)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"remaining": snap.Pools.OpenAIAPI.Remaining,
		"prepaid":   snap.Pools.OpenAIAPI.PrepaidBalanceUSD,
	})
}

// ParseFlowNzlxgEnvelope decodes Google Labs Flow's `batchexecute?rpcids=nzlxg` response
// (stripping the `)]}'` anti-XSSI guard and length-prefixed chunk lines) to extract
// the remaining AI Credits balance and optional reset timestamp.
func ParseFlowNzlxgEnvelope(raw string) (FlowCreditsPayload, error) {
	cleaned := strings.TrimSpace(raw)
	cleaned = strings.TrimPrefix(cleaned, ")]}'")
	cleaned = strings.TrimSpace(cleaned)

	// Scan every JSON line/chunk for a `["wrb.fr", "nzlxg", "<inner json>", ...]` frame.
	var innerStr string
	for _, line := range strings.Split(cleaned, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || t[0] != '[' {
			continue
		}
		var frames []any
		if err := json.Unmarshal([]byte(t), &frames); err != nil {
			continue
		}
		if found, ok := findWrbFrame(frames, "nzlxg"); ok {
			innerStr = found
			break
		}
	}
	if innerStr == "" {
		// Fallback: allow passing the decoded inner JSON array directly.
		if strings.HasPrefix(cleaned, "[") {
			innerStr = cleaned
		} else {
			return FlowCreditsPayload{}, fmt.Errorf("no nzlxg wrb.fr frame found")
		}
	}

	var arr []any
	if err := json.Unmarshal([]byte(innerStr), &arr); err != nil {
		return FlowCreditsPayload{}, fmt.Errorf("decode nzlxg inner payload: %w", err)
	}
	if len(arr) == 0 {
		return FlowCreditsPayload{}, fmt.Errorf("empty nzlxg payload array")
	}

	bal, ok := extractFirstNumber(arr[0])
	if !ok {
		return FlowCreditsPayload{}, fmt.Errorf("nzlxg payload[0] did not contain numeric balance")
	}

	out := FlowCreditsPayload{
		Remaining: math.Round(math.Max(0, bal)*100) / 100,
	}

	if len(arr) > 5 {
		if tot, ok := extractFirstNumber(arr[5]); ok && tot > 0 {
			out.MonthlyTotal = math.Round(tot*100) / 100
		}
	}

	// Look for a realistic future Unix epoch timestamp (e.g. arr[6] = [1798761600]).
	for i := 1; i < len(arr); i++ {
		if ts, ok := extractEpochTimestamp(arr[i]); ok {
			out.ResetAt = time.Unix(ts, 0).UTC()
			break
		}
	}

	return out, nil
}

func findWrbFrame(items []any, rpcID string) (string, bool) {
	if len(items) >= 3 {
		if kind, ok := items[0].(string); ok && kind == "wrb.fr" {
			if id, ok := items[1].(string); ok && id == rpcID {
				if payload, ok := items[2].(string); ok && strings.TrimSpace(payload) != "" {
					return payload, true
				}
			}
		}
	}
	for _, item := range items {
		if sub, ok := item.([]any); ok {
			if found, ok := findWrbFrame(sub, rpcID); ok {
				return found, true
			}
		}
	}
	return "", false
}

func extractFirstNumber(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		if !math.IsNaN(x) && !math.IsInf(x, 0) {
			return x, true
		}
	case []any:
		for _, elem := range x {
			if n, ok := extractFirstNumber(elem); ok {
				return n, true
			}
		}
	}
	return 0, false
}

func extractEpochTimestamp(v any) (int64, bool) {
	switch x := v.(type) {
	case float64:
		ts := int64(x)
		if ts > 1_700_000_000 && ts < 4_100_000_000 {
			return ts, true
		}
	case []any:
		for _, elem := range x {
			if ts, ok := extractEpochTimestamp(elem); ok {
				return ts, true
			}
		}
	}
	return 0, false
}

// ParseOpenAICreditGrants decodes OpenAI's `/v1/dashboard/billing/credit_grants` payload
// and splits active remaining grants into expiring monthly subscription credits (<= 45d window)
// vs longer-lived prepaid credits.
func ParseOpenAICreditGrants(raw []byte, now time.Time) (OpenAIGrantsPayload, error) {
	var payload struct {
		TotalAvailable *float64 `json:"total_available"`
		Grants         *struct {
			Data []struct {
				GrantAmount float64 `json:"grant_amount"`
				UsedAmount  float64 `json:"used_amount"`
				EffectiveAt float64 `json:"effective_at"`
				ExpiresAt   float64 `json:"expires_at"`
			} `json:"data"`
		} `json:"grants"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return OpenAIGrantsPayload{}, fmt.Errorf("decode credit_grants: %w", err)
	}

	nowUnix := now.UTC().Unix()
	var expiring, prepaid float64
	var soonestReset time.Time

	if payload.Grants != nil && len(payload.Grants.Data) > 0 {
		for _, g := range payload.Grants.Data {
			effUnix := int64(g.EffectiveAt)
			expUnix := int64(g.ExpiresAt)
			if expUnix > 0 && expUnix <= nowUnix {
				continue
			}
			rem := math.Max(0, g.GrantAmount-g.UsedAmount)
			if rem <= 0.0001 {
				continue
			}
			// Subscription monthly grants typically have ~14-35 day validity; prepaid top-ups expire in 12 months.
			lifespanDays := 365.0
			if effUnix > 0 && expUnix > effUnix {
				lifespanDays = float64(expUnix-effUnix) / 86400.0
			} else if expUnix > 0 {
				lifespanDays = float64(expUnix-nowUnix) / 86400.0
			}

			if lifespanDays <= 45 {
				expiring += rem
				if expUnix > 0 {
					t := time.Unix(expUnix, 0).UTC()
					if soonestReset.IsZero() || t.Before(soonestReset) {
						soonestReset = t
					}
				}
			} else {
				prepaid += rem
			}
		}
		return OpenAIGrantsPayload{
			ExpiringRemaining: math.Round(expiring*100) / 100,
			PrepaidRemaining:  math.Round(prepaid*100) / 100,
			ResetAt:           soonestReset,
		}, nil
	}

	if payload.TotalAvailable != nil {
		return OpenAIGrantsPayload{
			ExpiringRemaining: math.Round(math.Max(0, *payload.TotalAvailable)*100) / 100,
		}, nil
	}
	return OpenAIGrantsPayload{}, fmt.Errorf("credit_grants payload missing grants and total_available")
}

// CheckHealth returns true if a local SubTrack bridge server is reachable at addr.
func CheckHealth(ctx context.Context, addr string) bool {
	if !IsLoopbackAddr(addr) {
		return false
	}
	client := &http.Client{Timeout: 1200 * time.Millisecond}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/v1/bridge/health", nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// AppendSyncQuery adds `subtrack_sync=1` to a target URL cleanly.
func AppendSyncQuery(rawURL string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", err
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return "", fmt.Errorf("refusing non-http URL %q", rawURL)
	}
	q := u.Query()
	q.Set("subtrack_sync", "1")
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
