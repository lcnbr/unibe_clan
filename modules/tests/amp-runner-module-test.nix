{ pkgs }:
let
  lib = pkgs.lib;
  configured = (import ../../user-lists/itphlies.nix).users;
  configuredUsers = lib.listToAttrs (map (user: {
    name = user.name;
    value = { inherit (user) uid; isNormalUser = true; home = "/home/${user.name}"; };
  }) configured);
  future = "future_member";
  usernames = lib.attrNames configuredUsers ++ [ future ];
  evaluate = hostname: extraUsers: lib.evalModules {
    specialArgs = { inherit pkgs; };
    modules = [
      ../amp-runner.nix
      ({ lib, ... }: {
        options = {
          networking.hostName = lib.mkOption { type = lib.types.str; };
          users.users = lib.mkOption { type = lib.types.attrsOf lib.types.anything; };
          environment.systemPackages = lib.mkOption { type = lib.types.listOf lib.types.package; default = [ ]; };
          environment.etc = lib.mkOption { type = lib.types.attrsOf lib.types.anything; default = { }; };
          systemd.tmpfiles.rules = lib.mkOption { type = lib.types.listOf lib.types.str; default = [ ]; };
          systemd.services = lib.mkOption { type = lib.types.attrsOf lib.types.anything; default = { }; };
          systemd.user.units = lib.mkOption { type = lib.types.attrsOf lib.types.anything; default = { }; };
          assertions = lib.mkOption { type = lib.types.listOf lib.types.anything; default = [ ]; };
        };
        config = {
          networking.hostName = hostname;
          users.users = configuredUsers // {
            ${future} = { uid = 1200; isNormalUser = true; home = "/home/${future}"; };
            root = { uid = 0; isNormalUser = false; home = "/root"; };
            daemon = { uid = 1; isNormalUser = false; home = "/var/empty"; };
          } // extraUsers;
        };
      })
    ];
  };
  evaluated = evaluate "itphlies" { };
  cfg = evaluated.config;
  accounts = builtins.fromJSON cfg.environment.etc."amp/runner-accounts.json".text;
  unit = cfg.systemd.user.units."amp-runner.service";
  has = text: lib.hasInfix text unit.text;
  hasFailedAssertion = value: lib.any (item: !item.assertion) value.config.assertions;
  checks = {
    normalAccountsOnly = lib.sort builtins.lessThan (lib.attrNames accounts) == lib.sort builtins.lessThan usernames
      && !(accounts ? root) && !(accounts ? daemon);
    privateWorkspaceRecords = lib.all (username:
      let record = accounts.${username}; in
      record.home == "/home/${username}"
      && record.workspace == "/shared/${username}/amp"
      && builtins.isInt record.uid && record.uid >= 1000
      && record.runnerId == "itphlies-${lib.replaceStrings [ "_" ] [ "-" ] username}"
    ) usernames;
    privateWorkspaceCreation = builtins.length cfg.systemd.tmpfiles.rules == builtins.length usernames
      && lib.all (username:
        builtins.elem "d /shared/${username}/amp 0700 ${username} users -" cfg.systemd.tmpfiles.rules
      ) usernames;
    bootOrderedManagers = lib.all (username:
      let manager = cfg.systemd.services."user@${toString accounts.${username}.uid}"; in
      manager.overrideStrategy == "asDropin"
      && manager.wants == [ "zfs-user-datasets.service" "systemd-tmpfiles-setup.service" ]
      && manager.after == [ "zfs-user-datasets.service" "systemd-tmpfiles-setup.service" ]
      && manager.wantedBy == [ ] && !manager.restartIfChanged && !manager.stopIfChanged
    ) usernames;
    noRootRunnerOrSystemManager = builtins.length (lib.attrNames cfg.systemd.services) == builtins.length usernames
      && !(cfg.systemd.services ? "user@0") && !(cfg.systemd.services ? amp-runner);
    globalPinnedCli = builtins.length cfg.environment.systemPackages == 1
      && (builtins.head cfg.environment.systemPackages).pname == "amp-cli";
    manualOptIn = unit.enable && unit.wantedBy == [ ] && unit.requiredBy == [ ]
      && unit.upheldBy == [ ] && unit.aliases == [ ]
      && has "[Install]\nWantedBy=default.target";
    ignoresAutomaticPresets = cfg.environment.etc."systemd/user-preset/00-amp-runner.preset".text
      == "ignore amp-runner.service\n";
    nonRootScopedStartup = has "ConditionUser=!root" && has "ConditionPathIsMountPoint=%h"
      && has "ConditionPathIsMountPoint=/shared"
      && has "ConditionPathIsDirectory=/shared/%u/amp"
      && has "WorkingDirectory=/shared/%u/amp"
      && !(has "User=root");
    launcherAndManifest = has "amp-runner-launcher/bin/amp-runner-launcher"
      && has "amp-runner-accounts.json"
      && has "amp-cli-";
    explicitUserPath = has "PATH=%h/.nix-profile/bin:/etc/profiles/per-user/%u/bin:/run/wrappers/bin:/run/current-system/sw/bin";
    boundedAndPrivate = has "UMask=0077" && has "NoNewPrivileges=true"
      && has "Restart=on-failure" && has "RestartSec=30"
      && has "StartLimitBurst=3" && has "StartLimitIntervalSec=300";
    activeSessionsNotRestarted = has "X-RestartIfChanged=false" && has "X-StopIfChanged=false"
      && has "X-SwitchMethod=keep-old";
    nixManagedUpdates = has "AMP_SKIP_UPDATE_CHECK=1";
    noSharingOrApprovalBypass = lib.all (flag: !(has flag)) [
      "--share" "--desktop" "--remote-control-terminal" "--amp-env" "--dangerously-allow-all"
    ];
    noAuthOrSettingsFiles = lib.sort builtins.lessThan (lib.attrNames cfg.environment.etc)
      == [ "amp/runner-accounts.json" "systemd/user-preset/00-amp-runner.preset" ];
    hostGuard = !hasFailedAssertion evaluated && hasFailedAssertion (evaluate "another-host" { });
    collisionGuard = hasFailedAssertion (evaluate "itphlies" {
      future-member = { uid = 1201; isNormalUser = true; home = "/home/future-member"; };
    });
    systemUidGuard = hasFailedAssertion (evaluate "itphlies" {
      broken = { uid = 12; isNormalUser = true; home = "/home/broken"; };
    });
    homeGuard = hasFailedAssertion (evaluate "itphlies" {
      broken = { uid = 1202; isNormalUser = true; home = "/other/home"; };
    });
  };
in
assert lib.assertMsg (lib.all (value: value) (lib.attrValues checks))
  "Amp runner module policy failed: ${builtins.toJSON checks}";
pkgs.runCommand "amp-runner-module-tests" { } ''
  printf '%s\n' ${lib.escapeShellArg (builtins.toJSON checks)} > "$out"
''
