package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/local/ai-subtrack/pkgs/subtrack/internal/config"
	"github.com/local/ai-subtrack/pkgs/subtrack/internal/providers"
)

const version = "1.0.0"

func main() {
	var (
		interval   time.Duration
		configPath string
		stateDir   string
		once       bool
		showVer    bool
	)

	defaultInterval := 15 * time.Minute
	if envInt := strings.TrimSpace(os.Getenv("SUBTRACK_INTERVAL")); envInt != "" {
		if parsed, err := time.ParseDuration(envInt); err == nil && parsed > 0 {
			defaultInterval = parsed
		}
	}

	flag.DurationVar(&interval, "interval", defaultInterval, "poll interval (default 15m)")
	flag.StringVar(&configPath, "config", "", "path to config.toml (default ~/.config/subtrack/config.toml)")
	flag.StringVar(&stateDir, "state-dir", "", "override state directory (default ~/.local/state/subtrack)")
	flag.BoolVar(&once, "once", false, "run a single sync cycle and exit")
	flag.BoolVar(&showVer, "version", false, "print version and exit")
	flag.Parse()

	if showVer {
		fmt.Printf("subtrackd %s\n", version)
		return
	}
	if interval <= 0 {
		log.Fatalf("subtrackd: --interval must be positive (got %v)", interval)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	logger := log.New(os.Stdout, "subtrackd: ", log.LstdFlags)

	runCycle := func() error {
		cfg, err := config.Load(configPath)
		if err != nil {
			return fmt.Errorf("load config: %w", err)
		}

		ledgerPath, statePath, err := resolvePaths(stateDir)
		if err != nil {
			return err
		}

		cycleCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()

		summary, err := providers.SyncOnce(cycleCtx, cfg, ledgerPath, statePath, time.Now())
		if err != nil {
			return err
		}
		for _, w := range summary.Warnings {
			logger.Printf("warning: %s", w)
		}
		oai := summary.Snapshot.Pools.OpenAIAPI
		gcp := summary.Snapshot.Pools.GCPCredits
		colab := summary.Snapshot.Pools.ColabCCU
		codexStatus := summary.Snapshot.UsageLimits.Codex.Status
		planStatus := summary.Snapshot.UsageLimits.GoogleAIPlan.Status
		logger.Printf("synced %s (OAI=$%.2f [%s], GCP=$%.2f, Colab=%d+%d CCU, Codex=%s, GoogleAI=%s, alerts=%d)",
			statePath, oai.Remaining, oai.Status, gcp.Remaining, colab.Remaining, colab.BankedExtra, codexStatus, planStatus, len(summary.Snapshot.Alerts))
		return nil
	}

	if err := runCycle(); err != nil {
		logger.Printf("initial sync failed: %v", err)
		if once {
			os.Exit(1)
		}
	}
	if once {
		return
	}

	logger.Printf("daemon started (interval=%s)", interval)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			logger.Printf("received signal, shutting down cleanly")
			return
		case <-ticker.C:
			if err := runCycle(); err != nil {
				logger.Printf("sync cycle failed: %v", err)
			}
		}
	}
}

func resolvePaths(stateDir string) (string, string, error) {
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
