package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"time"

	"github.com/local/ai-subtrack/pkgs/subtrack/internal/config"
	"github.com/local/ai-subtrack/pkgs/subtrack/internal/ledger"
)

// WriteAtomic marshals v as indented JSON and atomically replaces path via
// temp-file write + fsync + os.Rename in the destination directory.
func WriteAtomic(path string, v any) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create state directory %s: %w", dir, err)
	}

	payload, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal json for %s: %w", path, err)
	}
	payload = append(payload, '\n')

	tmpFile, err := os.CreateTemp(dir, ".subtrack-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file in %s: %w", dir, err)
	}
	tmpPath := tmpFile.Name()

	cleanup := func() {
		_ = os.Remove(tmpPath)
	}

	if _, err := tmpFile.Write(payload); err != nil {
		_ = tmpFile.Close()
		cleanup()
		return fmt.Errorf("write temp file %s: %w", tmpPath, err)
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		cleanup()
		return fmt.Errorf("sync temp file %s: %w", tmpPath, err)
	}
	if err := tmpFile.Close(); err != nil {
		cleanup()
		return fmt.Errorf("close temp file %s: %w", tmpPath, err)
	}
	if err := os.Chmod(tmpPath, 0o644); err != nil {
		cleanup()
		return fmt.Errorf("chmod temp file %s: %w", tmpPath, err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		cleanup()
		return fmt.Errorf("atomic rename %s -> %s: %w", tmpPath, path, err)
	}
	return nil
}

// WriteState atomically persists the shared Noctalia/CLI state.json snapshot.
func WriteState(path string, snap ledger.StateSnapshot) error {
	if snap.Alerts == nil {
		snap.Alerts = []ledger.Alert{}
	}
	return WriteAtomic(path, snap)
}

// LoadState reads and parses state.json.
func LoadState(path string) (ledger.StateSnapshot, error) {
	var snap ledger.StateSnapshot
	data, err := os.ReadFile(path)
	if err != nil {
		return snap, err
	}
	if err := json.Unmarshal(data, &snap); err != nil {
		return snap, fmt.Errorf("decode state %s: %w", path, err)
	}
	if snap.Alerts == nil {
		snap.Alerts = []ledger.Alert{}
	}
	return snap, nil
}

// WriteLedger atomically persists the internal ledger.json file.
func WriteLedger(path string, l *ledger.Ledger) error {
	return WriteAtomic(path, l)
}

// LoadLedger reads ledger.json from disk.
func LoadLedger(path string) (*ledger.Ledger, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var l ledger.Ledger
	if err := json.Unmarshal(data, &l); err != nil {
		return nil, fmt.Errorf("decode ledger %s: %w", path, err)
	}
	return &l, nil
}

// LoadOrInitLedger loads ledger.json if present, otherwise initializes a fresh default ledger
// anchored to cfg and now. It also aligns cycle start days and monthly grant tiers with cfg.
func LoadOrInitLedger(path string, cfg config.Config, now time.Time) (*ledger.Ledger, bool, error) {
	l, err := LoadLedger(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, false, err
		}
		l = ledger.NewDefault(now, cfg.OpenAICycleStartDay, cfg.GCPCycleStartDay, cfg.ColabCycleStartDay)
		applyConfigToLedger(l, cfg)
		l.AdvanceCycles(now)
		return l, true, nil
	}

	applyConfigToLedger(l, cfg)
	l.AdvanceCycles(now)
	return l, false, nil
}

func applyConfigToLedger(l *ledger.Ledger, cfg config.Config) {
	l.OpenAI.CycleStartDay = cfg.OpenAICycleStartDay
	if cfg.OpenAIMonthlyGrantUSD > 0 {
		l.OpenAI.MonthlyGrantUSD = cfg.OpenAIMonthlyGrantUSD
	}
	l.GCP.CycleStartDay = cfg.GCPCycleStartDay
	if cfg.GCPMonthlyGrantUSD > 0 {
		l.GCP.MonthlyGrantUSD = cfg.GCPMonthlyGrantUSD
	}
	l.Colab.CycleStartDay = cfg.ColabCycleStartDay
	if cfg.ColabMonthlyGrantCCU > 0 {
		l.Colab.MonthlyGrantCCU = cfg.ColabMonthlyGrantCCU
	}
	l.GoogleAICredits.CycleStartDay = cfg.GoogleAICycleStartDay
	if cfg.GoogleAIMonthlyGrantCred > 0 {
		oldGrant := l.GoogleAICredits.MonthlyGrantCredits
		newGrant := cfg.GoogleAIMonthlyGrantCred
		if oldGrant > 0 && oldGrant != newGrant && l.GoogleAICredits.SpentMonthlyCredits > 0 {
			oldRem := math.Max(0, oldGrant-l.GoogleAICredits.SpentMonthlyCredits)
			if oldRem <= newGrant {
				l.GoogleAICredits.SpentMonthlyCredits = math.Round((newGrant-oldRem)*100) / 100
			} else {
				l.GoogleAICredits.SpentMonthlyCredits = 0
			}
		}
		l.GoogleAICredits.MonthlyGrantCredits = newGrant
	}
}

// SaveAll persists both ledger.json and the freshly computed state.json atomically.
func SaveAll(ledgerPath, statePath string, l *ledger.Ledger, now time.Time) (ledger.StateSnapshot, error) {
	snap := l.Snapshot(now)
	if err := WriteLedger(ledgerPath, l); err != nil {
		return snap, err
	}
	if err := WriteState(statePath, snap); err != nil {
		return snap, err
	}
	return snap, nil
}
