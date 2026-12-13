{ pkgs }:

let
  subtrackPrompt = pkgs.writeShellScriptBin "subtrack-prompt" ''
    go_ver="$(go version 2>/dev/null | awk '{print $3}')"
    branch="$(git symbolic-ref --short HEAD 2>/dev/null || git rev-parse --short HEAD 2>/dev/null || echo 'no-git')"
    state_file="''${SUBTRACK_STATE_DIR:-''${XDG_STATE_HOME:-$HOME/.local/state}/subtrack}/state.json"

    if [ -r "$state_file" ] && command -v jq >/dev/null 2>&1; then
      oai_status="$(jq -r '.pools.openai_api.status // "?"' "$state_file" 2>/dev/null)"
      alerts_n="$(jq -r '(.alerts // []) | length' "$state_file" 2>/dev/null)"
      if [ "''${alerts_n:-0}" -gt 0 ] 2>/dev/null; then
        state_tag="alerts:''${alerts_n}"
      else
        state_tag="oai:''${oai_status}"
      fi
    elif [ -r "$state_file" ]; then
      state_tag="state:ok"
    else
      state_tag="state:init"
    fi

    printf '[subtrack-dev] (%s · %s · %s)' "''${go_ver:-go}" "$branch" "$state_tag"
  '';
in
pkgs.mkShell {
  name = "ai-subtrack-dev";

  packages = with pkgs; [
    # Go toolchain & linters
    go
    gopls
    golangci-lint

    # Build & data tooling
    gnumake
    jq
    sqlite

    # Direnv & Nix integration
    direnv
    nix-direnv

    # Luau tooling for Noctalia Shell plugins
    luau
    luau-lsp

    # Runtime helper for `subtrack -w` [o] billing URL opener
    xdg-utils

    # Devshell prompt helper (usable by bash PS1, zsh, starship, and direnv)
    subtrackPrompt
  ];

  CGO_ENABLED = "0";
  SUBTRACK_DEV_ENV = "[subtrack-dev]";

  shellHook = ''
    if [ -n "''${BASH_VERSION:-}" ]; then
      case $- in
        *i*)
          PS1='\[\e[1;32m\]$(subtrack-prompt)\[\e[0m\] \[\e[1;34m\]\w\[\e[0m\]\$ '
          echo "ai-subtrack devshell ready ($(subtrack-prompt), CGO_ENABLED=0)"
          echo "Targets: make build | make test | make lint | make run-cli | make run-watch | make lint-noctalia"
          ;;
      esac
    fi
  '';
}
