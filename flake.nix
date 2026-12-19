{
  description = "ai-subtrack — AI subscription credit ledger daemon/CLI/TUI + Noctalia Shell API v3 plugin";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixpkgs-unstable";
  };

  outputs =
    { self, nixpkgs }:
    let
      supportedSystems = [
        "x86_64-linux"
        "aarch64-linux"
      ];

      forAllSystems =
        f:
        nixpkgs.lib.genAttrs supportedSystems (
          system:
          let
            pkgs = import nixpkgs { inherit system; };
          in
          f { inherit pkgs system; }
        );

      mkSubtrackSrc =
        lib:
        lib.fileset.toSource {
          root = ./.;
          fileset = lib.fileset.unions [
            ./go.mod
            ./pkgs/subtrack
          ];
        };

      mkPackages =
        pkgs:
        let
          lib = pkgs.lib;
          src = mkSubtrackSrc lib;

          subtrack = pkgs.buildGoModule {
            pname = "subtrack";
            version = "1.0.0";
            inherit src;
            vendorHash = null;
            subPackages = [ "pkgs/subtrack/cmd/subtrack" ];
            env.CGO_ENABLED = "0";
            ldflags = [
              "-s"
              "-w"
            ];
            checkPhase = ''
              runHook preCheck
              go vet ./pkgs/subtrack/...
              go test -v -count=1 ./pkgs/subtrack/...
              runHook postCheck
            '';
            meta = with lib; {
              description = "CLI & watch TUI for tracking ChatGPT Pro and Google AI Ultra subscription credits";
              license = licenses.mit;
              mainProgram = "subtrack";
              platforms = platforms.linux;
            };
          };

          subtrackd = pkgs.buildGoModule {
            pname = "subtrackd";
            version = "1.0.0";
            inherit src;
            vendorHash = null;
            subPackages = [ "pkgs/subtrack/cmd/subtrackd" ];
            env.CGO_ENABLED = "0";
            ldflags = [
              "-s"
              "-w"
            ];
            doCheck = false; # Full test suite runs in the subtrack package checkPhase.
            postInstall = ''
              install -Dm644 pkgs/subtrack/systemd/subtrackd.service \
                "$out/share/systemd/user/subtrackd.service"
              install -Dm644 pkgs/subtrack/systemd/subtrackd.timer \
                "$out/share/systemd/user/subtrackd.timer"
              install -Dm644 pkgs/subtrack/systemd/subtrackd-sync.service \
                "$out/share/systemd/user/subtrackd-sync.service"
              substituteInPlace \
                "$out/share/systemd/user/subtrackd.service" \
                "$out/share/systemd/user/subtrackd-sync.service" \
                --replace-fail "%h/.nix-profile/bin/subtrackd" "$out/bin/subtrackd"
            '';
            meta = with lib; {
              description = "Background polling daemon for ai-subtrack";
              license = licenses.mit;
              mainProgram = "subtrackd";
              platforms = platforms.linux;
            };
          };

          noctalia-subtrack = pkgs.stdenvNoCC.mkDerivation {
            pname = "noctalia-subtrack";
            version = "1.0.0";
            src = ./pkgs/noctalia-subtrack;
            dontBuild = true;
            installPhase = ''
              runHook preInstall
              mkdir -p "$out/share/noctalia/plugins/noctalia-subtrack"
              cp -r ./* "$out/share/noctalia/plugins/noctalia-subtrack/"
              ln -s "$out/share/noctalia/plugins/noctalia-subtrack" "$out/noctalia-subtrack"
              runHook postInstall
            '';
            meta = with lib; {
              description = "Noctalia Shell API v3 bar widget and popout panel for ai-subtrack";
              license = licenses.mit;
              platforms = platforms.linux;
            };
          };

          subtrack-bridge = pkgs.stdenvNoCC.mkDerivation {
            pname = "subtrack-bridge";
            version = "1.0.0";
            src = ./pkgs/subtrack-bridge;
            nativeBuildInputs = [ pkgs.zip ];
            dontBuild = true;
            installPhase = ''
              runHook preInstall
              mkdir -p "$out/share/subtrack-bridge/chromium" "$out/share/subtrack-bridge/firefox"
              install -Dm644 subtrack-bridge.user.js "$out/share/subtrack-bridge/subtrack-bridge.user.js"
              install -Dm644 README.md "$out/share/subtrack-bridge/README.md"
              cp extension/manifest.json extension/inject.js extension/content.js extension/background.js \
                "$out/share/subtrack-bridge/chromium/"
              cp extension/inject.js extension/content.js extension/background.js \
                "$out/share/subtrack-bridge/firefox/"
              cp extension/manifest.firefox.json "$out/share/subtrack-bridge/firefox/manifest.json"
              (cd "$out/share/subtrack-bridge/chromium" && zip -q -r -X "$out/share/subtrack-bridge/subtrack-bridge-chromium.zip" .)
              (cd "$out/share/subtrack-bridge/firefox" && zip -q -r -X "$out/share/subtrack-bridge/subtrack-bridge-firefox.xpi" .)
              runHook postInstall
            '';
            meta = with lib; {
              description = "Cross-browser WebExtension (Chromium/Firefox) and Userscript bridge for ai-subtrack";
              license = licenses.mit;
              platforms = platforms.linux;
            };
          };

          default = pkgs.symlinkJoin {
            name = "ai-subtrack-1.0.0";
            paths = [
              subtrack
              subtrackd
              noctalia-subtrack
              subtrack-bridge
            ];
            meta.mainProgram = "subtrack";
          };
        in
        {
          inherit
            default
            subtrack
            subtrackd
            noctalia-subtrack
            subtrack-bridge
            ;
        };
    in
    {
      packages = forAllSystems ({ pkgs, ... }: mkPackages pkgs);

      apps = forAllSystems (
        { pkgs, system }:
        let
          packages = mkPackages pkgs;
        in
        import ./nix/apps {
          inherit pkgs packages;
        }
      );

      devShells = forAllSystems (
        { pkgs, ... }:
        {
          default = import ./nix/shells/devshell.nix { inherit pkgs; };
        }
      );

      checks = forAllSystems (
        { pkgs, ... }:
        let
          packages = mkPackages pkgs;
        in
        {
          subtrack = packages.subtrack;
          subtrackd = packages.subtrackd;
          noctalia-subtrack = packages.noctalia-subtrack;
          subtrack-bridge = packages.subtrack-bridge;

          noctalia-luau-parse = pkgs.runCommand "noctalia-luau-parse" {
            nativeBuildInputs = [ pkgs.luau ];
          } ''
            luau-compile --binary ${./pkgs/noctalia-subtrack/widget.luau} > /dev/null
            luau-compile --binary ${./pkgs/noctalia-subtrack/panel.luau} > /dev/null
            luau-compile --binary ${./pkgs/noctalia-subtrack/log.luau} > /dev/null
            luau-compile --binary ${./pkgs/noctalia-subtrack/settings.luau} > /dev/null
            touch "$out"
          '';

          declarative-config-check =
            let
              common = import ./nix/modules/common.nix {
                inherit pkgs;
                lib = pkgs.lib;
              };
              evalConfigured = pkgs.lib.evalModules {
                modules = [
                  {
                    options.services.subtrack =
                      common.mkTrackerOptions
                      // {
                        browserBridge = common.mkBrowserBridgeConfigOptions;
                      };
                  }
                  {
                    services.subtrack = {
                      openai = {
                        monthlyGrantUSD = 200;
                        cycleStartDay = 19;
                        codexSyncMode = "auto";
                      };
                      gcp = {
                        billingMode = "bigquery";
                        bqTable = "";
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
                        monthlyCredits = 25000;
                        cycleStartDay = 11;
                        planSyncMode = "auto";
                      };
                      browserBridge = {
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
                    };
                  }
                ];
              };
              evalDefault = pkgs.lib.evalModules {
                modules = [
                  {
                    options.services.subtrack =
                      common.mkTrackerOptions
                      // {
                        browserBridge = common.mkBrowserBridgeConfigOptions;
                      };
                  }
                ];
              };
              mergedConfigured = common.mkMergedSettings evalConfigured.config.services.subtrack;
              mergedDefault = common.mkMergedSettings evalDefault.config.services.subtrack;
              generatedToml = common.tomlFormat.generate "subtrack-declarative-check.toml" mergedConfigured;
            in
            assert mergedDefault == { };
            pkgs.runCommand "subtrack-declarative-config-check" {
              nativeBuildInputs = [
                packages.subtrack
                pkgs.jq
              ];
            } ''
              tmpdir="$(mktemp -d)"
              subtrack --config ${generatedToml} --state-dir "$tmpdir" --json > "$tmpdir/out.json"
              jq -e '
                .pools.openai_api.total == 200 and
                .pools.gcp_credits.total == 40 and
                .pools.colab_ccu.total == 2000 and
                .pools.google_ai_credits.total == 25000
              ' "$tmpdir/out.json" > /dev/null
              grep -q '^show_codex = true$' ${generatedToml}
              grep -q '^show_ring_percent = false$' ${generatedToml}
              touch "$out"
            '';
        }
      );

      nixosModules = {
        default = import ./nix/modules/nixos.nix { inherit self; };
        subtrack = import ./nix/modules/nixos.nix { inherit self; };
      };

      homeManagerModules = {
        default = import ./nix/modules/home-manager.nix { inherit self; };
        subtrack = import ./nix/modules/home-manager.nix { inherit self; };
      };
    };
}
