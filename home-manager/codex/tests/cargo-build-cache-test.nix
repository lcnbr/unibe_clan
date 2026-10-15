{ pkgs, home-manager }:
let
  inherit (pkgs) lib;
  baseline = home-manager.lib.homeManagerConfiguration {
    inherit pkgs;
    modules = [
      {
        home.username = "cache-fixture";
        home.homeDirectory = "/home/cache-fixture";
        home.stateVersion = "25.05";
      }
    ];
  };
  mkHome = modules: baseline.extendModules { modules = [ ../cargo-build-cache.nix ] ++ modules; };
  home = mkHome [ ];
  overridden = mkHome [ { unibe.cargoBuildCache.buildDirectory = "/another/local/cache"; } ];
  disabled = mkHome [ { unibe.cargoBuildCache.enable = false; } ];
  checks = [
    {
      name = "native workspace path hash isolates intermediate caches";
      assertion =
        home.config.unibe.cargoBuildCache.buildDirectory
        == "/common/build-cache/cache-fixture/{workspace-path-hash}";
    }
    {
      name = "no Cargo compiler or unrelated package is installed";
      assertion =
        !(home.config.programs.cargo.enable)
        &&
          (map (package: package.drvPath) home.config.home.packages)
          == (map (package: package.drvPath) baseline.config.home.packages);
    }
    {
      name = "only the user-level Cargo config is managed";
      assertion =
        lib.subtractLists (builtins.attrNames baseline.config.home.file) (
          builtins.attrNames home.config.home.file
        ) == [ ".cargo/config.toml" ];
    }
    {
      name = "project output paths and user overrides remain untouched";
      assertion =
        !(lib.hasInfix "target-dir" home.config.home.file.".cargo/config.toml".text)
        && overridden.config.unibe.cargoBuildCache.buildDirectory == "/another/local/cache"
        && !(overridden.config.home.activation ? checkCargoBuildCache);
    }
    {
      name = "explicit disable leaves no Cargo config or mount check";
      assertion =
        !(disabled.config.home.file ? ".cargo/config.toml")
        && !(disabled.config.home.activation ? checkCargoBuildCache);
    }
    {
      name = "activation preflights the real dataset and private account directory";
      assertion =
        lib.hasInfix "zroot/local/common/build-cache" home.config.home.activation.checkCargoBuildCache.data
        && lib.hasInfix "writeBoundary" (
          builtins.toJSON home.config.home.activation.checkCargoBuildCache.before
        );
    }
  ];
  failures = builtins.filter (check: !check.assertion) checks;
in
assert lib.assertMsg (failures == [ ]) (lib.concatMapStringsSep "; " (check: check.name) failures);
pkgs.runCommand "cargo-build-cache-home-manager-test" { } ''
  printf '%s\n' ${lib.escapeShellArg (builtins.toJSON (map (check: check.name) checks))} > "$out"
''
