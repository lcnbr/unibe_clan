{ pkgs }:
pkgs.runCommand "amp-runner-launcher-tests" {
  nativeBuildInputs = [ pkgs.bash pkgs.coreutils pkgs.jq pkgs.util-linux pkgs.gnugrep ];
} ''
  bash ${./amp-runner-launcher-test.sh} ${../amp-runner-launcher.sh}
  touch "$out"
''
