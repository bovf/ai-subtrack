{ pkgs, noctaliaSubtrack }:

let
  script = pkgs.writeShellApplication {
    name = "lint-noctalia";
    text = ''
      if ! command -v noctalia >/dev/null 2>&1; then
        echo "error: 'noctalia' CLI was not found in PATH." >&2
        echo "Install Noctalia Shell v5+ (from its flake or package) and re-run 'nix run .#lint-noctalia'." >&2
        exit 1
      fi

      target=""
      if [ -d "./pkgs/noctalia-subtrack" ] && [ -f "./pkgs/noctalia-subtrack/plugin.toml" ]; then
        target="./pkgs/noctalia-subtrack"
      else
        target="${noctaliaSubtrack}/share/noctalia/plugins/noctalia-subtrack"
      fi

      cd "$target"
      exec noctalia plugins lint .
    '';
  };
in
{
  type = "app";
  program = "${script}/bin/lint-noctalia";
  meta.description = "Lint the Noctalia Shell API v3 plugin with noctalia plugins lint";
}
