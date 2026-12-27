{
  config,
  lib,
  pkgs,
  ...
}:

let
  inherit (lib)
    concatMap
    escapeShellArgs
    getVersion
    hasPrefix
    length
    mkEnableOption
    mkIf
    mkMerge
    mkOption
    nameValuePair
    types
    unique
    ;

  cfg = config.services.codexUsageDashboard;

  serviceUser = "codex-usage-dashboard";
  ingestGroup = "codex-usage-dashboard";
  activityGroup = "users";
  runtimeDirectory = "codex-usage-dashboard";
  runtimePath = "/run/${runtimeDirectory}";
  stateDirectory = "codex-usage-dashboard";
  historyPath = "/var/lib/${stateDirectory}/account-history.json";
  noticeGroup = "codex-reset-notices";
  noticeStateDirectory = "codex-reset-notices";
  noticeStatePath = "/var/lib/${noticeStateDirectory}";
  noticeCollector = "codex-reset-notice-collector";
  storageIndexLock = "/run/codex-storage-index.lock";
  storageIndexSlice = "codex-storage-index.slice";
  validStorageIndexMaxAge =
    let
      matched = builtins.match "([1-9][0-9]{0,8})(s|m|h)" cfg.storage.indexMaxAge;
      seconds =
        if matched == null then
          0
        else
          lib.toInt (builtins.elemAt matched 0)
          * {
            s = 1;
            m = 60;
            h = 3600;
          }
          .${builtins.elemAt matched 1};
    in
    seconds >= 3600 && seconds <= 86400;
  # Keep this outside the codex-usage-* unit namespace: operational checks
  # count that namespace as the dashboard plus collector fleet.
  homePreparationService = "codex-dashboard-home-preparation";

  dashboardBin = "${cfg.package}/bin/codex-usage-dashboard";
  codexBin = "${cfg.codexPackage}/bin/codex";
  codexPackagePath = builtins.unsafeDiscardStringContext (toString cfg.codexPackage);
  anchorUsers = builtins.attrNames cfg.expectedAnchors;
  codexVersionPattern = "dev|[0-9]{1,6}\\.[0-9]{1,6}\\.[0-9]{1,6}(-[0-9A-Za-z][0-9A-Za-z._-]{0,31})?(\\+[0-9A-Za-z][0-9A-Za-z._-]{0,31})?";
  codexVersionTargetPattern = "(/nix/store/[0123456789abcdfghijklmnpqrsvwxyz]{32}-codex-(${codexVersionPattern}))/bin/(codex|codex-raw|\\.codex-wrapped)";
  validCodexVersion =
    version: builtins.stringLength version <= 64 && builtins.match codexVersionPattern version != null;
  codexVersionTargetMatch = target: builtins.match codexVersionTargetPattern target;
  validCodexVersionTargetPath =
    target:
    let
      matched = codexVersionTargetMatch target;
    in
    matched != null && validCodexVersion (builtins.elemAt matched 1);
  codexVersionTargetMatches =
    targets: target:
    let
      matched = codexVersionTargetMatch target;
    in
    matched != null && builtins.elemAt matched 1 == targets.${target};
  # Attribute names cannot retain Nix string context. Restore an opaque store
  # path context so every administrator-registered historical package remains
  # in the system closure even after its user profile generation is collected.
  # A caller may retain derivation context on the version value when the target
  # is produced in the same pure evaluation (as the module test does).
  configuredCodexVersionTargetDependencies = unique (
    builtins.filter (dependency: dependency != null) (
      map (
        target:
        let
          matched = codexVersionTargetMatch target;
          versionContext = builtins.getContext cfg.codexVersionTargets.${target};
          storeItem = if matched == null then null else builtins.elemAt matched 0;
          dependencyContext =
            if versionContext != { } then
              versionContext
            else
              {
                "${storeItem}" = {
                  path = true;
                };
              };
        in
        if storeItem == null then null else builtins.appendContext storeItem dependencyContext
      ) (builtins.attrNames cfg.codexVersionTargets)
    )
  );
  defaultCodexVersionTargets = builtins.listToAttrs (
    map (executable: nameValuePair "${codexPackagePath}/bin/${executable}" cfg.expectedCodexVersion) [
      "codex"
      "codex-raw"
      ".codex-wrapped"
    ]
  );
  codexVersionTargetSets = [
    cfg.codexVersionTargets
    defaultCodexVersionTargets
  ];
  effectiveCodexVersionTargets = cfg.codexVersionTargets // defaultCodexVersionTargets;
  codexVersionTargetPaths = lib.sort builtins.lessThan (
    builtins.attrNames effectiveCodexVersionTargets
  );

  hookCommand = escapeShellArgs [
    dashboardBin
    "hook-report"
    "--socket"
    cfg.activitySocket
  ];

  managedRequirements = ''
    [features]
    hooks = true

    [hooks]
    managed_dir = ${builtins.toJSON "${cfg.package}/bin"}

    [[hooks.SessionStart]]

    [[hooks.SessionStart.hooks]]
    type = "command"
    command = ${builtins.toJSON hookCommand}
    timeout = 2

    [[hooks.UserPromptSubmit]]

    [[hooks.UserPromptSubmit.hooks]]
    type = "command"
    command = ${builtins.toJSON hookCommand}
    timeout = 2

    [[hooks.PreToolUse]]

    [[hooks.PreToolUse.hooks]]
    type = "command"
    command = ${builtins.toJSON hookCommand}
    timeout = 2

    [[hooks.PostToolUse]]

    [[hooks.PostToolUse.hooks]]
    type = "command"
    command = ${builtins.toJSON hookCommand}
    timeout = 2

    [[hooks.Stop]]

    [[hooks.Stop.hooks]]
    type = "command"
    command = ${builtins.toJSON hookCommand}
    timeout = 2

    [[hooks.SubagentStop]]

    [[hooks.SubagentStop.hooks]]
    type = "command"
    command = ${builtins.toJSON hookCommand}
    timeout = 2

    [[hooks.SessionEnd]]

    [[hooks.SessionEnd.hooks]]
    type = "command"
    command = ${builtins.toJSON hookCommand}
    timeout = 2
  '';

  userExists = user: builtins.hasAttr user config.users.users;
  userHome = user: config.users.users.${user}.home;
  userGroup = user: config.users.users.${user}.group;
  codexHome = user: "${userHome user}/.codex";
  noticeUserHome = if userExists cfg.notices.user then userHome cfg.notices.user else "/nonexistent";
  noticeCodexHome = "${noticeUserHome}/.codex";
  storageUsers = builtins.filter (
    user: userExists user && config.users.users.${user}.isNormalUser
  ) cfg.users;

  serverCommand = escapeShellArgs (
    [
      dashboardBin
      "serve"
      "--listen"
      cfg.listen
    ]
    ++ concatMap (host: [
      "--allowed-host"
      host
    ]) cfg.allowedHosts
    ++ [
      "--socket"
      cfg.socket
      "--storage-socket"
      cfg.storage.socket
      "--filesystem-quota-socket"
      cfg.storage.zfs.socket
      "--activity-socket"
      cfg.activitySocket
      "--activity-socket-group"
      activityGroup
      "--activity-lease"
      cfg.activityLease
      "--stale-after"
      "90s"
      "--history-file"
      historyPath
      "--history-retention"
      "8784h"
      "--notices-file"
      (if cfg.notices.enable then "${noticeStatePath}/notices.json" else "")
    ]
    ++ concatMap (user: [
      "--anchor"
      "${user}=${cfg.expectedAnchors.${user}}"
    ]) anchorUsers
    ++ concatMap (user: [
      "--user"
      user
    ]) cfg.users
    ++ lib.optionals cfg.storage.common.enable [
      "--common-storage-user"
      serviceUser
    ]
    ++ lib.optionals cfg.cleanup.enable [
      "--cleanup-socket-dir"
      "/run/codex-safe-cleanup"
    ]
  );

  collectorCommand =
    user:
    escapeShellArgs (
      [
        dashboardBin
        "collector"
        "--username"
        user
        "--codex-bin"
        codexBin
        "--socket"
        cfg.socket
        "--auth-file"
        "${codexHome user}/auth.json"
      ]
      ++ concatMap (target: [
        "--codex-version-target"
        "${target}=${effectiveCodexVersionTargets.${target}}"
      ]) codexVersionTargetPaths
      ++ [
        "--poll-interval"
        "30s"
        "--recycle-interval"
        "5m"
        "--stat-interval"
        "5s"
      ]
    );

  prepareHomeCommand =
    user:
    escapeShellArgs [
      "${config.systemd.package}/bin/systemd-tmpfiles"
      "--create"
      "--prefix=${codexHome user}"
    ];

  storageCollectorCommand =
    user:
    escapeShellArgs [
      dashboardBin
      "storage-collector"
      "--username"
      user
      "--socket"
      cfg.storage.socket
      "--home-path"
      (userHome user)
      "--shared-path"
      "/shared/${user}"
      "--duc-bin"
      "${cfg.storage.ducPackage}/bin/duc"
      "--database-dir"
      "/var/lib/codex-storage-${user}"
      "--index-lock"
      storageIndexLock
      "--index-max-age"
      cfg.storage.indexMaxAge
      "--scan-timeout"
      "1h"
    ];

  filesystemQuotaCollectorCommand = escapeShellArgs (
    [
      dashboardBin
      "filesystem-quota-collector"
      "--socket"
      cfg.storage.zfs.socket
      "--zfs-bin"
      "${pkgs.zfs}/bin/zfs"
      "--home-dataset-prefix"
      cfg.storage.zfs.homeDatasetPrefix
      "--shared-dataset"
      cfg.storage.zfs.sharedDataset
    ]
    ++ lib.optionals cfg.storage.common.enable [
      "--common-dataset"
      cfg.storage.common.dataset
    ]
    ++ concatMap (user: [
      "--user"
      "${user}=${toString config.users.users.${user}.uid}"
    ]) storageUsers
  );

  # Bound idle OS threads on many-core hosts. Go sizes GOMAXPROCS from the
  # host CPU count, and this package's go.mod (go 1.23) keeps Go's
  # cgroup-aware GOMAXPROCS disabled, so CPUQuota does not bound it: an idle
  # collector otherwise accumulates over 100 threads on a 384-CPU host.
  # These Go workers are I/O-bound; the hub serves concurrent HTTP and SSE
  # clients and gets more headroom.
  goWorkerEnvironment.GOMAXPROCS = "2";
  goHubEnvironment.GOMAXPROCS = "4";
  # The collector's `codex app-server --stdio` child inherits the collector
  # environment. Tokio otherwise starts one worker per host CPU (about 390
  # threads on a 384-CPU host); this caps it without throttling CPU time.
  codexAppServerEnvironment.TOKIO_WORKER_THREADS = "2";
  # The reset notice worker launches Codex with an explicit allowlisted
  # environment, so bound its Tokio pools through the cgroup instead: Rust's
  # available_parallelism (and so Tokio's default pool) follows cpu.max.
  codexCgroupCPUQuota = "200%";

  commonHardening = {
    CapabilityBoundingSet = "";
    DevicePolicy = "closed";
    LockPersonality = true;
    NoNewPrivileges = true;
    PrivateDevices = true;
    PrivateTmp = true;
    ProtectClock = true;
    ProtectControlGroups = true;
    ProtectHostname = true;
    ProtectKernelLogs = true;
    ProtectKernelModules = true;
    ProtectKernelTunables = true;
    ProtectSystem = "strict";
    RemoveIPC = true;
    RestrictNamespaces = true;
    RestrictRealtime = true;
    RestrictSUIDSGID = true;
    SystemCallArchitectures = "native";
  };

  collectorService =
    user:
    nameValuePair "codex-usage-collector-${user}" {
      description = "Codex account usage collector for ${user}";
      wantedBy = [ "multi-user.target" ];
      wants = [ "network-online.target" ];
      after = [
        "network-online.target"
        "codex-usage-dashboard.service"
      ];
      requires = [ "codex-usage-dashboard.service" ];
      partOf = [ "codex-usage-dashboard.service" ];
      startLimitIntervalSec = 0;

      environment = {
        HOME = userHome user;
        CODEX_HOME = codexHome user;
      }
      // goWorkerEnvironment
      // codexAppServerEnvironment;

      serviceConfig = commonHardening // {
        Type = "simple";
        ExecStart = collectorCommand user;
        User = user;
        SupplementaryGroups = [ ingestGroup ];

        Restart = "always";
        RestartSec = "5s";
        UMask = "0077";

        # These are real interactive login UIDs. RemoveIPC would delete IPC
        # objects owned by the user when this collector recycles.
        RemoveIPC = false;

        # Hide every home, then bind only this collector owner's Codex state
        # back into its namespace. Network access is intentionally retained
        # for app-server.
        ProtectHome = "tmpfs";
        BindPaths = [ (codexHome user) ];
        RestrictAddressFamilies = [
          "AF_UNIX"
          "AF_INET"
          "AF_INET6"
        ];
      };
    };

  storageCollectorService =
    user:
    nameValuePair "codex-storage-collector-${user}" {
      description = "Read-only Duc storage index and directory reporter for ${user}";
      after = [
        "codex-usage-dashboard.service"
        "${homePreparationService}.service"
      ];
      requires = [ "codex-usage-dashboard.service" ];
      partOf = [ "codex-usage-dashboard.service" ];
      environment = {
        HOME = userHome user;
      }
      // goWorkerEnvironment;
      serviceConfig = commonHardening // {
        Type = "oneshot";
        ExecStart = storageCollectorCommand user;
        User = user;
        SupplementaryGroups = [ ingestGroup ];
        UMask = "0077";
        RemoveIPC = false;
        StateDirectory = "codex-storage-${user}";
        StateDirectoryMode = "0700";
        # Duc writes only its private index, never source data. It does not
        # launch Codex or read file contents or authentication files.
        ProtectHome = "tmpfs";
        # RestrictSUIDSGID implicitly blocks openat2 even for O_PATH reads.
        # These metadata-only workers cannot write homes, gain privileges or
        # create usable SUID files: retain strict read-only binds and empty caps.
        RestrictSUIDSGID = false;
        BindReadOnlyPaths = [
          (userHome user)
          "-/shared/${user}"
        ];
        RestrictAddressFamilies = [ "AF_UNIX" ];
        IPAddressDeny = "any";
        Nice = 19;
        IOSchedulingClass = "idle";
        Slice = storageIndexSlice;
        CPUQuota = "20%";
        MemoryMax = "512M";
        # Each of the two roots has its own one-hour indexing deadline.
        TimeoutStartSec = "125min";
        TimeoutStopSec = "5s";
        KillMode = "control-group";
      };
    };

  storageCollectorTimer =
    index: user:
    nameValuePair "codex-storage-collector-${user}" {
      description = "Periodically refresh storage metadata for ${user}";
      wantedBy = [ "timers.target" ];
      partOf = [ "codex-usage-dashboard.service" ];
      timerConfig = {
        # Spread retry opportunities; a nonblocking shared flock prevents
        # concurrent indexing and fresh indexes are reused for indexMaxAge.
        OnActiveSec = "${toString (15 + index * 12)}s";
        OnUnitInactiveSec = cfg.storage.interval;
        RandomizedDelaySec = "2min";
        AccuracySec = "30s";
        Unit = "codex-storage-collector-${user}.service";
      };
    };

  cleanupSocket =
    user:
    nameValuePair "codex-safe-cleanup-${user}" {
      description = "On-demand safe uv cache cleanup socket for ${user}";
      wantedBy = [ "sockets.target" ];
      socketConfig = {
        ListenStream = "/run/codex-safe-cleanup/${user}.sock";
        SocketUser = serviceUser;
        SocketGroup = ingestGroup;
        SocketMode = "0600";
        DirectoryMode = "0710";
        Accept = true;
        MaxConnections = 1;
        RemoveOnStop = true;
      };
    };

  cleanupService =
    user:
    nameValuePair "codex-safe-cleanup-${user}@" {
      description = "Safe locked uv cache pruning as ${user}";
      environment = goWorkerEnvironment;
      serviceConfig = commonHardening // {
        Type = "simple";
        User = user;
        ExecStart = escapeShellArgs [
          dashboardBin
          "cleanup-worker"
          "--username"
          user
          "--allowed-user"
          serviceUser
          "--uv-bin"
          "${cfg.cleanup.uvPackage}/bin/uv"
        ];
        StandardInput = "socket";
        StandardOutput = "journal";
        StandardError = "journal";
        UMask = "0077";
        RemoveIPC = false;
        ProtectHome = "tmpfs";
        # Keep symlink entries visible for the worker's O_NOFOLLOW validation.
        # Only its conventional cache subtree may be written, never projects.
        BindReadOnlyPaths = [ (userHome user) ];
        ReadWritePaths = [ "-${userHome user}/.cache/uv" ];
        InaccessiblePaths = [
          "-/common"
          "-/shared"
        ];
        PrivateNetwork = true;
        RestrictAddressFamilies = [ "AF_UNIX" ];
        IPAddressDeny = "any";
        Nice = 19;
        IOSchedulingClass = "idle";
        CPUQuota = "20%";
        MemoryMax = "256M";
        RuntimeMaxSec = "100s";
        TimeoutStopSec = "5s";
        KillMode = "control-group";
      };
    };
in
{
  imports = [ ./public-access.nix ];

  options.services.codexUsageDashboard = {
    enable = mkEnableOption "the local Codex account usage dashboard";

    package = mkOption {
      type = types.package;
      default = pkgs.callPackage ../package.nix { };
      defaultText = lib.literalExpression "pkgs.callPackage ../package.nix { }";
      description = "Package providing the codex-usage-dashboard binary.";
    };

    listen = mkOption {
      type = types.str;
      default = "127.0.0.1:8787";
      description = ''
        Loopback address on which the dashboard HTTP server listens. A
        non-loopback listener is rejected so remote entry points must use a
        local authenticated proxy or Tailscale Serve.
      '';
    };

    allowedHosts = mkOption {
      type = types.listOf types.str;
      default = [ ];
      description = ''
        Exact additional HTTP Host names or IP literals accepted by the
        dashboard. The literal loopback IP from listen is always accepted.
        Entries must omit ports and wildcards; add the machine's complete
        Tailscale DNS name when using Tailscale Serve or Funnel.
      '';
    };

    socket = mkOption {
      type = types.str;
      default = "${runtimePath}/ingest.sock";
      description = "Unix socket used by collectors to submit snapshots.";
    };

    notices = {
      enable = mkEnableOption "optional confirmed Codex reset notices collected with gpt-6-luna";
      user = mkOption {
        type = types.str;
        default = "lcnbr";
        description = ''
          Existing normal user whose authenticated .codex directory supplies
          OAuth to the reset notice worker. No new credentials are generated.
          The CLI may refresh this user's authentication in place.
        '';
      };
    };

    storage = {
      enable = mkOption {
        type = types.bool;
        default = true;
        description = "Collect read-only storage metadata for configured normal-user accounts.";
      };
      socket = mkOption {
        type = types.str;
        default = "${runtimePath}/storage.sock";
        description = "Dedicated peer-authenticated storage metadata ingest socket.";
      };
      ducPackage = mkOption {
        type = types.package;
        default = pkgs.callPackage ./duc-package.nix { };
        defaultText = lib.literalExpression "pkgs.callPackage ./duc-package.nix { }";
        description = "Immutable Duc package, hardened against symlink races and nested mount traversal, used for private per-user metadata indexes.";
      };
      indexMaxAge = mkOption {
        type = types.str;
        default = "6h";
        description = "Maximum age of a successful Duc index before refresh, expressed in integer seconds/minutes/hours between one and 24 hours.";
      };
      interval = mkOption {
        type = types.str;
        default = "15min";
        description = "Retry/report interval; fresh Duc indexes are reused for indexMaxAge and busy indexing is skipped.";
      };
      common = {
        enable = mkEnableOption "read-only shared /common storage monitoring";
        dataset = mkOption {
          type = types.str;
          default = "zroot/local/common";
          description = "Fixed ZFS dataset mounted at /common; quota totals include snapshots and children.";
        };
        interval = mkOption {
          type = types.str;
          default = "30min";
          description = "Common index retry/report interval; fresh indexes are reused for indexMaxAge and ZFS totals refresh separately.";
        };
      };
      zfs = {
        enable = mkEnableOption "authoritative read-only ZFS usage and quota metadata";
        socket = mkOption {
          type = types.str;
          default = "${runtimePath}/filesystem-quota.sock";
          description = "Dedicated root-peer-only filesystem quota ingest socket.";
        };
        homeDatasetPrefix = mkOption {
          type = types.str;
          default = "zroot/local/home";
          description = "ZFS dataset prefix containing the configured per-user home datasets.";
        };
        sharedDataset = mkOption {
          type = types.str;
          default = "zroot/local/shared";
          description = "ZFS dataset providing per-UID accounting for shared storage.";
        };
        interval = mkOption {
          type = types.str;
          default = "1min";
          description = "Refresh interval for inexpensive ZFS metadata queries; this never walks directories.";
        };
      };
    };

    cleanup = {
      enable = mkEnableOption "confirmed on-demand unused uv cache pruning for normal users";
      uvPackage = mkOption {
        type = types.package;
        default = pkgs.uv;
        defaultText = lib.literalExpression "pkgs.uv";
        description = "Administrator-selected immutable uv package used for cache prune, without force or CI flags.";
      };
    };

    activitySocket = mkOption {
      type = types.str;
      default = "${runtimePath}/activity.sock";
      description = ''
        Peer-authenticated Unix socket used by managed Codex hooks to submit
        sanitized chat lifecycle events.
      '';
    };

    activityLease = mkOption {
      type = types.str;
      default = "30m";
      description = ''
        Maximum age of a hook session without an event before its in-memory
        activity record is expired. SessionEnd removes it immediately.
      '';
    };

    users = mkOption {
      type = types.listOf types.str;
      default = [
        "codex"
        "codex-1"
        "codex-2"
        "codex-3"
        "lcnbr"
        "nfink"
        "vhirschi"
        "zeno"
      ];
      description = "Existing local users for which collectors are started.";
    };

    expectedAnchors = mkOption {
      type = types.attrsOf types.str;
      default = { };
      description = ''
        Map of collector usernames to the exact account email expected for
        anchor health checks. Values are used only in memory and public status
        responses; they are never written to history.
      '';
    };

    homePreparationRequires = mkOption {
      type = types.listOf types.str;
      default = [ ];
      description = ''
        Units that must finish before collector-owned Codex directories are
        prepared. Hosts that mount per-user homes dynamically should list the
        responsible mount or dataset-management service here.
      '';
    };

    codexPackage = mkOption {
      type = types.package;
      default = pkgs.codex;
      defaultText = lib.literalExpression "pkgs.codex";
      description = "Pinned Codex CLI package launched by each collector.";
    };

    expectedCodexVersion = mkOption {
      type = types.str;
      default = "0.149.0";
      description = ''
        Codex CLI version whose app-server protocol has been compatibility
        tested. Change this together with codexPackage only after retesting.
      '';
    };

    codexVersionTargets = mkOption {
      type = types.attrsOf types.str;
      default = { };
      description = ''
        Additional exact immutable Nix-store Codex executable paths mapped to
        their CLI versions. These root-owned entries are the only live-process
        targets collectors trust; the configured codexPackage's three possible
        executable names are included automatically.
      '';
    };

    tailscale.enable = mkOption {
      type = types.bool;
      default = true;
      description = ''
        Enable the NixOS Tailscale daemon. This module never authenticates the
        machine and never configures Serve or Funnel.
      '';
    };
  };

  config = mkIf cfg.enable (mkMerge [
    {
      assertions = [
        {
          assertion =
            !cfg.notices.enable
            || (
              userExists cfg.notices.user
              && config.users.users.${cfg.notices.user}.isNormalUser
              && noticeUserHome == "/home/${cfg.notices.user}"
              && cfg.notices.user != serviceUser
            );
          message = "Reset notices require an existing normal OAuth user with a conventional /home/<username> home";
        }
        {
          assertion =
            !cfg.storage.common.enable
            || (cfg.storage.enable && cfg.storage.zfs.enable && cfg.storage.common.interval != "");
          message = "Common monitoring requires storage/ZFS collection and a nonempty interval";
        }
        {
          assertion =
            !cfg.storage.common.enable
            ||
              builtins.match "[A-Za-z0-9_][A-Za-z0-9_.:-]*(/[A-Za-z0-9_][A-Za-z0-9_.:-]*)+" cfg.storage.common.dataset
              != null;
          message = "Common monitoring requires a clean fixed ZFS dataset name";
        }
        {
          assertion =
            !cfg.cleanup.enable
            || (
              cfg.storage.enable
              && builtins.all (
                user: builtins.match "[a-z_][a-z0-9_-]{0,63}" user != null && userHome user == "/home/${user}"
              ) storageUsers
            );
          message = "Safe cleanup requires storage collection and conventional normal-user home paths";
        }
        {
          assertion = cfg.users != [ ];
          message = "services.codexUsageDashboard.users must not be empty";
        }
        {
          assertion = length (unique cfg.users) == length cfg.users;
          message = "services.codexUsageDashboard.users must not contain duplicates";
        }
        {
          assertion = builtins.all userExists cfg.users;
          message = ''
            Every services.codexUsageDashboard.users entry must already be
            declared in users.users
          '';
        }
        {
          assertion = !(builtins.elem serviceUser cfg.users);
          message = "The dashboard service user cannot also be a collector user";
        }
        {
          assertion = hasPrefix "127.0.0.1:" cfg.listen || hasPrefix "[::1]:" cfg.listen;
          message = "services.codexUsageDashboard.listen must be a loopback address";
        }
        {
          assertion = builtins.all (host: host != "") cfg.allowedHosts;
          message = "services.codexUsageDashboard.allowedHosts must not contain empty entries";
        }
        {
          assertion = length (unique cfg.allowedHosts) == length cfg.allowedHosts;
          message = "services.codexUsageDashboard.allowedHosts must not contain duplicates";
        }
        {
          assertion = builtins.dirOf cfg.socket == runtimePath;
          message = "services.codexUsageDashboard.socket must be inside ${runtimePath}";
        }
        {
          assertion = builtins.dirOf cfg.activitySocket == runtimePath;
          message = "services.codexUsageDashboard.activitySocket must be inside ${runtimePath}";
        }
        {
          assertion = cfg.activitySocket != cfg.socket;
          message = "services.codexUsageDashboard.activitySocket and socket must differ";
        }
        {
          assertion = builtins.dirOf cfg.storage.socket == runtimePath;
          message = "services.codexUsageDashboard.storage.socket must be inside ${runtimePath}";
        }
        {
          assertion = cfg.storage.socket != cfg.socket && cfg.storage.socket != cfg.activitySocket;
          message = "services.codexUsageDashboard.storage.socket, activitySocket and socket must differ";
        }
        {
          assertion = !cfg.storage.enable || cfg.storage.interval != "";
          message = "services.codexUsageDashboard.storage.interval must not be empty";
        }
        {
          assertion = !cfg.storage.enable || validStorageIndexMaxAge;
          message = "services.codexUsageDashboard.storage.indexMaxAge must be an integer seconds/minutes/hours duration between one and 24 hours";
        }
        {
          assertion = builtins.dirOf cfg.storage.zfs.socket == runtimePath;
          message = "services.codexUsageDashboard.storage.zfs.socket must be inside ${runtimePath}";
        }
        {
          assertion =
            !(builtins.elem cfg.storage.zfs.socket [
              cfg.socket
              cfg.activitySocket
              cfg.storage.socket
            ]);
          message = "services.codexUsageDashboard.storage.zfs.socket and other ingest sockets must differ";
        }
        {
          assertion = !cfg.storage.zfs.enable || (cfg.storage.enable && storageUsers != [ ]);
          message = "services.codexUsageDashboard.storage.zfs requires storage collection and normal users";
        }
        {
          assertion =
            !cfg.storage.zfs.enable
            || builtins.all (
              user: config.users.users.${user}.uid != null && config.users.users.${user}.uid > 0
            ) storageUsers;
          message = "services.codexUsageDashboard.storage.zfs requires explicit nonzero normal-user UIDs";
        }
        {
          assertion =
            !cfg.storage.zfs.enable
            || length (unique (map (user: config.users.users.${user}.uid) storageUsers)) == length storageUsers;
          message = "services.codexUsageDashboard.storage.zfs requires distinct normal-user UIDs";
        }
        {
          assertion = !cfg.storage.zfs.enable || cfg.storage.zfs.interval != "";
          message = "services.codexUsageDashboard.storage.zfs.interval must not be empty";
        }
        {
          assertion =
            !cfg.storage.zfs.enable
            ||
              builtins.all
                (
                  dataset:
                  builtins.match "[A-Za-z0-9_][A-Za-z0-9_.:-]*(/[A-Za-z0-9_][A-Za-z0-9_.:-]*)+" dataset != null
                )
                [
                  cfg.storage.zfs.homeDatasetPrefix
                  cfg.storage.zfs.sharedDataset
                ];
          message = "services.codexUsageDashboard.storage.zfs requires clean pool/dataset names";
        }
        {
          assertion =
            !cfg.storage.enable || builtins.all (user: userHome user == "/home/${user}") storageUsers;
          message = "services.codexUsageDashboard.storage requires account homes at /home/<username>";
        }
        {
          assertion = cfg.activityLease != "";
          message = "services.codexUsageDashboard.activityLease must not be empty";
        }
        {
          assertion = builtins.all (user: builtins.elem user cfg.users) anchorUsers;
          message = ''
            Every services.codexUsageDashboard.expectedAnchors key must also
            be listed in services.codexUsageDashboard.users
          '';
        }
        {
          assertion = builtins.all (email: email != "") (builtins.attrValues cfg.expectedAnchors);
          message = "services.codexUsageDashboard.expectedAnchors values must not be empty";
        }
        {
          assertion =
            length (unique (builtins.attrValues cfg.expectedAnchors))
            == length (builtins.attrValues cfg.expectedAnchors);
          message = "services.codexUsageDashboard.expectedAnchors values must be unique";
        }
        {
          assertion = getVersion cfg.codexPackage == cfg.expectedCodexVersion;
          message = ''
            services.codexUsageDashboard.codexPackage must be Codex CLI
            ${cfg.expectedCodexVersion}; update expectedCodexVersion only after
            app-server compatibility tests pass
          '';
        }
        {
          assertion = builtins.all (
            targets: builtins.all validCodexVersionTargetPath (builtins.attrNames targets)
          ) codexVersionTargetSets;
          message = ''
            services.codexUsageDashboard.codexVersionTargets keys must be clean
            /nix/store/<hash>-codex-<version>/bin/{codex,codex-raw,.codex-wrapped}
            paths with a supported embedded version
          '';
        }
        {
          assertion = builtins.all (
            targets: builtins.all validCodexVersion (builtins.attrValues targets)
          ) codexVersionTargetSets;
          message = "services.codexUsageDashboard.codexVersionTargets values must be valid Codex versions";
        }
        {
          assertion = builtins.all (
            targets: builtins.all (codexVersionTargetMatches targets) (builtins.attrNames targets)
          ) codexVersionTargetSets;
          message = "services.codexUsageDashboard.codexVersionTargets values must match their store-path versions";
        }
      ];

      users.groups.${ingestGroup}.members = cfg.users;
      users.users.${serviceUser} = {
        isSystemUser = true;
        group = ingestGroup;
        description = "Codex usage dashboard service";
        home = "/var/empty";
        createHome = false;
      };

      # Keep the compatibility-tested Codex executable available for both the
      # collectors and interactive `sudo -iu <user> codex login` sessions.
      environment.systemPackages = [ cfg.codexPackage ];

      system.extraDependencies = configuredCodexVersionTargetDependencies;

      # Codex loads Unix-wide admin requirements from this fixed location.
      # The hooks forward their JSON event on stdin to a peer-UID-authenticated
      # socket; prompts, tool inputs, paths, and environment data are discarded
      # by the reporter and never interpolated into this command or its logs.
      environment.etc."codex/requirements.toml" = {
        text = managedRequirements;
        mode = "0444";
      };

      # The normal boot pass handles ordinary mounted homes. The ordered
      # preparation service below safely repeats these exact rules after any
      # host-specific dynamic per-user mounts have completed.
      systemd.tmpfiles.rules =
        map (user: "d ${codexHome user} 0700 ${user} ${userGroup user} -") cfg.users
        ++ lib.optionals cfg.storage.enable [ "f ${storageIndexLock} 0644 root root -" ]
        ++ lib.optionals cfg.cleanup.enable [ "d /run/codex-safe-cleanup 0710 root ${ingestGroup} -" ];

      systemd.slices.codex-storage-index = mkIf cfg.storage.enable {
        description = "Collective CPU budget for low-priority Duc storage indexing";
        sliceConfig.CPUQuota = "50%";
      };

      systemd.sockets = lib.optionalAttrs cfg.cleanup.enable (
        builtins.listToAttrs (map cleanupSocket storageUsers)
      );

      systemd.services = {
        ${homePreparationService} = {
          description = "Prepare private Codex state directories after user homes are mounted";
          before = [ "codex-usage-dashboard.service" ];
          after = [ "local-fs.target" ] ++ cfg.homePreparationRequires;
          requires = cfg.homePreparationRequires;

          # Safely repeat the declarative tmpfiles rule after host-specific
          # per-user datasets are mounted. systemd-tmpfiles rejects unsafe
          # symlink traversal; this service never reads credential data.
          script = lib.concatMapStringsSep "\n" prepareHomeCommand cfg.users;
          serviceConfig = {
            Type = "oneshot";
            RemainAfterExit = true;
            UMask = "0077";
          };
        };

        "codex-usage-dashboard" = {
          description = "Codex account usage dashboard";
          wantedBy = [ "multi-user.target" ];
          after = [
            "network.target"
            "${homePreparationService}.service"
          ];
          requires = [ "${homePreparationService}.service" ];
          startLimitIntervalSec = 0;

          environment = {
            HOME = "/var/empty";
          }
          // goHubEnvironment;

          serviceConfig = commonHardening // {
            Type = "simple";
            ExecStart = serverCommand;
            User = serviceUser;
            Group = ingestGroup;
            SupplementaryGroups = [ activityGroup ] ++ lib.optionals cfg.notices.enable [ noticeGroup ];

            Restart = "always";
            RestartSec = "5s";
            UMask = "0077";

            RuntimeDirectory = runtimeDirectory;
            # Existing Codex processes may predate this module activation and
            # therefore lack the newly-created ingest group. Execute-only
            # traversal lets them reach activity.sock through their stable
            # `users` group without permitting directory listing; ingest.sock
            # remains protected by its dedicated group and SO_PEERCRED checks.
            RuntimeDirectoryMode = "0711";
            StateDirectory = stateDirectory;
            StateDirectoryMode = "0700";
            ProtectHome = true;
            ReadWritePaths = [ runtimePath ];
            IPAddressDeny = "any";
            IPAddressAllow = [ "localhost" ];
            RestrictAddressFamilies = [
              "AF_UNIX"
              "AF_INET"
              "AF_INET6"
            ];
          };
        };
      }
      // builtins.listToAttrs (map collectorService cfg.users)
      // lib.optionalAttrs cfg.storage.enable (
        builtins.listToAttrs (map storageCollectorService storageUsers)
      )
      // lib.optionalAttrs cfg.storage.zfs.enable {
        codex-filesystem-quota-collector = {
          description = "Read-only authoritative ZFS account quota metadata collector";
          after = [ "codex-usage-dashboard.service" ] ++ cfg.homePreparationRequires;
          requires = [ "codex-usage-dashboard.service" ];
          partOf = [ "codex-usage-dashboard.service" ];
          environment = goWorkerEnvironment;
          serviceConfig = commonHardening // {
            Type = "oneshot";
            ExecStart = filesystemQuotaCollectorCommand;
            User = "root";
            SupplementaryGroups = [ ingestGroup ];
            UMask = "0077";
            ProtectHome = true;
            InaccessiblePaths = [
              "-/shared"
              "-/common"
            ];
            # Metadata get ioctls require the real ZFS character device. The
            # ZFS utility opens it read/write even for read-only queries.
            PrivateDevices = false;
            DeviceAllow = [ "/dev/zfs rw" ];
            # Group traversal permits transport access without DAC override;
            # SO_PEERCRED authorizes only UID 0 before accepting any payload.
            # Shared per-UID properties are readable by that UID without
            # CAP_SYS_ADMIN. Drop only the child query to the configured UID;
            # keep publication as root and never grant ZFS admin powers.
            CapabilityBoundingSet = [ "CAP_SETUID" ];
            AmbientCapabilities = [ "CAP_SETUID" ];
            RestrictAddressFamilies = [ "AF_UNIX" ];
            IPAddressDeny = "any";
            Nice = 19;
            IOSchedulingClass = "idle";
            CPUQuota = "20%";
            MemoryMax = "128M";
            TimeoutStartSec = "45s";
          };
        };
      }
      // lib.optionalAttrs cfg.cleanup.enable (builtins.listToAttrs (map cleanupService storageUsers))
      // lib.optionalAttrs cfg.storage.common.enable {
        codex-common-storage-collector = {
          description = "Read-only Duc /common index and directory reporter";
          after = [ "codex-usage-dashboard.service" ];
          requires = [ "codex-usage-dashboard.service" ];
          partOf = [ "codex-usage-dashboard.service" ];
          environment = goWorkerEnvironment;
          serviceConfig = commonHardening // {
            Type = "oneshot";
            User = serviceUser;
            ExecStart = escapeShellArgs [
              dashboardBin
              "common-storage-collector"
              "--socket"
              cfg.storage.socket
              "--duc-bin"
              "${cfg.storage.ducPackage}/bin/duc"
              "--database-dir"
              "/var/lib/codex-common-storage"
              "--index-lock"
              storageIndexLock
              "--index-max-age"
              cfg.storage.indexMaxAge
              "--scan-timeout"
              "2h"
            ];
            StateDirectory = "codex-common-storage";
            StateDirectoryMode = "0700";
            ProtectHome = true;
            InaccessiblePaths = [ "-/shared" ];
            BindReadOnlyPaths = [ "/common" ];
            # Required for openat2's no-mount-crossing metadata opens.
            RestrictSUIDSGID = false;
            RestrictAddressFamilies = [ "AF_UNIX" ];
            IPAddressDeny = "any";
            UMask = "0077";
            Nice = 19;
            IOSchedulingClass = "idle";
            Slice = storageIndexSlice;
            CPUQuota = "20%";
            MemoryMax = "512M";
            TimeoutStartSec = "125min";
            TimeoutStopSec = "5s";
            KillMode = "control-group";
          };
        };
      };

      systemd.timers =
        lib.optionalAttrs cfg.storage.enable (
          builtins.listToAttrs (lib.imap0 storageCollectorTimer storageUsers)
        )
        // lib.optionalAttrs cfg.storage.common.enable {
          codex-common-storage-collector = {
            description = "Periodically refresh /common directory estimates";
            wantedBy = [ "timers.target" ];
            partOf = [ "codex-usage-dashboard.service" ];
            timerConfig = {
              OnActiveSec = "5min";
              OnUnitInactiveSec = cfg.storage.common.interval;
              RandomizedDelaySec = "5min";
              AccuracySec = "1min";
              Unit = "codex-common-storage-collector.service";
            };
          };
        }
        // lib.optionalAttrs cfg.storage.zfs.enable {
          codex-filesystem-quota-collector = {
            description = "Periodically refresh authoritative ZFS account quota metadata";
            wantedBy = [ "timers.target" ];
            partOf = [ "codex-usage-dashboard.service" ];
            timerConfig = {
              OnActiveSec = "5s";
              OnUnitInactiveSec = cfg.storage.zfs.interval;
              AccuracySec = "5s";
              Unit = "codex-filesystem-quota-collector.service";
            };
          };
        };
    }

    (mkIf cfg.notices.enable {
      users.groups.${noticeGroup}.members = [ serviceUser ];

      # This independent timer deliberately stays outside codex-usage-* and
      # never submits usage, activity, quota or history data to the dashboard.
      systemd.services.${noticeCollector} = {
        description = "Collect and classify confirmed Codex quota reset notices";
        wants = [ "network-online.target" ];
        after = [ "network-online.target" ] ++ cfg.homePreparationRequires;
        unitConfig = {
          RequiresMountsFor = [ noticeCodexHome ];
          ConditionPathIsDirectory = noticeCodexHome;
        };
        # The user's profile is hidden; the pinned CLI does not bundle bwrap.
        path = [ pkgs.bubblewrap ];
        environment = {
          HOME = noticeUserHome;
          CODEX_HOME = noticeCodexHome;
        }
        // goWorkerEnvironment;
        serviceConfig = commonHardening // {
          Type = "oneshot";
          User = cfg.notices.user;
          Group = noticeGroup;
          ExecStart = escapeShellArgs [
            dashboardBin
            "reset-notice-collector"
            "--state-dir"
            noticeStatePath
            "--codex-bin"
            codexBin
            "--feed-url"
            "https://nitter.mie.foundation/thsottiaux/with_replies/rss"
            "--analysis-timeout"
            "90s"
            "--max-posts"
            "12"
          ];
          StateDirectory = noticeStateDirectory;
          StateDirectoryMode = "0750";
          UMask = "0077";
          # A real login UID also owns unrelated interactive IPC objects.
          RemoveIPC = false;
          ProtectHome = "tmpfs";
          BindPaths = [ noticeCodexHome ];
          # OAuth refresh replaces auth.json atomically in the bound directory.
          ReadWritePaths = [ noticeCodexHome ];
          WorkingDirectory = "/tmp";
          # Empty rather than permission-denied: Codex can probe for optional
          # admin requirements without loading the dashboard's managed hooks.
          TemporaryFileSystem = [
            "/etc/codex:ro"
            "${runtimePath}:ro"
            "/run/codex-safe-cleanup:ro"
          ];
          InaccessiblePaths = [
            "-/var/lib/${stateDirectory}"
            "-/common"
            "-/shared"
          ];
          # Codex's explicit read-only sandbox uses unprivileged bubblewrap
          # user/mount/PID/network namespaces. Do not inherit the blanket ban.
          RestrictNamespaces = false;
          # The CLI sandbox can use openat2; this filter blocks that syscall
          # even when it only requests read-only O_PATH metadata access.
          RestrictSUIDSGID = false;
          RestrictAddressFamilies = [
            "AF_UNIX"
            "AF_INET"
            "AF_INET6"
          ];
          CPUQuota = codexCgroupCPUQuota;
          # Up to twelve sequential 90-second analyses plus feed/context fetches.
          TimeoutStartSec = "30min";
          TimeoutStopSec = "10s";
          KillMode = "control-group";
        };
      };

      systemd.timers.${noticeCollector} = {
        description = "Periodically refresh optional Codex reset notices";
        wantedBy = [ "timers.target" ];
        timerConfig = {
          OnBootSec = "2min";
          OnUnitInactiveSec = "10min";
          AccuracySec = "30s";
          Persistent = true;
          Unit = "${noticeCollector}.service";
        };
      };
    })

    (mkIf cfg.tailscale.enable {
      services.tailscale.enable = true;
    })
  ]);
}
