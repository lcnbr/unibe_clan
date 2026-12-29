{ pkgs }:
let
  inherit (pkgs) lib;
  evaluated = lib.evalModules {
    specialArgs = { inherit pkgs; };
    modules = [
      ../cargo-cache-pruning.nix
      ({ lib, ... }: {
        options = {
          unibe.userListFile = lib.mkOption {
            type = lib.types.path;
            default = ../../user-lists/itphlies.nix;
          };
          networking.hostName = lib.mkOption {
            type = lib.types.str;
            default = "itphlies";
          };
          assertions = lib.mkOption {
            type = lib.types.listOf lib.types.attrs;
            default = [ ];
          };
          systemd.services = lib.mkOption {
            type = lib.types.attrs;
            default = { };
          };
          systemd.timers = lib.mkOption {
            type = lib.types.attrs;
            default = { };
          };
        };
      })
    ];
  };
  service = evaluated.config.systemd.services.cargo-cache-prune;
  timer = evaluated.config.systemd.timers.cargo-cache-prune;
  settings = service.serviceConfig;
  checks = [
    {
      name = "daily explicit Zurich schedule with bounded jitter and catchup";
      assertion =
        timer.timerConfig.OnCalendar == "*-*-* 03:30:00 Europe/Zurich"
        && timer.timerConfig.RandomizedDelaySec == "15m"
        && timer.timerConfig.Persistent;
    }
    {
      name = "only timer starts pruning, not every activation";
      assertion =
        !(service ? wantedBy)
        && !service.restartIfChanged
        && !service.stopIfChanged
        && timer.wantedBy == [ "timers.target" ];
    }
    {
      name = "24-hour applying command uses explicit account inventory";
      assertion =
        lib.hasInfix "--older-than-hours 24 --apply" settings.ExecStart
        && lib.hasInfix "--accounts /nix/store/" settings.ExecStart;
    }
    {
      name = "dataset preparation must finish before pruning";
      assertion =
        service.after == [ "cargo-build-cache.service" ]
        && service.requires == [ "cargo-build-cache.service" ];
    }
    {
      name = "writes limited to dedicated cache and private reports";
      assertion =
        settings.ProtectSystem == "strict"
        && settings.ProtectHome == "read-only"
        && settings.ReadWritePaths == [ "/common/build-cache" ]
        && settings.StateDirectory == "cargo-cache-prune"
        && settings.StateDirectoryMode == "0700";
    }
    {
      name = "low-priority bounded resource use";
      assertion =
        settings.Nice == 19
        && settings.IOSchedulingClass == "idle"
        && settings.CPUQuota == "100%"
        && settings.MemoryMax == "512M"
        && settings.CPUWeight == 1
        && settings.IOWeight == 1;
    }
    {
      name = "worker fork and native Unix lock IPC remain possible";
      assertion =
        settings.RestrictAddressFamilies == [ "AF_UNIX" ]
        && settings.KillMode == "control-group"
        && settings.NoNewPrivileges;
    }
  ];
  failures = builtins.filter (check: !check.assertion) checks;
in
assert lib.assertMsg (failures == [ ]) (lib.concatMapStringsSep "; " (check: check.name) failures);
pkgs.runCommand "cargo-cache-pruning-module-test" { } ''
  printf '%s\n' ${lib.escapeShellArg (builtins.toJSON (map (check: check.name) checks))} > "$out"
''
