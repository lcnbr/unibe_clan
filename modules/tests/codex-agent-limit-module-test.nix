{ pkgs }:
let
  lib = pkgs.lib;
  usernames = map (user: user.name) (import ../../user-lists/itphlies.nix).users;
  escape = name: lib.replaceStrings [ "-" ] [ "\\x2d" ] name;
  serviceName = username: "codex-agent-limit-${escape username}";
  evaluate = hostname: lib.evalModules {
    specialArgs = {
      inherit pkgs;
      utils.escapeSystemdPath = escape;
    };
    modules = [
      ../codex-agent-limit.nix
      ({ lib, ... }: {
        options = {
          networking.hostName = lib.mkOption { type = lib.types.str; };
          users.users = lib.mkOption { type = lib.types.attrsOf lib.types.anything; };
          systemd.services = lib.mkOption { type = lib.types.attrsOf lib.types.anything; default = { }; };
          assertions = lib.mkOption { type = lib.types.listOf lib.types.anything; default = [ ]; };
        };
        config = {
          networking.hostName = hostname;
          users.users = lib.genAttrs (usernames ++ [ "future-member" ]) (username: {
            home = "/home/${username}";
            isNormalUser = true;
          }) // {
            root = { home = "/root"; isNormalUser = false; };
            daemon = { home = "/var/empty"; isNormalUser = false; };
          };
        };
      })
    ];
  };
  evaluated = evaluate "itphlies";
  services = evaluated.config.systemd.services;
  accounts = usernames ++ [ "future-member" ];
  contexts = [ "lcnbr" ] ++ import ../../home-manager/codex/users.nix;
  checks = {
    allCurrentAndFutureUsers = builtins.length (lib.attrNames services) == builtins.length accounts
      && lib.all (user: builtins.hasAttr (serviceName user) services) accounts;
    noSystemAccounts = !(services ? codex-agent-limit-root) && !(services ? codex-agent-limit-daemon);
    privateOwnerWrites = lib.all (username:
      let service = services.${serviceName username}; in
      service.serviceConfig.User == username
      && service.serviceConfig.Group == "users"
      && service.serviceConfig.UMask == "0077"
      && service.serviceConfig.ReadWritePaths == [ "/home/${username}" ]
      && service.unitConfig.ConditionPathIsMountPoint == "/home/${username}"
      && service.serviceConfig.Type == "oneshot"
      && service.serviceConfig.RemainAfterExit
    ) accounts;
    waitsForHomes = lib.all (username:
      let service = services.${serviceName username}; in
      builtins.elem "zfs-user-datasets.service" service.after
      && service.requires == [ "zfs-user-datasets.service" ]
      && service.wantedBy == [ "multi-user.target" ]
    ) accounts;
    serializesContextWriters = lib.all (username:
      let service = services.${serviceName username}; in
      builtins.elem "codex-context-size-${escape username}.service" service.after
        == builtins.elem username contexts
    ) accounts;
    hardened = lib.all (username:
      let service = services.${serviceName username}.serviceConfig; in
      service.NoNewPrivileges && service.PrivateTmp && service.PrivateDevices
      && service.ProtectSystem == "strict" && service.ProtectHome == "read-only"
      && service.ProtectKernelTunables && service.ProtectKernelModules
      && service.ProtectControlGroups && service.RestrictSUIDSGID
      && service.RestrictAddressFamilies == [ "AF_UNIX" ]
    ) accounts;
    exactHomeArgument = lib.all (username:
      lib.hasSuffix " ${lib.escapeShellArg "/home/${username}/.codex"}"
        services.${serviceName username}.serviceConfig.ExecStart
    ) accounts;
    hostGuard = lib.all (item: item.assertion) evaluated.config.assertions
      && lib.any (item: !item.assertion) (evaluate "another-host").config.assertions;
  };
in
assert lib.assertMsg (lib.all (value: value) (lib.attrValues checks))
  "Codex subagent-limit service policy failed: ${builtins.toJSON checks}";
pkgs.runCommand "codex-agent-limit-module-tests" { } ''
  printf '%s\n' ${lib.escapeShellArg (builtins.toJSON checks)} > "$out"
''
