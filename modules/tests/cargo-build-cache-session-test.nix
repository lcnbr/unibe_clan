{ pkgs }:
let
  inherit (pkgs) lib;
  render =
    id:
    pkgs.writeText "cargo-build-cache-session.sh" (
      lib.replaceStrings [ "@cacheRoot@" "@id@" ] [ "/common/build-cache" id ] (
        builtins.readFile ../cargo-build-cache-session.sh
      )
    );
  guard = render "${pkgs.coreutils}/bin/id";
  failingGuard = render "${pkgs.coreutils}/bin/false";
in
pkgs.runCommand "cargo-build-cache-session-test" { nativeBuildInputs = [ pkgs.bash ]; } ''
  set -euo pipefail
  template='{workspace-path-hash}'
  me=$(${pkgs.coreutils}/bin/id -un)

  # run GUARD [VALUE]: source the guard with only CARGO_BUILD_BUILD_DIR set.
  run() {
    if [ "$#" -gt 1 ]; then
      env -i CARGO_BUILD_BUILD_DIR="$2" ${pkgs.bash}/bin/bash -c '. "$1"; printf %s "''${CARGO_BUILD_BUILD_DIR-<unset>}"' _ "$1"
    else
      env -i ${pkgs.bash}/bin/bash -c '. "$1"; printf %s "''${CARGO_BUILD_BUILD_DIR-<unset>}"' _ "$1"
    fi
  }
  expect() {
    [ "$1" = "$2" ] || { echo "expected '$2', got '$1'" >&2; exit 1; }
  }

  # A normal per-account value and explicit overrides are left alone.
  expect "$(run ${guard} "/common/build-cache/alice/$template")" "/common/build-cache/alice/$template"
  expect "$(run ${guard} /tmp/explicit)" /tmp/explicit
  expect "$(run ${guard})" "<unset>"
  # An export made while USER was empty is repaired from the account name.
  expect "$(run ${guard} "/common/build-cache//$template")" "/common/build-cache/$me/$template"
  # Without a resolvable account name, fall back to ~/.cargo/config.toml.
  expect "$(run ${failingGuard} "/common/build-cache//$template")" "<unset>"
  touch "$out"
''
