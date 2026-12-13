{ pkgs, subtrack }:

let
  script = pkgs.writeShellApplication {
    name = "subtrack-tui";
    runtimeInputs = [
      subtrack
      pkgs.xdg-utils
    ];
    text = ''
      exec subtrack -w "$@"
    '';
  };
in
{
  type = "app";
  program = "${script}/bin/subtrack-tui";
  meta.description = "Launch subtrack live-refreshing watch TUI";
}
