package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/local/ai-subtrack/pkgs/subtrack/internal/bridge"
	"github.com/local/ai-subtrack/pkgs/subtrack/internal/config"
	"github.com/local/ai-subtrack/pkgs/subtrack/internal/ledger"
	"github.com/local/ai-subtrack/pkgs/subtrack/internal/providers"
	"github.com/local/ai-subtrack/pkgs/subtrack/internal/state"
	"github.com/local/ai-subtrack/pkgs/subtrack/internal/tui"
)

const version = "1.2.0"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "subtrack: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("subtrack", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)

	var (
		configPath string
		stateDir   string
		watch      bool
		jsonOut    bool
		showVer    bool
	)

	fs.StringVar(&configPath, "config", "", "path to config.toml (default ~/.config/subtrack/config.toml)")
	fs.StringVar(&stateDir, "state-dir", "", "override state directory (default ~/.local/state/subtrack)")
	fs.BoolVar(&watch, "w", false, "launch live-refreshing watch TUI (1s tick)")
	fs.BoolVar(&watch, "watch", false, "launch live-refreshing watch TUI (1s tick)")
	fs.BoolVar(&jsonOut, "json", false, "print raw state.json to stdout")
	fs.BoolVar(&showVer, "version", false, "print version and exit")
	fs.Usage = printUsage

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}

	if showVer {
		fmt.Printf("subtrack %s\n", version)
		return nil
	}

	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}

	ledgerPath, statePath, err := resolveStatePaths(stateDir)
	if err != nil {
		return err
	}

	rest := fs.Args()

	if watch {
		if len(rest) > 0 {
			return fmt.Errorf("-w/--watch cannot be combined with subcommand %q", rest[0])
		}
		return runWatch(cfg, ledgerPath, statePath)
	}

	if len(rest) == 0 {
		snap, err := loadOrInitState(cfg, ledgerPath, statePath, time.Now())
		if err != nil {
			return err
		}
		if jsonOut {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(snap)
		}
		fmt.Print(tui.RenderTable(snap, time.Now(), -1, false))
		return nil
	}

	switch rest[0] {
	case "sync":
		return runSync(cfg, ledgerPath, statePath)
	case "sync-flow":
		return runSyncFlow(cfg, configPath, ledgerPath, statePath, rest[1:])
	case "claim":
		return runClaim(cfg, ledgerPath, statePath, rest[1:])
	case "log-colab":
		return runLogColab(cfg, ledgerPath, statePath, rest[1:])
	case "log-gcp":
		return runLogGCP(cfg, ledgerPath, statePath, rest[1:])
	case "log-openai":
		return runLogOpenAI(cfg, ledgerPath, statePath, rest[1:])
	case "log-ai-credits":
		return runLogAICredits(cfg, ledgerPath, statePath, rest[1:])
	case "set-balance":
		return runSetBalance(cfg, ledgerPath, statePath, rest[1:])
	case "add-bucket":
		return runAddBucket(cfg, ledgerPath, statePath, rest[1:])
	case "login":
		return runLogin(cfg, stateDir, ledgerPath, statePath, rest[1:])
	case "logout":
		return runLogout(stateDir, rest[1:])
	case "auth-status":
		return runAuthStatus(stateDir, jsonOut)
	case "discover-gcp":
		return runDiscoverGCP(rest[1:], jsonOut)
	case "setup-gcp-bq":
		return runSetupGCPBQ(cfg, rest[1:], jsonOut)
	case "init-config":
		return runInitConfig(configPath)
	case "help":
		printUsage()
		return nil
	default:
		return fmt.Errorf("unknown subcommand %q (run 'subtrack --help')", rest[0])
	}
}

func resolveStatePaths(stateDir string) (string, string, error) {
	if strings.TrimSpace(stateDir) != "" {
		return filepath.Join(stateDir, "ledger.json"), filepath.Join(stateDir, "state.json"), nil
	}
	lp, err := config.DefaultLedgerPath()
	if err != nil {
		return "", "", err
	}
	sp, err := config.DefaultStatePath()
	if err != nil {
		return "", "", err
	}
	return lp, sp, nil
}

func loadOrInitState(cfg config.Config, ledgerPath, statePath string, now time.Time) (ledger.StateSnapshot, error) {
	snap, err := state.LoadState(statePath)
	if err == nil && snap.Pools.GoogleAICredits.Total > 0 {
		return snap, nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return snap, err
	}
	l, _, err := state.LoadOrInitLedger(ledgerPath, cfg, now)
	if err != nil {
		return snap, err
	}
	return state.SaveAll(ledgerPath, statePath, l, now)
}

func runSync(cfg config.Config, ledgerPath, statePath string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	summary, err := providers.SyncOnce(ctx, cfg, ledgerPath, statePath, time.Now())
	if err != nil {
		return err
	}
	for _, w := range summary.Warnings {
		fmt.Fprintf(os.Stderr, "warning: %s\n", w)
	}
	if summary.GCP.Discovered && summary.GCP.Table != "" {
		fmt.Fprintf(os.Stderr, "auto-discovered GCP BigQuery export table: %s\n", summary.GCP.Table)
	}
	oai := summary.Snapshot.Pools.OpenAIAPI
	gcp := summary.Snapshot.Pools.GCPCredits
	colab := summary.Snapshot.Pools.ColabCCU
	ai := summary.Snapshot.Pools.GoogleAICredits
	extra := ""
	if cx := summary.Snapshot.UsageLimits.Codex; cx.Configured && len(cx.Windows) > 0 {
		w := cx.Windows[0]
		extra += fmt.Sprintf(" | Codex %s %.0f%% left", w.Label, w.RemainingPct)
	}
	if gp := summary.Snapshot.UsageLimits.GoogleAIPlan; gp.Configured && len(gp.Groups) > 0 {
		parts := make([]string, 0, len(gp.Groups))
		for _, g := range gp.Groups {
			if len(g.Windows) > 0 {
				parts = append(parts, fmt.Sprintf("%s %.0f%%", shortGroupName(g.Name), g.Windows[0].RemainingPct))
			}
		}
		if len(parts) > 0 {
			extra += " | Plan " + strings.Join(parts, "/")
		}
	}
	fmt.Printf("Synced %s · OAI $%.2f/$%.2f (%s) | GCP $%.2f/$%.2f | Colab %d/%d (+%d bank) | AI %d/%d (+%d top-up)%s\n",
		statePath,
		oai.Remaining, oai.Total, oai.Status,
		gcp.Remaining, gcp.Total,
		colab.Remaining, colab.Total, colab.BankedExtra,
		ai.Remaining, ai.Total, ai.TopUpCredits,
		extra,
	)
	return nil
}

func runSyncFlow(cfg config.Config, configPath, ledgerPath, statePath string, args []string) error {
	fs := flag.NewFlagSet("sync-flow", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var (
		timeoutSec int
		syncOpenAI bool
		noWait     bool
	)
	fs.IntVar(&timeoutSec, "timeout", 35, "seconds to wait for browser bridge response")
	fs.BoolVar(&syncOpenAI, "openai", false, "sync OpenAI billing credit grants instead of Google Flow")
	fs.BoolVar(&noWait, "no-wait", false, "open browser tab and exit immediately without waiting")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if timeoutSec < 5 {
		timeoutSec = 5
	}

	targetBase := cfg.FlowURL
	wantKind := "google_ai_credits"
	if syncOpenAI {
		targetBase = ledger.OpenAICreditGrantsURL
		wantKind = "openai_api"
	}
	targetURL, err := bridge.AppendSyncQuery(targetBase)
	if err != nil {
		return err
	}

	bridgeAddr := strings.TrimSpace(cfg.BridgeAddr)
	if bridgeAddr == "" {
		bridgeAddr = config.DefaultBridgeAddr
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutSec)*time.Second)
	defer cancel()

	var prevUpdated time.Time
	if cur, err := state.LoadState(statePath); err == nil {
		prevUpdated = cur.UpdatedAt
	}

	var tempSrv *bridge.Server
	updateCh := make(chan ledger.StateSnapshot, 1)
	if !bridge.CheckHealth(ctx, bridgeAddr) {
		srv, sErr := bridge.Start(bridge.Options{
			Addr:       bridgeAddr,
			Token:      cfg.BridgeToken,
			ConfigPath: configPath,
			LedgerPath: ledgerPath,
			StatePath:  statePath,
			OnUpdate: func(kind string, snap ledger.StateSnapshot) {
				if kind == wantKind {
					select {
					case updateCh <- snap:
					default:
					}
				}
			},
		})
		if sErr != nil {
			return fmt.Errorf("start temporary bridge on %s: %w", bridgeAddr, sErr)
		}
		tempSrv = srv
		defer func() {
			shutCtx, shutCancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = tempSrv.Close(shutCtx)
			shutCancel()
		}()
	}

	fmt.Printf("Opening %s in browser...\n", targetURL)
	if err := tui.OpenBrowserURL(cfg.BrowserCmd, targetURL); err != nil {
		return fmt.Errorf("launch browser: %w", err)
	}
	if noWait {
		return nil
	}

	if tempSrv != nil {
		select {
		case snap := <-updateCh:
			printBridgeSyncResult(wantKind, snap)
			return nil
		case <-ctx.Done():
			return fmt.Errorf("timed out waiting for browser bridge (install pkgs/subtrack-bridge/extension or http://%s/v1/bridge/install/subtrack-bridge.user.js)", bridgeAddr)
		}
	}

	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return fmt.Errorf("timed out waiting for browser bridge push (install pkgs/subtrack-bridge/extension or http://%s/v1/bridge/install/subtrack-bridge.user.js)", bridgeAddr)
		case <-ticker.C:
			snap, err := state.LoadState(statePath)
			if err == nil && snap.UpdatedAt.After(prevUpdated) {
				printBridgeSyncResult(wantKind, snap)
				return nil
			}
		}
	}
}

func printBridgeSyncResult(kind string, snap ledger.StateSnapshot) {
	if kind == "openai_api" {
		oai := snap.Pools.OpenAIAPI
		fmt.Printf("Synced OpenAI API credits via browser bridge: $%.2f / $%.2f (+$%.2f prepaid)\n",
			oai.Remaining, oai.Total, oai.PrepaidBalanceUSD)
		return
	}
	ai := snap.Pools.GoogleAICredits
	fmt.Printf("Synced Google AI Credits (Flow) via browser bridge: %d / %d (+%d top-up)\n",
		ai.Remaining, ai.Total, ai.TopUpCredits)
}

func runClaim(cfg config.Config, ledgerPath, statePath string, args []string) error {
	fs := flag.NewFlagSet("claim", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var unclaim bool
	fs.BoolVar(&unclaim, "unclaim", false, "mark pool as unclaimed")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: subtrack claim [--unclaim] <openai_api|gcp_credits>")
	}
	pool := fs.Arg(0)
	now := time.Now()

	l, _, err := state.LoadOrInitLedger(ledgerPath, cfg, now)
	if err != nil {
		return err
	}
	claimed := !unclaim
	if err := l.SetClaim(pool, claimed, now); err != nil {
		return err
	}
	if _, err := state.SaveAll(ledgerPath, statePath, l, now); err != nil {
		return err
	}
	verb := "claimed"
	if !claimed {
		verb = "unclaimed"
	}
	fmt.Printf("Marked %s as %s and updated %s\n", pool, verb, statePath)
	return nil
}

func runLogColab(cfg config.Config, ledgerPath, statePath string, args []string) error {
	if len(args) != 2 {
		return fmt.Errorf("usage: subtrack log-colab <gpu> <hours>  (e.g., subtrack log-colab a100 2.5)")
	}
	gpu := args[0]
	hours, err := strconv.ParseFloat(args[1], 64)
	if err != nil {
		return fmt.Errorf("invalid hours %q: %w", args[1], err)
	}
	now := time.Now()

	l, _, err := state.LoadOrInitLedger(ledgerPath, cfg, now)
	if err != nil {
		return err
	}
	deducted, rate, shortfall, err := l.LogColabUsage(gpu, hours, cfg.ColabGPURates, now)
	if err != nil {
		return err
	}
	snap, err := state.SaveAll(ledgerPath, statePath, l, now)
	if err != nil {
		return err
	}
	colab := snap.Pools.ColabCCU
	fmt.Printf("Logged %.2fh on %s (%.1f CCU/hr) -> deducted %.2f CCU FIFO (remaining: %d/%d + %d banked)\n",
		hours, strings.ToLower(gpu), rate, deducted, colab.Remaining, colab.Total, colab.BankedExtra)
	if shortfall > 0 {
		fmt.Fprintf(os.Stderr, "warning: usage exceeded active CCU balance by %.2f CCU\n", shortfall)
	}
	return nil
}

func runLogGCP(cfg config.Config, ledgerPath, statePath string, args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: subtrack log-gcp <usd>  (e.g., subtrack log-gcp 8.50)")
	}
	amount, err := strconv.ParseFloat(args[0], 64)
	if err != nil {
		return fmt.Errorf("invalid USD amount %q: %w", args[0], err)
	}
	now := time.Now()
	l, _, err := state.LoadOrInitLedger(ledgerPath, cfg, now)
	if err != nil {
		return err
	}
	deducted, shortfall, err := l.ApplyGCPSpend(amount, now)
	if err != nil {
		return err
	}
	snap, err := state.SaveAll(ledgerPath, statePath, l, now)
	if err != nil {
		return err
	}
	gcp := snap.Pools.GCPCredits
	fmt.Printf("Logged $%.2f GCP spend FIFO -> remaining $%.2f / $%.2f\n", deducted, gcp.Remaining, gcp.Total)
	if shortfall > 0 {
		fmt.Fprintf(os.Stderr, "warning: spend exceeded active GCP credits by $%.2f\n", shortfall)
	}
	return nil
}

func runLogOpenAI(cfg config.Config, ledgerPath, statePath string, args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: subtrack log-openai <usd>  (e.g., subtrack log-openai 12.40)")
	}
	amount, err := strconv.ParseFloat(args[0], 64)
	if err != nil {
		return fmt.Errorf("invalid USD amount %q: %w", args[0], err)
	}
	now := time.Now()
	l, _, err := state.LoadOrInitLedger(ledgerPath, cfg, now)
	if err != nil {
		return err
	}
	if err := l.AddOpenAISpend(amount, now); err != nil {
		return err
	}
	snap, err := state.SaveAll(ledgerPath, statePath, l, now)
	if err != nil {
		return err
	}
	oai := snap.Pools.OpenAIAPI
	fmt.Printf("Logged $%.2f OpenAI API spend -> remaining $%.2f / $%.2f (%s)\n",
		amount, oai.Remaining, oai.Total, oai.Status)
	return nil
}

func runLogAICredits(cfg config.Config, ledgerPath, statePath string, args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: subtrack log-ai-credits <credits>  (e.g., subtrack log-ai-credits 1500)")
	}
	amount, err := strconv.ParseFloat(args[0], 64)
	if err != nil {
		return fmt.Errorf("invalid credits amount %q: %w", args[0], err)
	}
	now := time.Now()
	l, _, err := state.LoadOrInitLedger(ledgerPath, cfg, now)
	if err != nil {
		return err
	}
	fromMonthly, fromTopUp, shortfall, err := l.LogGoogleAICredits(amount, now)
	if err != nil {
		return err
	}
	snap, err := state.SaveAll(ledgerPath, statePath, l, now)
	if err != nil {
		return err
	}
	ai := snap.Pools.GoogleAICredits
	fmt.Printf("Logged %.0f Google AI Credits (%.0f monthly, %.0f top-up) -> remaining %d/%d (+%d top-up)\n",
		fromMonthly+fromTopUp, fromMonthly, fromTopUp, ai.Remaining, ai.Total, ai.TopUpCredits)
	if shortfall > 0 {
		fmt.Fprintf(os.Stderr, "warning: usage exceeded active Google AI Credits by %.0f\n", shortfall)
	}
	return nil
}

func runSetBalance(cfg config.Config, ledgerPath, statePath string, args []string) error {
	fs := flag.NewFlagSet("set-balance", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var extra float64
	fs.Float64Var(&extra, "extra", 0, "optional extra balance (AI Credits top-up, OpenAI prepaid USD, or Colab banked CCUs)")
	fs.Float64Var(&extra, "topup", 0, "alias for --extra")
	fs.Float64Var(&extra, "prepaid", 0, "alias for --extra")
	fs.Float64Var(&extra, "banked", 0, "alias for --extra")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return fmt.Errorf("usage: subtrack set-balance [--extra <n>] <openai_api|gcp_credits|colab_ccu|google_ai_credits> <amount>")
	}
	pool := fs.Arg(0)
	amount, err := strconv.ParseFloat(fs.Arg(1), 64)
	if err != nil {
		return fmt.Errorf("invalid amount %q: %w", fs.Arg(1), err)
	}
	now := time.Now()
	l, _, err := state.LoadOrInitLedger(ledgerPath, cfg, now)
	if err != nil {
		return err
	}
	if err := l.SetBalance(pool, amount, extra, now); err != nil {
		return err
	}
	snap, err := state.SaveAll(ledgerPath, statePath, l, now)
	if err != nil {
		return err
	}
	fmt.Printf("Updated %s balance (amount=%.2f, extra=%.2f) -> saved %s\n", pool, amount, extra, statePath)
	_ = snap
	return nil
}

func runAddBucket(cfg config.Config, ledgerPath, statePath string, args []string) error {
	if len(args) != 3 {
		return fmt.Errorf("usage: subtrack add-bucket <gcp_credits|colab_ccu> <amount> <expires_YYYY-MM-DD>")
	}
	pool := args[0]
	amount, err := strconv.ParseFloat(args[1], 64)
	if err != nil {
		return fmt.Errorf("invalid amount %q: %w", args[1], err)
	}
	exp, err := time.Parse("2006-01-02", strings.TrimSpace(args[2]))
	if err != nil {
		return fmt.Errorf("invalid expiry date %q (expected YYYY-MM-DD): %w", args[2], err)
	}
	now := time.Now()
	l, _, err := state.LoadOrInitLedger(ledgerPath, cfg, now)
	if err != nil {
		return err
	}
	if err := l.AddBucket(pool, amount, exp.UTC(), now); err != nil {
		return err
	}
	if _, err := state.SaveAll(ledgerPath, statePath, l, now); err != nil {
		return err
	}
	fmt.Printf("Added %.2f FIFO bucket to %s (expires %s) -> updated %s\n", amount, pool, exp.Format("2006-01-02"), statePath)
	return nil
}

func shortGroupName(name string) string {
	lower := strings.ToLower(name)
	switch {
	case strings.Contains(lower, "gemini"):
		return "Gemini"
	case strings.Contains(lower, "claude"):
		return "3P"
	default:
		return name
	}
}

func runLogin(cfg config.Config, stateDir, ledgerPath, statePath string, args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: subtrack login <colab|gcp|codex|google-ai>")
	}
	provider := strings.ToLower(strings.TrimSpace(args[0]))
	if provider == "google_ai" {
		provider = "google-ai"
	}
	switch provider {
	case "colab", "gcp", "codex", "google-ai":
	default:
		return fmt.Errorf("unknown login provider %q (expected colab, gcp, codex, or google-ai)", args[0])
	}

	statusPath, err := providers.AuthStatusPath(stateDir)
	if err != nil {
		return err
	}

	setProviderState := func(st *providers.AuthStatusFile, pState providers.ProviderAuthState) {
		switch provider {
		case "colab":
			st.Colab = pState
		case "gcp":
			st.GCP = pState
		case "codex":
			st.Codex = pState
		case "google-ai":
			st.GoogleAI = pState
		}
	}

	writeStatus := func(mutate func(*providers.AuthStatusFile)) {
		st := providers.InspectAuthStatus(stateDir)
		mutate(&st)
		st.UpdatedAt = time.Now().UTC()
		_ = state.WriteAtomic(statusPath, st)
	}

	// Mark pending immediately so Noctalia Settings shows "Waiting for browser sign-in…".
	writeStatus(func(st *providers.AuthStatusFile) {
		setProviderState(st, providers.ProviderAuthState{
			State:     "pending",
			Detail:    "Waiting for browser sign-in…",
			UpdatedAt: time.Now().UTC(),
		})
	})

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	var (
		credsPath string
		email     string
		loginErr  error
		managed   bool
	)

	switch provider {
	case "colab", "gcp":
		fmt.Printf("Opening browser for Google %s OAuth sign-in...\n", strings.ToUpper(provider))
		credsPath, email, loginErr = providers.RunGoogleOAuthLogin(ctx, provider, os.Stdout, os.Stderr)
		managed = true
	case "codex":
		fmt.Println("Opening browser for OpenAI Codex OAuth sign-in...")
		credsPath, email, loginErr = providers.RunCodexOAuthLogin(ctx, os.Stdout)
		managed = true
	case "google-ai":
		fmt.Println("Launching Antigravity (agy) login for Google AI plan limits...")
		loginErr = providers.RunGoogleAIPlanLogin(ctx, cfg.AgyBin, os.Stdout, os.Stderr)
		credsPath = providers.FindAgyBinary(cfg.AgyBin)
	}

	if loginErr != nil {
		writeStatus(func(st *providers.AuthStatusFile) {
			setProviderState(st, providers.ProviderAuthState{
				State:     "error",
				Error:     loginErr.Error(),
				UpdatedAt: time.Now().UTC(),
			})
		})
		return loginErr
	}

	discoveredTable := ""
	detail := "Connected"
	if provider == "gcp" {
		if tok, _, tErr := providers.ResolveGoogleAccessToken(ctx, nil, "", "gcp"); tErr == nil && tok != "" {
			discCtx, discCancel := context.WithTimeout(ctx, 12*time.Second)
			discoveredTable = providers.DiscoverGCPBillingTable(discCtx, nil, tok)
			discCancel()
			if discoveredTable != "" {
				detail = "Found BigQuery export: " + discoveredTable
			}
		}
	}

	// Immediately run a sync cycle so live balances & usage limits appear right away.
	syncCtx, syncCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer syncCancel()
	if summary, sErr := providers.SyncOnce(syncCtx, cfg, ledgerPath, statePath, time.Now()); sErr == nil {
		switch provider {
		case "colab":
			if summary.Colab.Configured {
				detail = fmt.Sprintf("%.0f CCU (%.1f/hr, %d VMs)",
					summary.Colab.CurrentBalance, summary.Colab.ConsumptionRateHourly, summary.Colab.AssignmentsCount)
			}
		case "codex":
			if summary.Codex.Configured && len(summary.Codex.Windows) > 0 {
				w := summary.Codex.Windows[0]
				detail = fmt.Sprintf("%s · %s %.0f%% left", summary.Codex.PlanType, w.Label, w.RemainingPct)
			} else {
				detail = "SubTrack OAuth"
			}
		case "google-ai":
			if summary.GoogleAIPlan.Configured && len(summary.GoogleAIPlan.Groups) > 0 {
				detail = fmt.Sprintf("agy CLI · %d model groups", len(summary.GoogleAIPlan.Groups))
			} else {
				detail = "agy CLI"
			}
		}
	}

	writeStatus(func(st *providers.AuthStatusFile) {
		setProviderState(st, providers.ProviderAuthState{
			State:      "connected",
			Email:      email,
			Detail:     detail,
			CredsPath:  credsPath,
			Discovered: discoveredTable,
			Managed:    managed,
			UpdatedAt:  time.Now().UTC(),
		})
	})

	if email != "" {
		fmt.Printf("Signed in to %s as %s (%s)\n", strings.ToUpper(provider), email, detail)
	} else {
		fmt.Printf("Signed in to %s (%s)\n", strings.ToUpper(provider), detail)
	}
	return nil
}

func runLogout(stateDir string, args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: subtrack logout <colab|gcp|codex>")
	}
	provider := strings.ToLower(strings.TrimSpace(args[0]))
	switch provider {
	case "colab", "gcp":
		if err := providers.LogoutGoogleProvider(provider); err != nil {
			return err
		}
	case "codex":
		if err := providers.LogoutCodex(); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unknown logout provider %q (expected colab, gcp, or codex)", args[0])
	}
	if statusPath, err := providers.AuthStatusPath(stateDir); err == nil {
		st := providers.InspectAuthStatus(stateDir)
		disconnected := providers.ProviderAuthState{State: "disconnected", UpdatedAt: time.Now().UTC()}
		switch provider {
		case "colab":
			st.Colab = disconnected
		case "gcp":
			st.GCP = disconnected
		case "codex":
			// Re-inspect because external ~/.codex or ~/.pi credentials may still exist read-only.
			st.Codex = providers.InspectAuthStatus(stateDir).Codex
		}
		st.UpdatedAt = time.Now().UTC()
		_ = state.WriteAtomic(statusPath, st)
	}
	fmt.Printf("Signed out of %s\n", strings.ToUpper(provider))
	return nil
}

func runAuthStatus(stateDir string, jsonOut bool) error {
	st := providers.InspectAuthStatus(stateDir)
	if statusPath, err := providers.AuthStatusPath(stateDir); err == nil {
		_ = state.WriteAtomic(statusPath, st)
	}
	if jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(st)
	}
	printRow := func(label string, p providers.ProviderAuthState) {
		fmt.Printf("%-14s: %s", label, p.State)
		if p.Email != "" {
			fmt.Printf(" (%s)", p.Email)
		}
		if p.Detail != "" {
			fmt.Printf(" · %s", p.Detail)
		}
		if p.Discovered != "" {
			fmt.Printf(" · BQ table: %s", p.Discovered)
		}
		fmt.Println()
	}
	printRow("OpenAI Codex", st.Codex)
	printRow("Google AI Plan", st.GoogleAI)
	printRow("Colab OAuth", st.Colab)
	printRow("GCP OAuth", st.GCP)
	return nil
}

func runDiscoverGCP(args []string, globalJSON bool) error {
	fs := flag.NewFlagSet("discover-gcp", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var asJSON bool
	fs.BoolVar(&asJSON, "json", globalJSON, "print JSON output")
	if err := fs.Parse(args); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	emitJSON := func(ok bool, table string, tables []string, scanned int, errMsg string) error {
		payload := map[string]any{
			"ok":               ok,
			"table":            table,
			"tables":           tables,
			"projects_scanned": scanned,
		}
		if errMsg != "" {
			payload["error"] = errMsg
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(payload)
		if !ok {
			os.Exit(1)
		}
		return nil
	}

	token, _, tokErr := providers.ResolveGoogleAccessToken(ctx, nil, "", "gcp", "GCP_ACCESS_TOKEN")
	if tokErr != nil {
		if asJSON {
			return emitJSON(false, "", nil, 0, tokErr.Error())
		}
		return tokErr
	}
	if token == "" {
		msg := "not signed in to GCP — run 'subtrack login gcp' (or click GCP Sign In in Settings)"
		if asJSON {
			return emitJSON(false, "", nil, 0, msg)
		}
		return errors.New(msg)
	}

	client := providers.NewGCPClient("bigquery", "")
	disc, err := client.DiscoverBillingTable(ctx, token)
	if err != nil {
		if asJSON {
			return emitJSON(false, "", nil, 0, err.Error())
		}
		return err
	}
	if disc.Table == "" {
		msg := fmt.Sprintf("no gcp_billing_export_v1_* table found across %d GCP project(s) — enable Billing Export -> BigQuery in GCP Console", disc.ProjectsScanned)
		if asJSON {
			return emitJSON(false, "", nil, disc.ProjectsScanned, msg)
		}
		return errors.New(msg)
	}

	if asJSON {
		return emitJSON(true, disc.Table, disc.Tables, disc.ProjectsScanned, "")
	}
	fmt.Printf("Discovered BigQuery billing export table: %s (scanned %d project(s))\n", disc.Table, disc.ProjectsScanned)
	for _, t := range disc.Tables {
		if t != disc.Table {
			fmt.Printf("  additional table: %s\n", t)
		}
	}
	return nil
}

func runSetupGCPBQ(cfg config.Config, args []string, globalJSON bool) error {
	fs := flag.NewFlagSet("setup-gcp-bq", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var (
		projectID string
		datasetID string
		openPage  bool
		asJSON    bool
	)
	fs.StringVar(&projectID, "project", "", "GCP project ID (default: auto-detect active billing-linked project)")
	fs.StringVar(&datasetID, "dataset", "billing_export", "BigQuery dataset ID to create/use")
	fs.BoolVar(&openPage, "open", false, "open the exact GCP Billing Export page in $BROWSER")
	fs.BoolVar(&asJSON, "json", globalJSON, "print JSON output")
	if err := fs.Parse(args); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	emitErr := func(errMsg string) error {
		if asJSON {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			_ = enc.Encode(map[string]any{
				"ok":    false,
				"error": errMsg,
			})
			os.Exit(1)
		}
		return errors.New(errMsg)
	}

	token, _, tokErr := providers.ResolveGoogleAccessToken(ctx, nil, "", "gcp", "GCP_ACCESS_TOKEN")
	if tokErr != nil {
		return emitErr(tokErr.Error())
	}
	if token == "" {
		return emitErr("not signed in to GCP — click Sign in next to Google Cloud (GCP) above first")
	}

	client := providers.NewGCPClient("bigquery", "")
	res, err := client.SetupBigQueryExport(ctx, token, projectID, datasetID)
	if err != nil {
		return emitErr(err.Error())
	}

	opened := false
	if openPage && !res.AlreadyConfigured && res.ConsoleURL != "" {
		if oErr := tui.OpenBrowserURL(cfg.BrowserCmd, res.ConsoleURL); oErr == nil {
			opened = true
		}
	}

	if asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"ok":                 true,
			"project_id":         res.ProjectID,
			"billing_account_id": res.BillingAccountID,
			"dataset_id":         res.DatasetID,
			"expected_table":     res.ExpectedTable,
			"console_url":        res.ConsoleURL,
			"already_configured": res.AlreadyConfigured,
			"enabled_api":        res.EnabledAPI,
			"created_dataset":    res.CreatedDataset,
			"linked_billing":     res.LinkedBilling,
			"opened_browser":     opened,
		})
		return nil
	}

	if res.AlreadyConfigured {
		fmt.Printf("Already configured! Found export table: %s\n", res.ExpectedTable)
		return nil
	}
	fmt.Printf("GCP BigQuery Export provisioned on project %s (dataset: %s):\n", res.ProjectID, res.DatasetID)
	if res.EnabledAPI {
		fmt.Println("  [x] Enabled bigquery.googleapis.com")
	} else {
		fmt.Println("  [x] bigquery.googleapis.com already enabled")
	}
	if res.CreatedDataset {
		fmt.Printf("  [x] Created BigQuery dataset %s.%s\n", res.ProjectID, res.DatasetID)
	} else {
		fmt.Printf("  [x] Reused existing BigQuery dataset %s.%s\n", res.ProjectID, res.DatasetID)
	}
	if res.ExpectedTable != "" {
		fmt.Printf("  [i] Expected export table: %s\n", res.ExpectedTable)
	}
	fmt.Printf("  [!] Final step (1 toggle in Google Cloud Console): %s\n", res.ConsoleURL)
	fmt.Printf("      Click 'Enable standard export' under Standard usage cost -> select '%s' -> Save.\n", res.DatasetID)
	return nil
}

func runInitConfig(configPath string) error {
	path := configPath
	if path == "" {
		var err error
		path, err = config.DefaultConfigPath()
		if err != nil {
			return err
		}
	}
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("config already exists at %s", path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(config.DefaultTOML()), 0o600); err != nil {
		return err
	}
	fmt.Printf("Wrote default configuration to %s\n", path)
	return nil
}

func runWatch(cfg config.Config, ledgerPath, statePath string) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	return tui.RunWatch(ctx, tui.WatchOptions{
		In:           os.Stdin,
		Out:          os.Stdout,
		TickInterval: time.Second,
		GPURates:     cfg.ColabGPURates,
		OnOpenURL: func(u string) error {
			return tui.OpenBrowserURL(cfg.BrowserCmd, u)
		},
		LoadSnapshot: func() (ledger.StateSnapshot, error) {
			return loadOrInitState(cfg, ledgerPath, statePath, time.Now())
		},
		OnToggleClaim: func(poolKey string) (string, ledger.StateSnapshot, error) {
			now := time.Now()
			l, _, err := state.LoadOrInitLedger(ledgerPath, cfg, now)
			if err != nil {
				return "", ledger.StateSnapshot{}, err
			}
			next, err := l.ToggleClaim(poolKey, now)
			if err != nil {
				return "", ledger.StateSnapshot{}, err
			}
			snap, err := state.SaveAll(ledgerPath, statePath, l, now)
			if err != nil {
				return "", snap, err
			}
			return fmt.Sprintf("Set %s claimed=%t", poolKey, next), snap, nil
		},
		OnLogColab: func(gpu string, hours float64) (string, ledger.StateSnapshot, error) {
			now := time.Now()
			l, _, err := state.LoadOrInitLedger(ledgerPath, cfg, now)
			if err != nil {
				return "", ledger.StateSnapshot{}, err
			}
			deducted, rate, _, err := l.LogColabUsage(gpu, hours, cfg.ColabGPURates, now)
			if err != nil {
				return "", ledger.StateSnapshot{}, err
			}
			snap, err := state.SaveAll(ledgerPath, statePath, l, now)
			if err != nil {
				return "", snap, err
			}
			return fmt.Sprintf("Deducted %.2f CCU (%s %.2fh @ %.1f/hr)", deducted, gpu, hours, rate), snap, nil
		},
		OnLogAICredits: func(credits float64) (string, ledger.StateSnapshot, error) {
			now := time.Now()
			l, _, err := state.LoadOrInitLedger(ledgerPath, cfg, now)
			if err != nil {
				return "", ledger.StateSnapshot{}, err
			}
			m, tu, _, err := l.LogGoogleAICredits(credits, now)
			if err != nil {
				return "", ledger.StateSnapshot{}, err
			}
			snap, err := state.SaveAll(ledgerPath, statePath, l, now)
			if err != nil {
				return "", snap, err
			}
			return fmt.Sprintf("Logged %.0f AI Credits (%.0f monthly, %.0f top-up)", m+tu, m, tu), snap, nil
		},
		OnSetBalance: func(poolKey string, amount float64) (string, ledger.StateSnapshot, error) {
			now := time.Now()
			l, _, err := state.LoadOrInitLedger(ledgerPath, cfg, now)
			if err != nil {
				return "", ledger.StateSnapshot{}, err
			}
			if err := l.SetBalance(poolKey, amount, 0, now); err != nil {
				return "", ledger.StateSnapshot{}, err
			}
			snap, err := state.SaveAll(ledgerPath, statePath, l, now)
			if err != nil {
				return "", snap, err
			}
			return fmt.Sprintf("Set %s balance to %.2f", poolKey, amount), snap, nil
		},
		OnSync: func(syncCtx context.Context) (string, ledger.StateSnapshot, error) {
			tCtx, tCancel := context.WithTimeout(syncCtx, 25*time.Second)
			defer tCancel()
			summary, err := providers.SyncOnce(tCtx, cfg, ledgerPath, statePath, time.Now())
			if err != nil {
				return "", ledger.StateSnapshot{}, err
			}
			if len(summary.Warnings) > 0 {
				return "Synced with warnings: " + strings.Join(summary.Warnings, "; "), summary.Snapshot, nil
			}
			return "Synced at " + time.Now().Format("15:04:05"), summary.Snapshot, nil
		},
	})
}

func printUsage() {
	fmt.Fprintf(os.Stderr, `ai-subtrack (%s) — Track ChatGPT Pro and Google AI Ultra credits

Usage:
  subtrack [flags]                                     Print plain Markdown/ASCII status table and exit
  subtrack -w                                          Launch live-refreshing watch TUI (1s tick)
  subtrack sync                                        Run one immediate poll cycle and update state.json
  subtrack sync-flow [--openai]                        Open Flow/OpenAI in $BROWSER and capture live balance via bridge
  subtrack claim <openai_api|gcp_credits>              Mark a subscription credit grant as claimed
  subtrack log-colab <gpu> <hours>                     Deduct Colab CCUs FIFO (t4, l4, g4, a100)
  subtrack log-gcp <usd>                               Deduct GCP Ultra credits FIFO (manual billing mode)
  subtrack log-openai <usd>                            Record manual OpenAI API spend for current cycle
  subtrack log-ai-credits <credits>                    Deduct Google AI Credits (Flow/Veo; monthly then top-up)
  subtrack set-balance [--extra <n>] <pool> <amount>   Seed real/accumulated balance for any pool
  subtrack add-bucket <gcp_credits|colab_ccu> <amt> <YYYY-MM-DD>  Add an existing FIFO batch with expiry
  subtrack login <colab|gcp|codex|google-ai>           Sign in via OAuth / CLI browser flow
  subtrack logout <colab|gcp|codex>                    Remove saved SubTrack OAuth credentials
  subtrack auth-status                                 Show Codex, Google AI, Colab & GCP auth status
  subtrack discover-gcp [--json]                       Auto-discover GCP BigQuery billing export table via OAuth
  subtrack setup-gcp-bq [--open]                       1-click enable BigQuery API + create billing_export dataset
  subtrack init-config                                 Write starter ~/.config/subtrack/config.toml

Flags:
  -w, --watch             Interactive watch mode ([c],[g],[a],[b],[r],[o],[q])
  --json                  Print raw state.json snapshot to stdout
  --config <path>         Path to config.toml (default ~/.config/subtrack/config.toml)
  --state-dir <dir>       Override state directory (default ~/.local/state/subtrack)
  --version               Print version and exit
`, version)
}
