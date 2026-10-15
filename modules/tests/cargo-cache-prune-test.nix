{ pkgs }:
pkgs.runCommand "cargo-cache-prune-test"
  {
    nativeBuildInputs = [ pkgs.python3 ];
  }
  ''
    python3 -B -W error::ResourceWarning ${./test_cargo_cache_prune.py} ${../cargo-cache-prune.py}
    touch "$out"
  ''
