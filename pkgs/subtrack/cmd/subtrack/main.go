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

	"github.com/local/ai-subtrack/pkgs/subtrack/internal/config"
	"github.com/local/ai-subtrack/pkgs/subtrack/internal/ledger"
	"github.com/local/ai-subtrack/pkgs/subtrack/internal/providers"
	"github.com/local/ai-subtrack/pkgs/subtrack/internal/state"
	"github.com/local/ai-subtrack/pkgs/subtrack/internal/tui"
)

const version = "1.0.0"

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
	case "claim":
		return runClaim(cfg, ledgerPath, statePath, rest[1:])
	case "log-colab":
		return runLogColab(cfg, ledgerPath, statePath, rest[1:])
	case "log-gcp":
		return runLogGCP(cfg, ledgerPath, statePath, rest[1:])
	case "log-openai":
		return runLogOpenAI(cfg, ledgerPath, statePath, rest[1:])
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
	if err == nil {
		return snap, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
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
	oai := summary.Snapshot.Pools.OpenAIAPI
	gcp := summary.Snapshot.Pools.GCPCredits
	colab := summary.Snapshot.Pools.ColabCCU
	fmt.Printf("Synced %s · OAI $%.2f/$%.2f (%s) | GCP $%.2f/$%.2f | Colab %d/%d CCU (+%d bank)\n",
		statePath,
		oai.Remaining, oai.Total, oai.Status,
		gcp.Remaining, gcp.Total,
		colab.Remaining, colab.Total, colab.BankedExtra,
	)
	return nil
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
	fmt.Fprintf(os.Stderr, `ai-subtrack (%s) — Track ChatGPT Pro ($100/mo) and Google AI Ultra ($99.99/mo) credits

Usage:
  subtrack [flags]                           Print plain Markdown/ASCII status table and exit
  subtrack -w                                Launch live-refreshing watch TUI (1s tick)
  subtrack sync                              Run one immediate poll cycle and update state.json
  subtrack claim <openai_api|gcp_credits>    Mark a subscription credit grant as claimed
  subtrack log-colab <gpu> <hours>           Deduct Colab CCUs FIFO (t4, l4, g4, a100)
  subtrack log-gcp <usd>                     Deduct GCP Ultra credits FIFO (manual billing mode)
  subtrack log-openai <usd>                  Record manual OpenAI API spend for current cycle
  subtrack init-config                       Write starter ~/.config/subtrack/config.toml

Flags:
  -w, --watch             Interactive watch mode with single-key actions ([c],[g],[r],[o],[q])
  --json                  Print raw state.json snapshot to stdout
  --config <path>         Path to config.toml (default ~/.config/subtrack/config.toml)
  --state-dir <dir>       Override state directory (default ~/.local/state/subtrack)
  --version               Print version and exit
`, version)
}
