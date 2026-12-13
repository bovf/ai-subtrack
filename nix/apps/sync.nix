{ pkgs, subtrack }:

let
  script = pkgs.writeShellApplication {
    name = "subtrack-sync";
    runtimeInputs = [ subtrack ];
    text = ''
      exec subtrack sync "$@"
    '';
  };
in
{
  type = "app";
  program = "${script}/bin/subtrack-sync";
  meta.description = "Run one immediate subtrack sync cycle and update state.json";
}
