{
  config,
  lib,
  pkgs,
  ...
}:
let
  userData = import config.unibe.userListFile;
  accounts = pkgs.writeText "cargo-cache-prune-accounts.json" (
    builtins.toJSON (map (user: { inherit (user) name uid; }) userData.users)
  );
in
{
  assertions = [
    {
      assertion = config.networking.hostName == "itphlies";
      message = "The scheduled Cargo cache pruning policy is specific to itphlies.";
    }
  ];

  systemd.services.cargo-cache-prune = {
    description = "Prune inactive Cargo intermediates older than 24 hours";
    after = [ "cargo-build-cache.service" ];
    requires = [ "cargo-build-cache.service" ];
    # Do not run as part of every rebuild. The timer owns the schedule;
    # an already-running prune must finish under its original native locks.
    restartIfChanged = false;
    stopIfChanged = false;
    serviceConfig = {
      Type = "oneshot";
      ExecStart = "${lib.getExe pkgs.python3} ${./cargo-cache-prune.py} --accounts ${accounts} --older-than-hours 24 --apply --report /var/lib/cargo-cache-prune/last-run.json";
      StateDirectory = "cargo-cache-prune";
      StateDirectoryMode = "0700";
      WorkingDirectory = "/var/lib/cargo-cache-prune";
      UMask = "0077";
      Nice = 19;
      IOSchedulingClass = "idle";
      CPUWeight = 1;
      IOWeight = 1;
      CPUQuota = "100%";
      MemoryMax = "512M";
      # A catch-up pass after a backlog deletes millions of files at idle I/O
      # priority; stay just under the daily timer period instead of cutting it
      # off. The timer never starts a second run while one is active.
      TimeoutStartSec = "23h";
      KillMode = "control-group";
      OOMPolicy = "stop";
      NoNewPrivileges = true;
      ProtectSystem = "strict";
      ProtectHome = "read-only";
      ReadWritePaths = [ "/common/build-cache" ];
      PrivateTmp = true;
      PrivateDevices = true;
      ProtectKernelTunables = true;
      ProtectKernelModules = true;
      ProtectControlGroups = true;
      RestrictNamespaces = true;
      RestrictAddressFamilies = [ "AF_UNIX" ];
      StandardOutput = "journal";
      StandardError = "journal";
      SyslogIdentifier = "cargo-cache-prune";
    };
  };

  systemd.timers.cargo-cache-prune = {
    description = "Daily off-hours pruning of inactive Cargo intermediates";
    wantedBy = [ "timers.target" ];
    timerConfig = {
      OnCalendar = "*-*-* 03:30:00 Europe/Zurich";
      RandomizedDelaySec = "15m";
      FixedRandomDelay = true;
      AccuracySec = "1s";
      Persistent = true;
      Unit = "cargo-cache-prune.service";
    };
  };
}
