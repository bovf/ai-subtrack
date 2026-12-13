{ pkgs, packages }:

let
  syncApp = import ./sync.nix {
    inherit pkgs;
    subtrack = packages.subtrack;
  };
  tuiApp = import ./tui.nix {
    inherit pkgs;
    subtrack = packages.subtrack;
  };
  lintNoctaliaApp = import ./lint-noctalia.nix {
    inherit pkgs;
    noctaliaSubtrack = packages.noctalia-subtrack;
  };
in
{
  default = {
    type = "app";
    program = "${packages.subtrack}/bin/subtrack";
    meta.description = "Run subtrack CLI status table or subcommands";
  };

  sync = syncApp;
  tui = tuiApp;
  lint-noctalia = lintNoctaliaApp;
}
