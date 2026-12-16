{ self }:
{
  config,
  lib,
  pkgs,
  ...
}:

let
  cfg = config.services.subtrack;
  pkgSet = self.packages.${pkgs.stdenv.hostPlatform.system};
  tomlFormat = pkgs.formats.toml { };
in
{
  options.services.subtrack = {
    enable = lib.mkEnableOption "AI SubTrack CLI, systemd user daemon, and Noctalia Shell plugin";

    package = lib.mkOption {
      type = lib.types.package;
      default = pkgSet.subtrack;
      description = "The subtrack CLI/TUI package.";
    };

    daemonPackage = lib.mkOption {
      type = lib.types.package;
      default = pkgSet.subtrackd;
      description = "The subtrackd daemon package.";
    };

    noctaliaPlugin = {
      enable = lib.mkOption {
        type = lib.types.bool;
        default = true;
        description = "Install noctalia-subtrack into ~/.local/share/noctalia/plugins/noctalia-subtrack.";
      };

      package = lib.mkOption {
        type = lib.types.package;
        default = pkgSet.noctalia-subtrack;
        description = "The noctalia-subtrack plugin package.";
      };
    };

    browserBridge = {
      enable = lib.mkOption {
        type = lib.types.bool;
        default = true;
        description = "Install the Chromium/Firefox extension and userscript into ~/.local/share/subtrack/bridge.";
      };

      package = lib.mkOption {
        type = lib.types.package;
        default = pkgSet.subtrack-bridge;
        description = "The subtrack-bridge extension and userscript package.";
      };
    };

    interval = lib.mkOption {
      type = lib.types.str;
      default = "15m";
      description = "Polling interval for subtrackd (or systemd timer OnUnitActiveSec).";
    };

    useTimer = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = "Use a systemd user timer + oneshot sync instead of a persistent subtrackd daemon.";
    };

    environmentFile = lib.mkOption {
      type = lib.types.nullOr lib.types.path;
      default = null;
      description = "Optional EnvironmentFile supplying OPENAI_ADMIN_KEY outside the Nix store.";
    };

    settings = lib.mkOption {
      type = tomlFormat.type;
      default = { };
      example = {
        openai_cycle_start_day = 19;
        gcp_billing_mode = "manual";
        terminal_cmd = "foot -e subtrack -w";
        colab_gpu_rates = {
          t4 = 1.9;
          l4 = 4.8;
          g4 = 6.5;
          a100 = 14.0;
        };
      };
      description = "Configuration written to ~/.config/subtrack/config.toml (omit secrets; use environmentFile).";
    };
  };

  config = lib.mkIf cfg.enable {
    home.packages = [
      cfg.package
      cfg.daemonPackage
    ];

    xdg.configFile."subtrack/config.toml" = lib.mkIf (cfg.settings != { }) {
      source = tomlFormat.generate "subtrack-config.toml" cfg.settings;
    };

    xdg.dataFile."noctalia/plugins/noctalia-subtrack" = lib.mkIf cfg.noctaliaPlugin.enable {
      source = "${cfg.noctaliaPlugin.package}/share/noctalia/plugins/noctalia-subtrack";
      recursive = true;
    };

    # Do NOT set `recursive = true`: Chromium rejects unpacked content scripts whose
    # symlinks resolve outside the extension directory (e.g. into /nix/store).
    xdg.dataFile."subtrack/bridge" = lib.mkIf cfg.browserBridge.enable {
      source = "${cfg.browserBridge.package}/share/subtrack-bridge";
      force = true;
    };

    systemd.user.services.subtrackd = lib.mkIf (!cfg.useTimer) {
      Unit = {
        Description = "AI SubTrack Credit Ledger Poller Daemon";
        After = [ "network-online.target" ];
        Wants = [ "network-online.target" ];
      };
      Service = {
        Type = "simple";
        ExecStart = "${lib.getExe cfg.daemonPackage} --interval ${cfg.interval}";
        Restart = "on-failure";
        RestartSec = "30s";
        NoNewPrivileges = true;
        PrivateTmp = true;
      }
      // lib.optionalAttrs (cfg.environmentFile != null) {
        EnvironmentFile = toString cfg.environmentFile;
      };
      Install = {
        WantedBy = [ "default.target" ];
      };
    };

    systemd.user.services.subtrackd-sync = lib.mkIf cfg.useTimer {
      Unit = {
        Description = "AI SubTrack One-Shot Sync";
        After = [ "network-online.target" ];
        Wants = [ "network-online.target" ];
      };
      Service = {
        Type = "oneshot";
        ExecStart = "${lib.getExe cfg.daemonPackage} --once";
        NoNewPrivileges = true;
        PrivateTmp = true;
      }
      // lib.optionalAttrs (cfg.environmentFile != null) {
        EnvironmentFile = toString cfg.environmentFile;
      };
    };

    systemd.user.timers.subtrackd = lib.mkIf cfg.useTimer {
      Unit = {
        Description = "Run AI SubTrack periodic sync";
      };
      Timer = {
        OnBootSec = "1m";
        OnUnitActiveSec = cfg.interval;
        Persistent = true;
        Unit = "subtrackd-sync.service";
      };
      Install = {
        WantedBy = [ "timers.target" ];
      };
    };
  };
}
