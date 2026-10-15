{ pkgs }:
pkgs.runCommand "cargo-build-cache-init-test"
  {
    nativeBuildInputs = [
      pkgs.bash
      pkgs.coreutils
      pkgs.findutils
      (pkgs.lib.getBin pkgs.acl)
      pkgs.gnugrep
    ];
  }
  ''
    bash ${./cargo-build-cache-init-test.sh} ${../cargo-build-cache-init.sh}
    touch "$out"
  ''
