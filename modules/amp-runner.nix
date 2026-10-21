{
  config,
  lib,
  pkgs,
  ...
}:
let
  normalUsers = lib.filterAttrs (_: user: user.isNormalUser or false) config.users.users;
  usernames = lib.attrNames normalUsers;
  runnerId = username: lib.toLower (lib.replaceStrings [ "_" ] [ "-" ] "itphlies-${username}");
  accounts = lib.mapAttrs (username: user: {
    uid = user.uid or null;
    home = user.home;
    workspace = "/shared/${username}/amp";
    runnerId = runnerId username;
  }) normalUsers;
  accountsJSON = builtins.toJSON accounts;
  accountsFile = pkgs.writeText "amp-runner-accounts.json" accountsJSON;
  ampPackage = import ../packages/amp/package.nix { inherit pkgs; };
  launcher = pkgs.writeShellApplication {
    name = "amp-runner-launcher";
    runtimeInputs = [ pkgs.coreutils pkgs.util-linux pkgs.jq ];
    text = builtins.readFile ./amp-runner-launcher.sh;
  };
  unitText = ''
    [Unit]
    Description=Private opt-in Amp runner for %u on itphlies
    ConditionUser=!root
    ConditionPathIsMountPoint=%h
    ConditionPathIsMountPoint=/shared
    ConditionPathIsDirectory=/shared/%u/amp
    StartLimitIntervalSec=300
    StartLimitBurst=3
    X-SwitchMethod=keep-old

    [Service]
    Type=simple
    WorkingDirectory=/shared/%u/amp
    ExecStart=${lib.getExe launcher} ${accountsFile} ${lib.getExe ampPackage}
    Environment="PATH=%h/.nix-profile/bin:/etc/profiles/per-user/%u/bin:/run/wrappers/bin:/run/current-system/sw/bin"
    Environment=AMP_SKIP_UPDATE_CHECK=1
    UMask=0077
    NoNewPrivileges=true
    Restart=on-failure
    RestartSec=30
    TimeoutStopSec=30
    KillMode=control-group
    StandardInput=null
    StandardOutput=journal
    StandardError=journal
    X-RestartIfChanged=false
    X-StopIfChanged=false

    [Install]
    WantedBy=default.target
  '';
in
{
  assertions = [
    {
      assertion = config.networking.hostName == "itphlies";
      message = "The Amp runner home/shared volume guards are specific to itphlies.";
    }
    {
      assertion = lib.all (username:
        let user = accounts.${username}; in
        builtins.isInt user.uid && user.uid >= 1000 && user.uid < 60000
        && user.home == "/home/${username}"
      ) usernames;
      message = "Amp runners require explicit normal-user UIDs and the managed /home/<user> homes.";
    }
    {
      assertion = builtins.length (lib.unique (map runnerId usernames)) == builtins.length usernames
        && lib.all (username:
          builtins.stringLength (runnerId username) <= 63
          && builtins.match "[a-z0-9][a-z0-9-]*[a-z0-9]" (runnerId username) != null
        ) usernames;
      message = "Amp runner IDs must be unique valid hostnames after username normalization.";
    }
  ];

  environment.systemPackages = [ ampPackage ];
  environment.etc = {
    # Public identity metadata only. No credentials or personal Amp settings.
    "amp/runner-accounts.json".text = accountsJSON;
    # `ignore`, not `disable`: prevent presets from opting users in, without
    # undoing their later explicit `systemctl --user enable` across updates.
    "systemd/user-preset/00-amp-runner.preset".text = ''
      ignore amp-runner.service
    '';
  };

  systemd.tmpfiles.rules = map (username:
    "d /shared/${username}/amp 0700 ${username} users -"
  ) usernames;

  # A user can opt into lingering later. At that next boot, prepare the
  # imperative ZFS homes and private workspaces before its user manager starts.
  # Empty wantedBy does not create/start managers; the lifecycle flags keep
  # existing managers and their other agent sessions running during deployment.
  systemd.services = lib.listToAttrs (map (username: {
    name = "user@${toString accounts.${username}.uid}";
    value = {
      overrideStrategy = "asDropin";
      wants = [ "zfs-user-datasets.service" "systemd-tmpfiles-setup.service" ];
      after = [ "zfs-user-datasets.service" "systemd-tmpfiles-setup.service" ];
      wantedBy = [ ];
      restartIfChanged = false;
      stopIfChanged = false;
    };
  }) usernames);

  # A globally available USER unit, not a root service. Keep Nix's stateless
  # dependency links empty; the raw Install section is for manual opt-in only.
  systemd.user.units."amp-runner.service" = {
    enable = true;
    text = unitText;
    wantedBy = [ ];
    requiredBy = [ ];
    upheldBy = [ ];
    aliases = [ ];
  };
}
