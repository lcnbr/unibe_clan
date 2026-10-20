let
  shared = import ./itppeach-itphlies.nix;

  # Host-local accounts retain codex's existing public SSH keys and
  # non-admin groups. Never duplicate authentication/session state between users.
  codexAccess = builtins.head (builtins.filter (user: user.name == "codex") shared.users);
  additionalUsers = map (identity:
    codexAccess
    // identity
    // {
      # The ZFS service creates and mounts the home before seeding any files.
      createHome = false;
    }) [
    {
      name = "codex-4";
      uid = 1133;
    }
    {
      name = "external";
      uid = 1134;
    }
    {
      name = "lattice";
      uid = 1135;
    }
    {
      name = "anders";
      uid = 1136;
    }
  ];

  dummyUsers = [
    {
      name = "codex-dummy-0";
      uid = 1127;
      isNormalUser = true;
      shell = "/run/current-system/sw/bin/fish";
      extraGroups = [ ];
      sshKeys = [ ];
    }
    {
      name = "codex-dummy-1";
      uid = 1128;
      isNormalUser = true;
      shell = "/run/current-system/sw/bin/fish";
      extraGroups = [ ];
      sshKeys = [ ];
    }
    {
      name = "codex-dummy-2";
      uid = 1129;
      isNormalUser = true;
      shell = "/run/current-system/sw/bin/fish";
      extraGroups = [ ];
      sshKeys = [ ];
    }
    {
      name = "codex-dummy-3";
      uid = 1130;
      isNormalUser = true;
      shell = "/run/current-system/sw/bin/fish";
      extraGroups = [ ];
      sshKeys = [ ];
    }
    {
      name = "codex-dummy-4";
      uid = 1131;
      isNormalUser = true;
      shell = "/run/current-system/sw/bin/fish";
      extraGroups = [ ];
      sshKeys = [ ];
    }
    {
      name = "codex-dummy-5";
      uid = 1132;
      isNormalUser = true;
      shell = "/run/current-system/sw/bin/fish";
      extraGroups = [ ];
      sshKeys = [ ];
    }
  ];
in
shared
// {
  # These anchor-only users exist on itphlies, not on itppeach. Their homes
  # are covered by the host's normal per-user ZFS dataset management.
  users = shared.users ++ dummyUsers ++ additionalUsers;
}
