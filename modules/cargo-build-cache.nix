{
  config,
  lib,
  pkgs,
  ...
}:
let
  userData = import config.unibe.userListFile;
  accounts = map (user: "${user.name}:${toString user.uid}") userData.users;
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
}
