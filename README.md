# `ai-subtrack`

Track monthly AI subscription credits, burn pace, and FIFO expiration windows for **ChatGPT Pro ($100/mo)** and **Google AI Ultra ($99.99/mo)** on **NixOS**.

`ai-subtrack` splits cleanly into two components synchronized through an atomic local state contract (`~/.local/state/subtrack/state.json`):

- **`pkgs/subtrack`** — Zero-CGO Go polling daemon (`subtrackd`) and instant Markdown/ASCII CLI + 1s live watch TUI (`subtrack`).
- **`pkgs/noctalia-subtrack`** — Noctalia Shell (API v3) Wayland bar pill (`widget.luau`) and `340px` declarative popout panel (`panel.luau`).

---

## Credit Pools Modeled

| Pool | Subscription | Monthly Grant | Rollover / Expiry | Notes |
| --- | --- | --- | --- | --- |
| `openai_api` | ChatGPT Pro ($100/$200/$500) | `$100.00 / mo` (configurable) | **Hard cycle reset** (`rollover: false`) | Polls `GET /v1/organization/costs` and `/v1/organization/usage/completions` (requests + tokens). Supports optional prepaid USD balance. |
| `gcp_credits` | Google AI Ultra ($99.99/mo) | `$40.00 / mo` (or `$100` Ultra 20x) | **12-month FIFO** (`rollover: true`) | Requires linking Google Developer Program benefit to Cloud Billing. Supports `manual` or `bigquery` export plus balance seeding (`set-balance` / `add-bucket`). |
| `colab_ccu` | Google AI Ultra ($99.99/mo) | `2,000 CCU / mo` | **90-day FIFO** (`rollover: true`, up to ~6,000 CCU banked) | Log sessions with `subtrack log-colab <gpu> <hours>` (`t4: 1.9`, `l4: 4.8`, `g4: 6.5`, `a100: 14.0` CCU/hr, configurable). |
| `google_ai_credits` | Google AI Ultra ($99.99/mo) | `10,000 AI Credits / mo` (or `25,000` Ultra 20x) | **Hard monthly reset** + non-expiring top-up | Tracks Flow / Whisk / Veo AI Credits (`subtrack log-ai-credits <n>` or 1-click `subtrack sync-flow`); deducts monthly allotment first, then top-up credits. |

### Subscription Usage Limits (`usage_limits`)

| Provider | Subscription | Windows Tracked | Auth / Auto-Discovery |
| --- | --- | --- | --- |
| `codex` | ChatGPT Pro / Pro Lite / Plus | 5-hour session, 7-day weekly, Code Review (`GET https://chatgpt.com/backend-api/wham/usage`) | Auto-discovers `CODEX_ACCESS_TOKEN`, `~/.config/subtrack/auth/codex.json` (`subtrack login codex`), `~/.codex/auth.json` (read-only), or `~/.pi/agent/auth.json` (read-only). |
| `google_ai_plan` | Google AI Ultra / Antigravity | Model groups (`Gemini Models`, `Claude & GPT`) with 5-hour & weekly reset countdowns | Automatically polls `agy usage --json` (Antigravity CLI), with optional fallback to `cloudcode-pa.googleapis.com/v1internal:retrieveUserQuotaSummary`. |

---

## 1. NixOS Development Environment (`direnv` / `nix develop`)

The repository ships a modular Nix flake (`flake.nix`, `nix/shells/devshell.nix`, `nix/apps/*.nix`, `nix/modules/*.nix`) and a tracked `.envrc` containing `use flake`.

### Automatic activation via `direnv`

```bash
direnv allow
```

### Manual activation via `nix develop`

```bash
nix develop
```

Inside an interactive Bash shell, the devshell enables a custom prompt indicator showing:

```text
[subtrack-dev] (go1.27.4 · main · oai:UNDER_BURNING) ~/ai-subtrack$
```

Included devshell tools: `go`, `gopls`, `golangci-lint`, `gnumake`, `jq`, `sqlite`, `direnv`, `nix-direnv`, `luau`, `luau-lsp`, and `xdg-utils` (with `CGO_ENABLED=0`).

> **Note on Noctalia CLI:** `luau` and `luau-lsp` are provided directly by `nixpkgs` inside the devshell. The `noctalia` shell CLI (`noctalia plugins lint`, `noctalia msg ...`) is distributed via Noctalia's own Nix flake/package rather than `nixpkgs`; make sure `noctalia` (v5+) is installed in your NixOS/Home Manager profile and on `PATH` when running `make lint-noctalia` or `nix run .#lint-noctalia`.

---

## 2. Flake Apps & `Makefile` Targets

### Flake Apps (`nix run`)

```bash
nix run .#sync           # Run one immediate poll cycle and atomically write state.json
nix run .#tui            # Launch the live-refreshing 1s watch TUI (subtrack -w)
nix run .#lint-noctalia  # Run `noctalia plugins lint .` against pkgs/noctalia-subtrack
nix run .                # Print the plain Markdown/ASCII status table and exit immediately
```

### `Makefile` Targets

```bash
make build          # Zero-CGO builds bin/subtrack and bin/subtrackd
make test           # Runs all Go unit tests (CGO_ENABLED=0)
make lint           # Runs go vet and golangci-lint
make run-cli        # Prints the Markdown/ASCII table via `go run`
make run-watch      # Launches interactive watch mode (`subtrack -w`)
make lint-noctalia  # Lints pkgs/noctalia-subtrack via `noctalia plugins lint .`
make check          # Runs build + test + lint + lint-noctalia
```

### Flake Validation

```bash
nix flake check
```

---

## 3. Configuration (`~/.config/subtrack/config.toml`)

Generate a starter configuration file:

```bash
subtrack init-config
```

Example `~/.config/subtrack/config.toml`:

```toml
# Environment variable OPENAI_ADMIN_KEY overrides openai_admin_key.
openai_admin_key = ""
openai_cycle_start_day = 19

# "manual" (default) or "bigquery"
gcp_billing_mode = "manual"
gcp_bq_table = ""
gcp_cycle_start_day = 1

colab_cycle_start_day = 1
terminal_cmd = "foot -e subtrack -w"

[colab_gpu_rates]
t4 = 1.9
l4 = 4.8
g4 = 6.5
a100 = 14.0
```

- **OpenAI API Costs & Usage polling:** Set `OPENAI_ADMIN_KEY` (recommended via environment or `EnvironmentFile` from `sops-nix`/`agenix`) to enable `GET /v1/organization/costs` and `/v1/organization/usage/completions` polling. Without a key, `subtrack sync` runs cleanly in local/manual mode (`subtrack log-openai <usd>`).
- **Google Colab CCU auto-sync (`colab_sync_mode = "auto"`):** Automatically polls live CCU balance, active VM count, and hourly burn rate via `google-colab-cli` (`colab usage`) if installed, or directly via `GET https://colab.research.google.com/tun/m/ccu-info` using `COLAB_ACCESS_TOKEN` / Google OAuth ADC (`~/.config/gcloud/application_default_credentials.json`). Falls back silently to local FIFO tracking when unauthenticated.
- **GCP Billing (`gcp_billing_mode`):** Defaults to `"manual"` (`subtrack log-gcp <usd>`). Set `gcp_billing_mode = "bigquery"` and `gcp_bq_table = "project.dataset.table"` to query both gross cost and promotional credit drawdowns via `GCP_ACCESS_TOKEN`, pure-Go Google ADC refresh-token OAuth (`application_default_credentials.json`), `gcloud`, or the `bq` CLI, with automatic fallback to the local ledger if unavailable.

---

## 4. CLI & Watch TUI Usage

```bash
# Instant plain Markdown/ASCII table to stdout (0ms TUI lock-in)
subtrack

# Raw shared JSON snapshot
subtrack --json

# Live-refreshing 1s watch TUI with minimal cursor (`>`) and single-key actions:
#   [↑/↓ j/k] select pool   [c] toggle claim   [g] inline GPU logger
#   [r] force sync now      [o] open billing   [q] quit
subtrack -w

# OAuth / CLI sign-in for Codex, Google AI Plan, Google Colab & Google Cloud (BigQuery)
subtrack login codex
subtrack login google-ai
subtrack login colab
subtrack login gcp
subtrack auth-status
subtrack logout codex

# Mutations (all atomically rewrite ~/.local/state/subtrack/state.json immediately)
subtrack sync
subtrack claim openai_api
subtrack claim gcp_credits
subtrack log-colab a100 2.5
subtrack log-gcp 8.50
subtrack log-ai-credits 1500

# Seed previously accumulated rollover balances or top-up credits
subtrack set-balance gcp_credits 120.00
subtrack set-balance colab_ccu 4840
subtrack set-balance --topup 5000 google_ai_credits 10000
subtrack add-bucket gcp_credits 40.00 2027-08-01
```

---

## 5. Installing the Noctalia Shell Plugin (`pkgs/noctalia-subtrack`)

### Option A: Local Development Source via `noctalia msg`

Add this repository's `pkgs/` directory (which contains the `noctalia-subtrack/` plugin folder matching `id = "local/noctalia-subtrack"`) as a local plugin source:

```bash
noctalia msg plugins source add local path /path/to/ai-subtrack/pkgs
noctalia msg plugins enable local/noctalia-subtrack
```

Then add the **AI SubTrack** widget (`local/noctalia-subtrack:bar`) to your Noctalia bar in Settings (or toggle the panels directly):

- Popout dashboard: `noctalia msg panel-toggle local/noctalia-subtrack:panel` (left-click bar pill)
- Log Usage & Set Accumulated Balances: `noctalia msg panel-toggle local/noctalia-subtrack:log` (click **Log / Bal** in panel footer)
- Settings window (billing cycle, grant tiers, masked OpenAI Admin API key, GCP mode, terminal command): `noctalia msg panel-toggle local/noctalia-subtrack:settings` (right-click bar pill or click the `⚙` icon in the panel header)

Verify manifest & Luau health anytime with:

```bash
nix run .#lint-noctalia
# or
cd pkgs/noctalia-subtrack && noctalia plugins lint .
```

### Option B: Home Manager Module (Declarative)

See Section 6 below — enabling `services.subtrack.noctaliaPlugin.enable = true;` automatically installs the plugin to `~/.local/share/noctalia/plugins/noctalia-subtrack`.

---

## 6. Running `subtrackd` via Systemd User Service / Timer

### Option A: Manual User Units

Copy the included unit files from `pkgs/subtrack/systemd/` (or from `nix build .#subtrackd` -> `result/share/systemd/user/`):

```bash
mkdir -p ~/.config/systemd/user
cp pkgs/subtrack/systemd/subtrackd.service ~/.config/systemd/user/
# Optional: if using the 15-minute timer instead of the persistent daemon:
cp pkgs/subtrack/systemd/subtrackd.timer pkgs/subtrack/systemd/subtrackd-sync.service ~/.config/systemd/user/

systemctl --user daemon-reload

# Persistent background daemon (polls every 15m):
systemctl --user enable --now subtrackd.service

# OR systemd timer mode (runs `subtrackd --once` every 15m):
# systemctl --user enable --now subtrackd.timer
```

Check logs:

```bash
journalctl --user -u subtrackd.service -f
```

### Option B: Declarative NixOS / Home Manager Modules

Add `ai-subtrack` to your flake inputs:

```nix
{
  inputs.ai-subtrack.url = "path:/path/to/ai-subtrack";
}
```

#### Home Manager Module (Declarative Tracker Config)

Typed declarative options write `~/.config/subtrack/config.toml` (`force = true`) and automatically restart `subtrackd` on rebuild. If you omit all declarative options and `settings`, `~/.config/subtrack/config.toml` stays writable for the Noctalia Settings UI.

```nix
{ config, inputs, ... }:
{
  imports = [ inputs.ai-subtrack.homeManagerModules.default ];

  services.subtrack = {
    enable = true;
    interval = "15m";
    useTimer = false; # set true to use a systemd user timer instead of persistent daemon
    # Pass OPENAI_ADMIN_KEY outside /nix/store (works with sops-nix / agenix string paths):
    # environmentFile = config.sops.secrets.subtrack-env.path;

    noctaliaPlugin.enable = true;

    openai = {
      monthlyGrantUSD = 200; # 100 (Pro Lite), 200 (Pro), or 500 (Pro 500)
      cycleStartDay = 19;
      codexSyncMode = "auto";
    };

    gcp = {
      billingMode = "bigquery"; # "manual" or "bigquery"
      bqTable = "";             # empty = auto-discover gcp_billing_export_v1_*
      cycleStartDay = 1;
      monthlyGrantUSD = 40;
    };

    colab = {
      syncMode = "auto";
      cycleStartDay = 1;
      monthlyGrantCCU = 2000;
      gpuRates = {
        t4 = 1.9;
        l4 = 4.8;
        g4 = 6.5;
        a100 = 14.0;
      };
    };

    googleAI = {
      monthlyCredits = 10000; # 10000 (Ultra 5x) or 25000 (Ultra 20x)
      cycleStartDay = 11;
      planSyncMode = "auto";
    };

    browserBridge = {
      enable = true;
      addr = "127.0.0.1:47821";
      flowUrl = "https://labs.google/fx/tools/flow";
      browserCmd = "brave";
    };

    bar = {
      showCodex = true;
      showGemini = true;
      showRingPercent = false;
      showOpenAIAPI = false;
      showGCP = false;
      showColab = false;
      showAICredits = false;
      showClaimAlerts = true;
    };

    terminalCmd = "foot -e subtrack -w";
    # Escape hatch merged on top of typed options:
    # settings = { ... };
  };
}
```

#### NixOS Module

The NixOS module accepts the exact same typed declarative options (`openai`, `gcp`, `colab`, `googleAI`, `browserBridge`, `bar`, `terminalCmd`, `settings`) and writes `/etc/subtrack/config.toml` (used automatically whenever `~/.config/subtrack/config.toml` is absent):

```nix
{ inputs, ... }:
{
  imports = [ inputs.ai-subtrack.nixosModules.default ];

  services.subtrack = {
    enable = true;
    interval = "15m";
    useTimer = false;
    noctaliaPlugin.enable = true;
    openai = {
      monthlyGrantUSD = 200;
      cycleStartDay = 19;
    };
  };
}
```

---

## Repository Layout

```text
ai-subtrack/
├── .envrc
├── .gitignore
├── go.mod
├── Makefile
├── flake.nix
├── nix/
│   ├── shells/devshell.nix
│   ├── apps/{default,sync,tui,lint-noctalia}.nix
│   └── modules/{nixos,home-manager}.nix
├── pkgs/
│   ├── subtrack/
│   │   ├── cmd/{subtrack,subtrackd}/main.go
│   │   ├── systemd/{subtrackd.service,subtrackd.timer,subtrackd-sync.service}
│   │   └── internal/{config,ledger,providers,state,tui}/
│   └── noctalia-subtrack/
│       ├── plugin.toml
│       ├── widget.luau
│       └── panel.luau
└── README.md
```
