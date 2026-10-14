{
  config,
  lib,
  pkgs,
  utils,
  ...
}:
let
  # lcnbr has an independent Home Manager configuration. Keep this setting
  # separate from the shared package/shell module for the managed Codex accounts.
  usernames = [ "lcnbr" ] ++ import ../home-manager/codex/users.nix;
  configureContextSize = pkgs.callPackage ../home-manager/codex/context-size-package.nix { };
in
{
  assertions = [
    {
      assertion = config.networking.hostName == "itphlies";
      message = "The selected Codex context accounts are specific to itphlies.";
    }
  ];

  systemd.services = lib.listToAttrs (
    map (username: {
      name = "codex-context-size-${utils.escapeSystemdPath username}";
      value = {
        description = "Configure the larger Codex context window for ${username}";
        wantedBy = [ "multi-user.target" ];
        # Homes are imperative ZFS mounts, not normal *.mount units. Run as
        # the owning account only after the correct home volume is available.
        after = [ "zfs-user-datasets.service" ];
        requires = [ "zfs-user-datasets.service" ];
        unitConfig.ConditionPathIsMountPoint = config.users.users.${username}.home;
        serviceConfig = {
          Type = "oneshot";
          User = username;
          Group = "users";
          UMask = "0077";
          RemainAfterExit = true;
          ExecStart = "${lib.getExe configureContextSize} ${lib.escapeShellArg "${config.users.users.${username}.home}/.codex"}";
          NoNewPrivileges = true;
          PrivateTmp = true;
          ProtectSystem = "strict";
          ReadWritePaths = [ config.users.users.${username}.home ];
          TimeoutStartSec = 30;
        };
      };
    }) usernames
  );
}
