{
  config,
  lib,
  pkgs,
  utils,
  ...
}:
let
  # Include personal, shared, and future normal accounts, not just the static
  # managed Codex Home Manager list. Never take over their complete home config.
  usernames = lib.attrNames (lib.filterAttrs (_: user: user.isNormalUser or false) config.users.users);
  contextUsernames = [ "lcnbr" ] ++ import ../home-manager/codex/users.nix;
  configureAgentLimit = pkgs.callPackage ../home-manager/codex/agent-limit-package.nix { };
in
{
  assertions = [
    {
      assertion = config.networking.hostName == "itphlies";
      message = "The per-user Codex subagent limit is specific to itphlies.";
    }
  ];

  systemd.services = lib.listToAttrs (
    map (username: {
      name = "codex-agent-limit-${utils.escapeSystemdPath username}";
      value = {
        description = "Configure twelve concurrent Codex subagents for ${username}";
        wantedBy = [ "multi-user.target" ];
        # The context merger writes the same file. Order these jobs so both
        # settings are retained on first boot; concurrent user edits still fail
        # closed in the helper rather than being overwritten.
        after = [ "zfs-user-datasets.service" ]
          ++ lib.optional (builtins.elem username contextUsernames)
            "codex-context-size-${utils.escapeSystemdPath username}.service";
        requires = [ "zfs-user-datasets.service" ];
        unitConfig.ConditionPathIsMountPoint = config.users.users.${username}.home;
        serviceConfig = {
          Type = "oneshot";
          User = username;
          Group = "users";
          UMask = "0077";
          RemainAfterExit = true;
          ExecStart = "${lib.getExe configureAgentLimit} ${lib.escapeShellArg "${config.users.users.${username}.home}/.codex"}";
          NoNewPrivileges = true;
          PrivateTmp = true;
          PrivateDevices = true;
          ProtectSystem = "strict";
          ProtectHome = "read-only";
          ReadWritePaths = [ config.users.users.${username}.home ];
          ProtectKernelTunables = true;
          ProtectKernelModules = true;
          ProtectControlGroups = true;
          RestrictSUIDSGID = true;
          RestrictAddressFamilies = [ "AF_UNIX" ];
          TimeoutStartSec = 30;
        };
      };
    }) usernames
  );
}
