{
  config,
  lib,
  pkgs,
  ...
}:
let
  cfg = config.unibe.cargoBuildCache;
  cacheRoot = "/common/build-cache";
  accountCache = "${cacheRoot}/${config.home.username}";
  defaultDirectory = "${accountCache}/{workspace-path-hash}";
in
{
  options.unibe.cargoBuildCache = {
    enable = lib.mkOption {
      type = lib.types.bool;
      default = true;
      description = "Use itphlies' non-snapshotted per-checkout Cargo intermediates.";
    };
    buildDirectory = lib.mkOption {
      type = lib.types.str;
      default = defaultDirectory;
      description = "Cargo build.build-dir template; final target output is unchanged.";
    };
  };

  config = lib.mkIf cfg.enable {
    # This companion lives inside each standalone flake, never in a project.
    # Cargo >= 1.91 expands the workspace manifest path hash itself. Render this
    # single setting directly: old personal pins' TOML formatters can otherwise
    # pull in entire compiler bootstraps. No Cargo, Rustup, formatter or compiler
    # package is added, and Cargo's final target outputs stay where they are.
    home.file.".cargo/config.toml".text = ''
      [build]
      build-dir = ${builtins.toJSON cfg.buildDirectory}
    '';

    home.activation.checkCargoBuildCache = lib.mkIf (cfg.buildDirectory == defaultDirectory) (
      lib.hm.dag.entryBefore [ "writeBoundary" ] ''
        if [[ ! -v DRY_RUN ]]; then
          if [[ "$(${pkgs.util-linux}/bin/findmnt --noheadings --raw --mountpoint ${cacheRoot} --output SOURCE)" \
            != zroot/local/common/build-cache ]]; then
            echo "Cargo cache dataset is not mounted at ${cacheRoot}; refusing activation" >&2
            exit 1
          fi
          if [[ -L ${accountCache} || ! -d ${accountCache} || ! -O ${accountCache} \
            || "$(${pkgs.coreutils}/bin/stat -c %a -- ${accountCache})" != 700 ]]; then
            echo "Cargo cache directory must be private and owned by ${config.home.username}" >&2
            exit 1
          fi
        fi
      ''
    );
  };
}
