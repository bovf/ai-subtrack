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
  common = import ./common.nix { inherit lib pkgs; };
  mergedSettings = common.mkMergedSettings cfg;
  configFile =
    if mergedSettings != { } then
      common.tomlFormat.generate "subtrack-config.toml" mergedSettings
    else
      null;
in
{
  options.services.subtrack =
    {
      enable = lib.mkEnableOption "AI SubTrack background poller daemon (subtrackd) and CLI";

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
          description = "Install the noctalia-subtrack plugin package in systemPackages.";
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
          description = "Install the subtrack-bridge browser extension package in systemPackages.";
        };

        package = lib.mkOption {
          type = lib.types.package;
          default = pkgSet.subtrack-bridge;
          description = "The subtrack-bridge extension and userscript package.";
        };
      }
      // common.mkBrowserBridgeConfigOptions;

      interval = lib.mkOption {
        type = lib.types.str;
        default = "15m";
        description = "Polling interval passed to subtrackd (or systemd timer OnUnitActiveSec).";
      };

      useTimer = lib.mkOption {
        type = lib.types.bool;
        default = false;
        description = "Use a systemd user timer + oneshot sync instead of a persistent subtrackd daemon.";
      };

      environmentFile = lib.mkOption {
        type = lib.types.nullOr (lib.types.either lib.types.path lib.types.str);
        default = null;
        description = "Optional systemd EnvironmentFile (e.g. from sops-nix or agenix) supplying OPENAI_ADMIN_KEY.";
      };
    }
    // common.mkTrackerOptions;

  config = lib.mkIf cfg.enable {
    warnings = common.mkSecretWarnings mergedSettings;

    environment.systemPackages =
      [
        cfg.package
        cfg.daemonPackage
      ]
      ++ lib.optional cfg.noctaliaPlugin.enable cfg.noctaliaPlugin.package
      ++ lib.optional cfg.browserBridge.enable cfg.browserBridge.package;

    environment.etc."subtrack/config.toml" = lib.mkIf (configFile != null) {
      source = configFile;
    };

    systemd.user.services.subtrackd = lib.mkIf (!cfg.useTimer) {
      description = "AI SubTrack Credit Ledger Poller Daemon";
      after = [ "network-online.target" ];
      wants = [ "network-online.target" ];
      wantedBy = [ "default.target" ];
      restartTriggers = lib.optional (configFile != null) configFile;
      serviceConfig = {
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
    };

    systemd.user.services.subtrackd-sync = lib.mkIf cfg.useTimer {
      description = "AI SubTrack One-Shot Sync";
      after = [ "network-online.target" ];
      wants = [ "network-online.target" ];
      serviceConfig = {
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
      description = "Run AI SubTrack periodic sync";
      wantedBy = [ "timers.target" ];
      timerConfig = {
        OnBootSec = "1m";
        OnUnitActiveSec = cfg.interval;
        Persistent = true;
        Unit = "subtrackd-sync.service";
      };
    };
  };
}
