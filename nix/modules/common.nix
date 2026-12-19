{ lib, pkgs }:
let
  tomlFormat = pkgs.formats.toml { };
  dayType = lib.types.nullOr (lib.types.ints.between 1 28);
  numType = lib.types.nullOr lib.types.number;

  optAttr = name: val: lib.optionalAttrs (val != null) { ${name} = val; };
in
{
  inherit tomlFormat;

  # Shared declarative tracker options for both NixOS and Home Manager modules.
  # All typed options default to `null` so enabling `services.subtrack.enable = true`
  # without declarative tracker options leaves ~/.config/subtrack/config.toml writable
  # for the Noctalia Settings UI. Setting any option below (or `settings`) generates
  # config.toml declaratively and restarts subtrackd automatically on rebuild.
  mkTrackerOptions = {
    openai = {
      monthlyGrantUSD = lib.mkOption {
        type = numType;
        default = null;
        example = 200;
        description = "Monthly OpenAI API credit grant in USD (e.g. 100 for Pro Lite, 200 for Pro, 500 for Pro 500).";
      };

      cycleStartDay = lib.mkOption {
        type = dayType;
        default = null;
        example = 19;
        description = "Day of month (1-28) when the OpenAI API credit cycle resets.";
      };

      baseUrl = lib.mkOption {
        type = lib.types.nullOr lib.types.str;
        default = null;
        description = "Override OpenAI API base URL (default: https://api.openai.com).";
      };

      codexSyncMode = lib.mkOption {
        type = lib.types.nullOr (
          lib.types.enum [
            "auto"
            "off"
          ]
        );
        default = null;
        example = "auto";
        description = "ChatGPT Pro / Codex subscription usage limit polling mode.";
      };

      codexBaseUrl = lib.mkOption {
        type = lib.types.nullOr lib.types.str;
        default = null;
        description = "Override Codex usage API base URL (default: https://chatgpt.com).";
      };
    };

    gcp = {
      billingMode = lib.mkOption {
        type = lib.types.nullOr (
          lib.types.enum [
            "manual"
            "bigquery"
          ]
        );
        default = null;
        example = "bigquery";
        description = "GCP spend tracking mode: manual CLI logging or BigQuery billing export.";
      };

      bqTable = lib.mkOption {
        type = lib.types.nullOr lib.types.str;
        default = null;
        example = "my-project.billing_export.gcp_billing_export_v1_XXXXXX";
        description = "Fully qualified BigQuery billing export table (set \"\" for auto-discovery when billingMode = \"bigquery\").";
      };

      cycleStartDay = lib.mkOption {
        type = dayType;
        default = null;
        example = 1;
        description = "Day of month (1-28) when monthly GCP Ultra credits are granted.";
      };

      monthlyGrantUSD = lib.mkOption {
        type = numType;
        default = null;
        example = 40;
        description = "Monthly Google Cloud Ultra credit grant in USD (e.g. 40 or 100).";
      };
    };

    colab = {
      syncMode = lib.mkOption {
        type = lib.types.nullOr (
          lib.types.enum [
            "auto"
            "manual"
          ]
        );
        default = null;
        example = "auto";
        description = "Google Colab CCU balance polling mode.";
      };

      cycleStartDay = lib.mkOption {
        type = dayType;
        default = null;
        example = 1;
        description = "Day of month (1-28) when monthly Colab CCUs are granted.";
      };

      monthlyGrantCCU = lib.mkOption {
        type = numType;
        default = null;
        example = 2000;
        description = "Monthly Google Colab compute unit grant (e.g. 2000).";
      };

      gpuRates = lib.mkOption {
        type = lib.types.nullOr (lib.types.attrsOf lib.types.number);
        default = null;
        example = {
          t4 = 1.9;
          l4 = 4.8;
          g4 = 6.5;
          a100 = 14.0;
        };
        description = "Colab GPU burn rates in CCU/hour for manual CLI logging.";
      };
    };

    googleAI = {
      monthlyCredits = lib.mkOption {
        type = numType;
        default = null;
        example = 10000;
        description = "Monthly Google AI Credits grant for Flow / Whisk / Veo (10000 for Ultra 5x, 25000 for Ultra 20x).";
      };

      cycleStartDay = lib.mkOption {
        type = dayType;
        default = null;
        example = 11;
        description = "Day of month (1-28) when monthly Google AI Credits reset.";
      };

      planSyncMode = lib.mkOption {
        type = lib.types.nullOr (
          lib.types.enum [
            "auto"
            "off"
          ]
        );
        default = null;
        example = "auto";
        description = "Google AI Ultra / Antigravity plan quota polling mode.";
      };

      agyBin = lib.mkOption {
        type = lib.types.nullOr lib.types.str;
        default = null;
        description = "Explicit path to the agy CLI binary for plan quota polling.";
      };
    };

    bar = {
      showCodex = lib.mkOption {
        type = lib.types.nullOr lib.types.bool;
        default = null;
        example = true;
        description = "Show the circular OpenAI Codex limit ring in the Noctalia bar.";
      };

      showGemini = lib.mkOption {
        type = lib.types.nullOr lib.types.bool;
        default = null;
        example = true;
        description = "Show the circular Google Gemini limit ring in the Noctalia bar.";
      };

      showRingPercent = lib.mkOption {
        type = lib.types.nullOr lib.types.bool;
        default = null;
        example = false;
        description = "Show percentage text next to the circular limit rings.";
      };

      showOpenAIAPI = lib.mkOption {
        type = lib.types.nullOr lib.types.bool;
        default = null;
        example = false;
        description = "Show the OpenAI API remaining credit chip in the bar.";
      };

      showGCP = lib.mkOption {
        type = lib.types.nullOr lib.types.bool;
        default = null;
        example = false;
        description = "Show the GCP Ultra credit chip in the bar.";
      };

      showColab = lib.mkOption {
        type = lib.types.nullOr lib.types.bool;
        default = null;
        example = false;
        description = "Show the Colab CCU chip in the bar.";
      };

      showAICredits = lib.mkOption {
        type = lib.types.nullOr lib.types.bool;
        default = null;
        example = false;
        description = "Show the Google AI Credits (Flow/Veo) chip in the bar.";
      };

      showClaimAlerts = lib.mkOption {
        type = lib.types.nullOr lib.types.bool;
        default = null;
        example = true;
        description = "Highlight pending manual grant claim alerts in the bar.";
      };
    };

    terminalCmd = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      example = "foot -e subtrack -w";
      description = "Terminal command used by Noctalia Shell to launch the watch TUI.";
    };

    settings = lib.mkOption {
      type = tomlFormat.type;
      default = { };
      example = {
        openai_monthly_grant_usd = 200;
        openai_cycle_start_day = 19;
        gcp_billing_mode = "bigquery";
        terminal_cmd = "foot -e subtrack -w";
        bar = {
          show_codex = true;
          show_gemini = true;
        };
      };
      description = "Free-form TOML settings merged on top of typed options for config.toml (omit secrets; use environmentFile).";
    };
  };

  mkBrowserBridgeConfigOptions = {
    addr = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      example = "127.0.0.1:47821";
      description = "Loopback listen address for the browser bridge HTTP receiver (set \"\" to disable).";
    };

    flowUrl = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      example = "https://labs.google/fx/tools/flow";
      description = "URL opened by `subtrack sync-flow`.";
    };

    browserCmd = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      example = "brave";
      description = "Browser command used for OAuth login and bridge sync (defaults to $BROWSER / xdg-open).";
    };
  };

  mkMergedSettings =
    cfg:
    let
      barSettings =
        optAttr "show_codex" cfg.bar.showCodex
        // optAttr "show_gemini" cfg.bar.showGemini
        // optAttr "show_ring_percent" cfg.bar.showRingPercent
        // optAttr "show_openai_api" cfg.bar.showOpenAIAPI
        // optAttr "show_gcp" cfg.bar.showGCP
        // optAttr "show_colab" cfg.bar.showColab
        // optAttr "show_ai_credits" cfg.bar.showAICredits
        // optAttr "show_claim_alerts" cfg.bar.showClaimAlerts;

      structured =
        optAttr "openai_monthly_grant_usd" cfg.openai.monthlyGrantUSD
        // optAttr "openai_cycle_start_day" cfg.openai.cycleStartDay
        // optAttr "openai_base_url" cfg.openai.baseUrl
        // optAttr "codex_sync_mode" cfg.openai.codexSyncMode
        // optAttr "codex_base_url" cfg.openai.codexBaseUrl
        // optAttr "gcp_billing_mode" cfg.gcp.billingMode
        // optAttr "gcp_bq_table" cfg.gcp.bqTable
        // optAttr "gcp_cycle_start_day" cfg.gcp.cycleStartDay
        // optAttr "gcp_monthly_grant_usd" cfg.gcp.monthlyGrantUSD
        // optAttr "colab_sync_mode" cfg.colab.syncMode
        // optAttr "colab_cycle_start_day" cfg.colab.cycleStartDay
        // optAttr "colab_monthly_grant_ccu" cfg.colab.monthlyGrantCCU
        // optAttr "google_ai_monthly_credits" cfg.googleAI.monthlyCredits
        // optAttr "google_ai_cycle_start_day" cfg.googleAI.cycleStartDay
        // optAttr "google_ai_plan_sync_mode" cfg.googleAI.planSyncMode
        // optAttr "agy_bin" cfg.googleAI.agyBin
        // optAttr "bridge_addr" cfg.browserBridge.addr
        // optAttr "flow_url" cfg.browserBridge.flowUrl
        // optAttr "browser_cmd" cfg.browserBridge.browserCmd
        // optAttr "terminal_cmd" cfg.terminalCmd
        // lib.optionalAttrs (barSettings != { }) { bar = barSettings; }
        // lib.optionalAttrs (cfg.colab.gpuRates != null && cfg.colab.gpuRates != { }) {
          colab_gpu_rates = cfg.colab.gpuRates;
        };
    in
    lib.recursiveUpdate structured cfg.settings;

  mkSecretWarnings =
    mergedSettings:
    lib.optional (
      (mergedSettings.openai_admin_key or "") != ""
    ) "services.subtrack: openai_admin_key in declarative settings is stored world-readable in /nix/store; pass OPENAI_ADMIN_KEY via services.subtrack.environmentFile instead."
    ++ lib.optional (
      (mergedSettings.bridge_token or "") != ""
    ) "services.subtrack: bridge_token in declarative settings is stored world-readable in /nix/store; pass SUBTRACK_BRIDGE_TOKEN via services.subtrack.environmentFile instead.";
}
