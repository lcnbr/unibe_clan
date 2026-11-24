{
  config,
  lib,
  pkgs,
  ...
}:
let
  userData = import config.unibe.userListFile;
  accounts = map (user: "${user.name}:${toString user.uid}") userData.users;
  cacheRoot = "/common/build-cache";
  agentRule = builtins.readFile ./cargo-build-cache-agent-rule.md;
  sessionGuard =
    lib.replaceStrings
      [ "@cacheRoot@" "@id@" ]
      [ cacheRoot "${pkgs.coreutils}/bin/id" ]
      (builtins.readFile ./cargo-build-cache-session.sh);
in
{
  assertions = [
    {
      assertion = config.networking.hostName == "itphlies";
      message = "The shared Cargo build cache dataset is specific to itphlies.";
    }
  ];

  # An additive runtime provisioner, not a disko reinstall. A separate child
  # dataset keeps disposable files out of /common snapshots while its space
  # still contributes to the parent dataset's USED accounting.
  systemd.services.cargo-build-cache = {
    description = "Prepare non-snapshotted per-account Cargo build cache";
    wantedBy = [ "multi-user.target" ];
    after = [
      "zfs-user-datasets.service"
      "local-fs.target"
    ];
    requires = [ "zfs-user-datasets.service" ];
    restartIfChanged = true;
    path = [
      pkgs.coreutils
      pkgs.findutils
      (lib.getBin pkgs.acl)
      pkgs.util-linux
      pkgs.zfs
    ];
    environment = {
      CARGO_CACHE_ZFS_BIN = "${pkgs.zfs}/bin/zfs";
      CARGO_CACHE_FINDMNT_BIN = "${pkgs.util-linux}/bin/findmnt";
      CARGO_CACHE_ID_BIN = "${pkgs.coreutils}/bin/id";
      CARGO_CACHE_GETFACL_BIN = "${lib.getBin pkgs.acl}/bin/getfacl";
      CARGO_CACHE_SETFACL_BIN = "${lib.getBin pkgs.acl}/bin/setfacl";
    };
    serviceConfig = {
      Type = "oneshot";
      RemainAfterExit = true;
      UMask = "0077";
      ExecStart = "${pkgs.bash}/bin/bash ${./cargo-build-cache-init.sh} ${lib.escapeShellArgs accounts}";
    };
  };

  # ~/.cargo/config.toml is read only from the active Cargo home, so any script
  # that points CARGO_HOME elsewhere silently built in target/ again. PAM sets
  # the same per-account template for every login, su/sudo and systemd --user
  # session ($USER becomes @{PAM_USER}). An explicit CARGO_BUILD_BUILD_DIR or
  # --build-dir still takes precedence.
  environment.sessionVariables.CARGO_BUILD_BUILD_DIR = "${cacheRoot}/$USER/{workspace-path-hash}";
  environment.extraInit = sessionGuard;

  # The same rule for every agent harness: Claude Code's managed memory and
  # Codex's system config layer (each account's own config can still override).
  environment.etc."claude-code/CLAUDE.md".text = agentRule;
  environment.etc."codex/config.toml".source = (pkgs.formats.toml { }).generate "codex-system-config.toml" {
    developer_instructions = agentRule;
  };
}
