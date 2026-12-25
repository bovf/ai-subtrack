package tui

import (
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/local/ai-subtrack/pkgs/subtrack/internal/ledger"
)

// WatchOptions supplies callbacks for interactive watch mode (`subtrack -w`).
type WatchOptions struct {
	In              *os.File
	Out             io.Writer
	TickInterval    time.Duration
	GPURates        map[string]float64
	LoadSnapshot    func() (ledger.StateSnapshot, error)
	OnToggleClaim   func(poolKey string) (string, ledger.StateSnapshot, error)
	OnLogColab      func(gpu string, hours float64) (string, ledger.StateSnapshot, error)
	OnLogAICredits  func(credits float64) (string, ledger.StateSnapshot, error)
	OnSetBalance    func(poolKey string, amount float64) (string, ledger.StateSnapshot, error)
	OnSync          func(ctx context.Context) (string, ledger.StateSnapshot, error)
	OnOpenURL       func(url string) error
}

type poolRowMeta struct {
	key        string
	label      string
	billingURL string
}

var poolOrder = []poolRowMeta{
	{key: "openai_api", label: "OpenAI API", billingURL: ledger.OpenAIBillingURL},
	{key: "gcp_credits", label: "GCP Ultra", billingURL: ledger.GCPBillingURL},
	{key: "colab_ccu", label: "Colab CCUs", billingURL: ledger.ColabBillingURL},
	{key: "google_ai_credits", label: "AI Credits", billingURL: ledger.GoogleAICreditsURL},
}

// RenderTable prints the plain Markdown/ASCII table for `subtrack` stdout and watch mode.
// When watchMode is true, cursorIdx (0..3) highlights the selected pool with `>`.
func RenderTable(snap ledger.StateSnapshot, now time.Time, cursorIdx int, watchMode bool) string {
	localNow := now.Local()
	tzName, _ := localNow.Zone()
	if tzName == "" {
		tzName = "UTC"
	}

	var b strings.Builder
	fmt.Fprintf(&b, "SUBTRACK · %s %s (Synced %s)\n\n",
		localNow.Format("2006-01-02 15:04"),
		tzName,
		formatRelativeAge(now, snap.UpdatedAt),
	)

	oai := snap.Pools.OpenAIAPI
	gcp := snap.Pools.GCPCredits
	colab := snap.Pools.ColabCCU
	ai := snap.Pools.GoogleAICredits

	headers := []string{"POOL", "REMAINING", "USED", "PACE / TARGET", "EXPIRES / RESET", "STATUS"}
	rows := [][]string{
		{
			formatPoolName(oai.Label, "OpenAI API", 0, cursorIdx, watchMode),
			formatOpenAIRemaining(oai),
			fmt.Sprintf("%.1f%%", oai.UsedPct),
			formatOpenAIPace(oai),
			formatHardReset(oai.ResetAt, oai.DaysLeft),
			formatOpenAIStatus(oai),
		},
		{
			formatPoolName(gcp.Label, "GCP Ultra", 1, cursorIdx, watchMode),
			fmt.Sprintf("$%.2f / $%.2f", gcp.Remaining, gcp.Total),
			fmt.Sprintf("%.1f%%", gcp.UsedPct),
			"—",
			formatRolloverExpiry(gcp.NextExpiryAt, "12m"),
			formatSimpleStatus(gcp.Status),
		},
		{
			formatPoolName(colab.Label, "Colab CCUs", 2, cursorIdx, watchMode),
			fmt.Sprintf("%s / %s", formatCommaInt(colab.Remaining), formatCommaInt(colab.Total)),
			fmt.Sprintf("%.1f%%", colab.UsedPct),
			formatColabPace(colab),
			formatRolloverExpiry(colab.NextExpiryAt, "90d"),
			formatColabStatus(colab),
		},
	}

	if ai.Total > 0 {
		rows = append(rows, []string{
			formatPoolName(ai.Label, "AI Credits", 3, cursorIdx, watchMode),
			fmt.Sprintf("%s / %s", formatCommaInt(ai.Remaining), formatCommaInt(ai.Total)),
			fmt.Sprintf("%.1f%%", ai.UsedPct),
			formatAICreditsPace(ai),
			formatHardReset(ai.ResetAt, ai.DaysLeft),
			formatAICreditsStatus(ai),
		})
	}

	widths := make([]int, len(headers))
	for i, h := range headers {
		widths[i] = utf8.RuneCountInString(h)
	}
	for _, r := range rows {
		for i, cell := range r {
			if w := utf8.RuneCountInString(cell); w > widths[i] {
				widths[i] = w
			}
		}
	}

	writeMarkdownRow(&b, headers, widths)
	writeMarkdownSep(&b, widths)
	for _, r := range rows {
		writeMarkdownRow(&b, r, widths)
	}

	renderUsageLimitsTable(&b, snap.UsageLimits, now)

	b.WriteString("\nACTIONS & FIFO BUCKETS\n")

	for _, alert := range snap.Alerts {
		if alert.DueInDays > 0 {
			fmt.Fprintf(&b, "[!] %s (due in %dd · %s)\n", alert.Title, alert.DueInDays, alert.ActionURL)
		} else {
			fmt.Fprintf(&b, "[!] %s (%s)\n", alert.Title, alert.ActionURL)
		}
	}

	if oai.Claimed && oai.Remaining > 0 {
		if oai.Status == ledger.StatusUnderBurning {
			fmt.Fprintf(&b, "[!] OpenAI API: Burn $%.2f in %d days (unused balance forfeits %s)\n",
				oai.Remaining, oai.DaysLeft, oai.ResetAt.Format("Jan 02"))
		} else {
			fmt.Fprintf(&b, "[x] OpenAI API: On pace ($%.2f left, resets %s · HARD)\n",
				oai.Remaining, oai.ResetAt.Format("Jan 02"))
		}
	}

	if oai.Usage.Requests > 0 {
		fmt.Fprintf(&b, "[i] OpenAI Cycle Usage: %s reqs · %s in / %s out tokens\n",
			formatCommaInt(int(oai.Usage.Requests)),
			formatCompactTokens(oai.Usage.InputTokens),
			formatCompactTokens(oai.Usage.OutputTokens),
		)
	}

	if gcp.Claimed {
		if len(gcp.Buckets) > 1 {
			parts := make([]string, 0, len(gcp.Buckets))
			for _, bucket := range gcp.Buckets {
				parts = append(parts, fmt.Sprintf("$%.2f (exp %s)", bucket.Remaining, bucket.ExpiresAt.Format("Jan 2006")))
			}
			fmt.Fprintf(&b, "[i] GCP FIFO Queue: %s\n", strings.Join(parts, " -> "))
		} else {
			gcpMonthly := gcp.Total
			if gcpMonthly <= 0 {
				gcpMonthly = ledger.GCPMonthlyGrantUSD
			}
			fmt.Fprintf(&b, "[x] Google Developer GCP link active ($%.2f/mo auto-credited)\n", gcpMonthly)
		}
	} else {
		fmt.Fprintf(&b, "[ ] Google Developer GCP link pending (run: subtrack claim gcp_credits)\n")
	}

	if len(colab.Buckets) > 0 {
		parts := make([]string, 0, len(colab.Buckets))
		for _, bucket := range colab.Buckets {
			parts = append(parts, fmt.Sprintf("%s CCU (exp %s)",
				formatCommaInt(int(math.Round(bucket.Remaining))),
				bucket.ExpiresAt.Format("Jan 02"),
			))
		}
		line := fmt.Sprintf("[i] Colab FIFO Queue: %s", strings.Join(parts, " -> "))
		if colab.ActiveVMs > 0 || colab.ActiveRatePerHr > 0 {
			line += fmt.Sprintf(" (LIVE: %d VM · %.1f CCU/hr)", colab.ActiveVMs, colab.ActiveRatePerHr)
		}
		fmt.Fprintf(&b, "%s\n", line)
	} else {
		fmt.Fprintf(&b, "[i] Colab FIFO Queue: %s CCU (exp %s)\n",
			formatCommaInt(colab.Remaining),
			colab.NextExpiryAt.Format("Jan 02"),
		)
	}

	if ai.Total > 0 {
		if ai.TopUpCredits > 0 {
			fmt.Fprintf(&b, "[i] Google AI Credits (Flow/Veo): %s monthly + %s non-expiring top-up\n",
				formatCommaInt(ai.Remaining), formatCommaInt(ai.TopUpCredits))
		} else if ai.Status == ledger.StatusUnderBurning {
			fmt.Fprintf(&b, "[!] Google AI Credits (Flow/Veo): %s credits forfeit %s (%s/day)\n",
				formatCommaInt(ai.Remaining), ai.ResetAt.Format("Jan 02"), formatCommaInt(ai.DailyTargetCredits))
		}
	}

	return b.String()
}

// RunWatch runs the live-refreshing 1s watch TUI with single-key actions.
func RunWatch(ctx context.Context, opts WatchOptions) error {
	in := opts.In
	if in == nil {
		in = os.Stdin
	}
	out := opts.Out
	if out == nil {
		out = os.Stdout
	}
	tick := opts.TickInterval
	if tick <= 0 {
		tick = time.Second
	}
	openURL := opts.OnOpenURL
	if openURL == nil {
		openURL = OpenExternalURL
	}

	if !isTerminal(in.Fd()) {
		return fmt.Errorf("watch mode (-w) requires an interactive terminal (TTY)")
	}

	oldState, err := makeRaw(in.Fd())
	if err != nil {
		return err
	}
	defer func() {
		_ = restoreTerm(in.Fd(), oldState)
		_, _ = fmt.Fprint(out, "\x1b[?25h\n")
	}()

	_, _ = fmt.Fprint(out, "\x1b[?25l")

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	keyCh := make(chan []byte, 32)
	go readKeyLoop(in, keyCh)

	snap, err := opts.LoadSnapshot()
	statusMsg := "Ready"
	if err != nil {
		statusMsg = "Warning: " + err.Error()
	}

	cursor := 0
	type promptMode int
	const (
		modeNormal promptMode = iota
		modeLogGPU
		modeLogHours
		modeLogAICredits
		modeSetBalance
	)
	mode := modeNormal
	inputBuf := ""
	chosenGPU := ""

	render := func() {
		var frame strings.Builder
		frame.WriteString("\x1b[H")
		table := RenderTable(snap, time.Now(), cursor, true)
		for _, line := range strings.Split(table, "\n") {
			frame.WriteString(line)
			frame.WriteString("\x1b[K\r\n")
		}

		switch mode {
		case modeLogGPU:
			gpus := sortedGPUNames(opts.GPURates)
			fmt.Fprintf(&frame, "LOG COLAB GPU [%s] > %s_\x1b[K\r\n", gpus, inputBuf)
			frame.WriteString("[Enter] confirm  [Esc] cancel\x1b[K\r\n")
		case modeLogHours:
			fmt.Fprintf(&frame, "LOG COLAB HOURS (%s @ %.1f CCU/hr) > %s_\x1b[K\r\n",
				chosenGPU, opts.GPURates[chosenGPU], inputBuf)
			frame.WriteString("[Enter] deduct FIFO  [Esc] cancel\x1b[K\r\n")
		case modeLogAICredits:
			fmt.Fprintf(&frame, "LOG GOOGLE AI CREDITS SPENT (Flow/Veo) > %s_\x1b[K\r\n", inputBuf)
			frame.WriteString("[Enter] deduct  [Esc] cancel\x1b[K\r\n")
		case modeSetBalance:
			fmt.Fprintf(&frame, "SET ACCUMULATED BALANCE (%s) > %s_\x1b[K\r\n", poolOrder[cursor].label, inputBuf)
			frame.WriteString("[Enter] update balance  [Esc] cancel\x1b[K\r\n")
		default:
			fmt.Fprintf(&frame, "STATUS: %s\x1b[K\r\n", statusMsg)
			frame.WriteString("[↑/↓ j/k] select  [c] claim  [g] GPU  [a] AI creds  [b] set bal  [r] sync  [o] web  [q] quit\x1b[K\r\n")
		}
		frame.WriteString("\x1b[J")
		_, _ = io.WriteString(out, frame.String())
	}

	render()

	ticker := time.NewTicker(tick)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-sigCh:
			return nil
		case <-ticker.C:
			if mode == modeNormal {
				if latest, lErr := opts.LoadSnapshot(); lErr == nil {
					snap = latest
				}
			}
			render()
		case buf, ok := <-keyCh:
			if !ok {
				return nil
			}
			if len(buf) == 0 {
				continue
			}

			if buf[0] == 3 {
				return nil
			}

			if mode != modeNormal {
				for _, b := range buf {
					if b == 3 {
						return nil
					}
					switch b {
					case 27: // Esc
						mode = modeNormal
						inputBuf = ""
						chosenGPU = ""
						statusMsg = "Cancelled"
					case '\r', '\n':
						val := strings.TrimSpace(inputBuf)
						switch mode {
						case modeLogGPU:
							gpu := strings.ToLower(val)
							if _, ok := opts.GPURates[gpu]; !ok {
								statusMsg = fmt.Sprintf("Unknown GPU %q (choose: %s)", gpu, sortedGPUNames(opts.GPURates))
								mode = modeNormal
								inputBuf = ""
							} else {
								chosenGPU = gpu
								inputBuf = ""
								mode = modeLogHours
							}
						case modeLogHours:
							hrs, parseErr := strconv.ParseFloat(val, 64)
							if parseErr != nil || hrs <= 0 {
								statusMsg = fmt.Sprintf("Invalid hours %q", val)
							} else if opts.OnLogColab != nil {
								msg, updated, logErr := opts.OnLogColab(chosenGPU, hrs)
								if logErr != nil {
									statusMsg = "Error: " + logErr.Error()
								} else {
									snap = updated
									statusMsg = msg
								}
							}
							mode = modeNormal
							inputBuf = ""
							chosenGPU = ""
						case modeLogAICredits:
							creds, parseErr := strconv.ParseFloat(val, 64)
							if parseErr != nil || creds <= 0 {
								statusMsg = fmt.Sprintf("Invalid credits %q", val)
							} else if opts.OnLogAICredits != nil {
								msg, updated, logErr := opts.OnLogAICredits(creds)
								if logErr != nil {
									statusMsg = "Error: " + logErr.Error()
								} else {
									snap = updated
									statusMsg = msg
								}
							}
							mode = modeNormal
							inputBuf = ""
						case modeSetBalance:
							amt, parseErr := strconv.ParseFloat(val, 64)
							if parseErr != nil || amt < 0 {
								statusMsg = fmt.Sprintf("Invalid balance %q", val)
							} else if opts.OnSetBalance != nil {
								msg, updated, setErr := opts.OnSetBalance(poolOrder[cursor].key, amt)
								if setErr != nil {
									statusMsg = "Error: " + setErr.Error()
								} else {
									snap = updated
									statusMsg = msg
								}
							}
							mode = modeNormal
							inputBuf = ""
						}
					case 127, 8: // Backspace
						if len(inputBuf) > 0 {
							inputBuf = inputBuf[:len(inputBuf)-1]
						}
					default:
						if b >= 32 && b < 127 {
							inputBuf += string(b)
						}
					}
				}
				render()
				continue
			}

			if len(buf) >= 3 && buf[0] == 27 && buf[1] == '[' {
				switch buf[2] {
				case 'A':
					cursor = (cursor + len(poolOrder) - 1) % len(poolOrder)
				case 'B':
					cursor = (cursor + 1) % len(poolOrder)
				}
				render()
				continue
			}

			switch buf[0] {
			case 'q', 'Q':
				return nil
			case 'k', 'K':
				cursor = (cursor + len(poolOrder) - 1) % len(poolOrder)
			case 'j', 'J':
				cursor = (cursor + 1) % len(poolOrder)
			case 'c', 'C':
				if opts.OnToggleClaim != nil {
					msg, updated, cErr := opts.OnToggleClaim(poolOrder[cursor].key)
					if cErr != nil {
						statusMsg = "Claim: " + cErr.Error()
					} else {
						snap = updated
						statusMsg = msg
					}
				}
			case 'g', 'G':
				mode = modeLogGPU
				inputBuf = ""
				chosenGPU = ""
			case 'a', 'A':
				mode = modeLogAICredits
				inputBuf = ""
			case 'b', 'B':
				mode = modeSetBalance
				inputBuf = ""
			case 'r', 'R':
				if opts.OnSync != nil {
					statusMsg = "Syncing..."
					render()
					msg, updated, sErr := opts.OnSync(ctx)
					if sErr != nil {
						statusMsg = "Sync error: " + sErr.Error()
					} else {
						snap = updated
						statusMsg = msg
					}
				}
			case 'o', 'O':
				targetURL := poolOrder[cursor].billingURL
				if oErr := openURL(targetURL); oErr != nil {
					statusMsg = "Open URL failed: " + oErr.Error()
				} else {
					statusMsg = "Opened " + targetURL
				}
			}
			render()
		}
	}
}

// OpenExternalURL launches the user's preferred browser ($BROWSER or xdg-open) detached for targetURL.
func OpenExternalURL(targetURL string) error {
	return OpenBrowserURL("", targetURL)
}

// OpenBrowserURL launches targetURL using (in order):
//  1. explicit browserCmd (from config.toml `browser_cmd`),
//  2. $BROWSER environment variable (supporting POSIX colon-separated lists and optional %s),
//  3. xdg-open fallback.
func OpenBrowserURL(browserCmd, targetURL string) error {
	if !strings.HasPrefix(targetURL, "https://") && !strings.HasPrefix(targetURL, "http://") {
		return fmt.Errorf("refusing non-http URL %q", targetURL)
	}

	candidates := make([]string, 0, 4)
	if s := strings.TrimSpace(browserCmd); s != "" {
		candidates = append(candidates, s)
	}
	if envBrowser := strings.TrimSpace(os.Getenv("BROWSER")); envBrowser != "" {
		for _, entry := range strings.Split(envBrowser, ":") {
			if e := strings.TrimSpace(entry); e != "" {
				candidates = append(candidates, e)
			}
		}
	}

	for _, cand := range candidates {
		fields := strings.Fields(cand)
		if len(fields) == 0 {
			continue
		}
		bin, err := exec.LookPath(fields[0])
		if err != nil {
			continue
		}
		args := make([]string, 0, len(fields))
		replaced := false
		for _, arg := range fields[1:] {
			if strings.Contains(arg, "%s") {
				args = append(args, strings.ReplaceAll(arg, "%s", targetURL))
				replaced = true
			} else {
				args = append(args, arg)
			}
		}
		if !replaced {
			args = append(args, targetURL)
		}
		cmd := exec.Command(bin, args...)
		cmd.Stdout = io.Discard
		cmd.Stderr = io.Discard
		if err := cmd.Start(); err == nil {
			return nil
		}
	}

	cmd := exec.Command("xdg-open", targetURL)
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	return cmd.Start()
}

func readKeyLoop(in *os.File, ch chan<- []byte) {
	defer close(ch)
	buf := make([]byte, 8)
	for {
		n, err := in.Read(buf)
		if err != nil {
			return
		}
		if n > 0 {
			cp := make([]byte, n)
			copy(cp, buf[:n])
			ch <- cp
		}
	}
}

func formatPoolName(label, fallback string, idx, cursorIdx int, watchMode bool) string {
	name := label
	if strings.TrimSpace(name) == "" {
		name = fallback
	}
	if !watchMode {
		return name
	}
	if idx == cursorIdx {
		return "> " + name
	}
	return "  " + name
}

func formatOpenAIRemaining(p ledger.OpenAIPool) string {
	base := fmt.Sprintf("$%.2f / $%.2f", p.Remaining, p.Total)
	if p.PrepaidBalanceUSD > 0 {
		return fmt.Sprintf("%s (+$%.2f)", base, p.PrepaidBalanceUSD)
	}
	return base
}

func formatOpenAIPace(p ledger.OpenAIPool) string {
	if p.Remaining <= 0 {
		return "—"
	}
	return fmt.Sprintf("$%.2f / day", p.DailyTargetUSD)
}

func formatHardReset(resetAt time.Time, daysLeft int) string {
	if resetAt.IsZero() {
		return "—"
	}
	return fmt.Sprintf("%s (%dd · HARD)", resetAt.Format("Jan 02"), daysLeft)
}

func formatOpenAIStatus(p ledger.OpenAIPool) string {
	switch p.Status {
	case ledger.StatusUnderBurning:
		return "! UNDER-BURNING"
	case ledger.StatusClaimPending:
		return "! CLAIM PENDING"
	case ledger.StatusDepleted:
		return "DEPLETED"
	default:
		return "OK"
	}
}

func formatSimpleStatus(status string) string {
	switch status {
	case ledger.StatusClaimPending:
		return "! CLAIM PENDING"
	case ledger.StatusExpiringSoon:
		return "! EXPIRING SOON"
	case ledger.StatusDepleted:
		return "DEPLETED"
	default:
		return "OK"
	}
}

func formatColabPace(p ledger.ColabPool) string {
	if p.DailyTargetCCU <= 0 {
		return "—"
	}
	return fmt.Sprintf("%s CCU / day", formatCommaInt(p.DailyTargetCCU))
}

func formatColabStatus(p ledger.ColabPool) string {
	base := formatSimpleStatus(p.Status)
	if p.BankedExtra > 0 {
		return fmt.Sprintf("%s (+%s bank)", base, formatCommaInt(p.BankedExtra))
	}
	return base
}

func formatAICreditsPace(p ledger.GoogleAICreditsPool) string {
	if p.DailyTargetCredits <= 0 {
		return "—"
	}
	return fmt.Sprintf("%s / day", formatCommaInt(p.DailyTargetCredits))
}

func formatAICreditsStatus(p ledger.GoogleAICreditsPool) string {
	base := "OK"
	switch p.Status {
	case ledger.StatusUnderBurning:
		base = "! UNDER-BURNING"
	case ledger.StatusDepleted:
		base = "DEPLETED"
	}
	if p.TopUpCredits > 0 {
		return fmt.Sprintf("%s (+%s top-up)", base, formatCommaInt(p.TopUpCredits))
	}
	return base
}

func formatRolloverExpiry(t time.Time, window string) string {
	if t.IsZero() {
		return "—"
	}
	return fmt.Sprintf("%s (%s)", t.Format("Jan 02, 2006"), window)
}

func renderUsageLimitsTable(b *strings.Builder, limits ledger.UsageLimits, now time.Time) {
	if !limits.Codex.Configured && !limits.GoogleAIPlan.Configured {
		return
	}

	headers := []string{"SUBSCRIPTION LIMIT", "WINDOW", "REMAINING", "USED", "RESETS", "STATUS"}
	rows := make([][]string, 0, 6)

	if limits.Codex.Configured {
		planLabel := "Codex"
		if pretty := formatPlanType(limits.Codex.PlanType); pretty != "" {
			planLabel = fmt.Sprintf("Codex (%s)", pretty)
		}
		if len(limits.Codex.Windows) == 0 {
			rows = append(rows, []string{planLabel, "—", "—", "—", "—", formatLimitStatus(limits.Codex.Status)})
		} else {
			for _, w := range limits.Codex.Windows {
				rows = append(rows, []string{
					planLabel,
					w.Label,
					fmt.Sprintf("%.1f%%", w.RemainingPct),
					fmt.Sprintf("%.1f%%", w.UsedPct),
					formatResetCountdown(w.ResetAt, now),
					formatLimitStatus(w.Status),
				})
			}
		}
	}

	if limits.GoogleAIPlan.Configured {
		for _, g := range limits.GoogleAIPlan.Groups {
			groupLabel := "Google AI · " + compactPlanGroupName(g.Name)
			for _, w := range g.Windows {
				rows = append(rows, []string{
					groupLabel,
					w.Label,
					fmt.Sprintf("%.1f%%", w.RemainingPct),
					fmt.Sprintf("%.1f%%", w.UsedPct),
					formatResetCountdown(w.ResetAt, now),
					formatLimitStatus(w.Status),
				})
			}
		}
	}

	if len(rows) == 0 {
		return
	}

	widths := make([]int, len(headers))
	for i, h := range headers {
		widths[i] = utf8.RuneCountInString(h)
	}
	for _, r := range rows {
		for i, cell := range r {
			if w := utf8.RuneCountInString(cell); w > widths[i] {
				widths[i] = w
			}
		}
	}

	b.WriteString("\nSUBSCRIPTION USAGE LIMITS\n\n")
	writeMarkdownRow(b, headers, widths)
	writeMarkdownSep(b, widths)
	for _, r := range rows {
		writeMarkdownRow(b, r, widths)
	}
}

func formatPlanType(plan string) string {
	switch strings.ToLower(strings.TrimSpace(plan)) {
	case "":
		return ""
	case "prolite", "pro_lite", "pro-lite":
		return "Pro Lite"
	case "pro":
		return "Pro"
	case "plus":
		return "Plus"
	case "team":
		return "Team"
	case "enterprise":
		return "Enterprise"
	case "free":
		return "Free"
	default:
		return plan
	}
}

func compactPlanGroupName(name string) string {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch {
	case strings.Contains(lower, "gemini"):
		return "Gemini"
	case strings.Contains(lower, "claude"):
		return "Claude & GPT"
	default:
		return strings.TrimSpace(name)
	}
}

func formatLimitStatus(status string) string {
	switch status {
	case ledger.StatusLimitReached:
		return "! LIMIT REACHED"
	case ledger.StatusHighUsage:
		return "! HIGH USAGE"
	case ledger.StatusUnconfigured:
		return "UNCONFIGURED"
	default:
		return "OK"
	}
}

func formatResetCountdown(resetAt, now time.Time) string {
	if resetAt.IsZero() {
		return "—"
	}
	d := resetAt.Sub(now)
	local := resetAt.Local()
	if d <= 0 {
		return "Resetting now"
	}
	totalMins := int(d.Minutes())
	days := totalMins / (24 * 60)
	hours := (totalMins % (24 * 60)) / 60
	mins := totalMins % 60
	var rel string
	switch {
	case days > 0:
		rel = fmt.Sprintf("%dd %dh", days, hours)
	case hours > 0:
		rel = fmt.Sprintf("%dh %dm", hours, mins)
	default:
		if mins < 1 {
			mins = 1
		}
		rel = fmt.Sprintf("%dm", mins)
	}
	if local.Format("2006-01-02") == now.Local().Format("2006-01-02") {
		return fmt.Sprintf("Today %s (%s)", local.Format("15:04"), rel)
	}
	return fmt.Sprintf("%s (%s)", local.Format("Jan 02 15:04"), rel)
}

func formatRelativeAge(now, updated time.Time) string {
	if updated.IsZero() {
		return "never"
	}
	d := now.Sub(updated)
	if d < 0 {
		d = 0
	}
	if d < time.Minute {
		return "just now"
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	}
	if d < 24*time.Hour {
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}

func formatCompactTokens(n int64) string {
	if n >= 1_000_000 {
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000.0)
	}
	if n >= 1_000 {
		return fmt.Sprintf("%.1fk", float64(n)/1_000.0)
	}
	return strconv.FormatInt(n, 10)
}

func formatCommaInt(n int) string {
	neg := n < 0
	if neg {
		n = -n
	}
	s := strconv.Itoa(n)
	if len(s) <= 3 {
		if neg {
			return "-" + s
		}
		return s
	}
	var out []byte
	rem := len(s) % 3
	if rem > 0 {
		out = append(out, s[:rem]...)
		if len(s) > rem {
			out = append(out, ',')
		}
	}
	for i := rem; i < len(s); i += 3 {
		if i > rem {
			out = append(out, ',')
		}
		out = append(out, s[i:i+3]...)
	}
	if neg {
		return "-" + string(out)
	}
	return string(out)
}

func writeMarkdownRow(b *strings.Builder, cells []string, widths []int) {
	b.WriteByte('|')
	for i, c := range cells {
		b.WriteByte(' ')
		b.WriteString(c)
		pad := widths[i] - utf8.RuneCountInString(c)
		if pad > 0 {
			b.WriteString(strings.Repeat(" ", pad))
		}
		b.WriteString(" |")
	}
	b.WriteByte('\n')
}

func writeMarkdownSep(b *strings.Builder, widths []int) {
	b.WriteByte('|')
	for _, w := range widths {
		b.WriteString(strings.Repeat("-", w+2))
		b.WriteByte('|')
	}
	b.WriteByte('\n')
}

func sortedGPUNames(rates map[string]float64) string {
	keys := make([]string, 0, len(rates))
	for k := range rates {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return strings.Join(keys, "/")
}
