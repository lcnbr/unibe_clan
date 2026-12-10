{
  config,
  lib,
  pkgs,
  utils,
  ...
}: let
  userData = import config.unibe.userListFile;
  dummyUserNames = map (index: "codex-dummy-${toString index}") (lib.range 0 5);
  codexUserNames = import ../../home-manager/codex/users.nix;
in {
  imports = [
    ./memory-exclusions.nix
    # contains your disk format and partitioning configuration.
    ../../modules/user-disko.nix
    ../../modules/shared.nix
    ../../modules/zfs-user-management.nix
    ../../modules/codex-context-size.nix
    ../../modules/codex-agent-limit.nix
    ../../modules/cargo-build-cache.nix
    ../../modules/cargo-cache-pruning.nix
    ../../modules/numtide-cache.nix
  ];

  unibe.userListFile = ../../user-lists/itphlies.nix;

  # The shared zroot pool runs near capacity, so reclaim unreferenced store
  # paths every other day (odd days of the month) instead of weekly. 04:00 UTC
  # stays clear of the nightly cargo-cache-prune run; generation retention
  # remains 30 days via the shared nix.gc.options.
  nix.gc.dates = lib.mkForce "*-*-01/2 04:00:00";

  # Previously a hand-written /etc/gitconfig entry.
  programs.git.config = [{safe.directory = ["/common/dev/gammaloop/docs"];}];

  users.users =
    lib.genAttrs
    (map (u: u.name) userData.users)
    (userName: let
      userSpec = lib.findFirst (u: u.name == userName) null userData.users;
    in {
      isNormalUser = true;
      createHome = userSpec.createHome or true;
      uid = userSpec.uid;
      shell = userSpec.shell or null;
      extraGroups = (userSpec.extraGroups or []) ++ ["users"];
      home = "/home/${userName}";
      description = userSpec.description or "";
      # Only codex opted into a Remote Control service that survives logout.
      linger = lib.mkIf (userName == "codex") true;
      openssh.authorizedKeys.keys = userSpec.sshKeys or [];
      # Anchor accounts are reachable only through an administrator's
      # `sudo -iu`; they have neither a usable password nor SSH keys.
      hashedPassword =
        if builtins.elem userName dummyUserNames
        then "!"
        else null;
    });

  users.groups = userData.groups;

  # The generic seeder runs before new imperative ZFS home mounts are ready.
  # Guarded zfs-user-datasets initialization now seeds templates after mounting;
  # never write files into the parent /home dataset and hide them on mount.
  system.activationScripts.setupUserHomes.text = lib.mkForce "";

  # The starter companion is intentionally a no-op on other hosts.
  environment.etc."home-manager-templates/cargo-build-cache.nix".source =
    lib.mkForce ../../home-manager/codex/cargo-build-cache.nix;

  # These account workers intentionally share one centrally managed Home
  # Manager module. Their usernames and home paths are the only per-user
  # values; the installed package set and Codex build are identical.
  home-manager = {
    useGlobalPkgs = true;
    backupFileExtension = "before-codex-unification";
    users = lib.genAttrs codexUserNames (userName: {
      imports = [../../home-manager/codex/home.nix];
      _module.args.codexUsername = userName;
    });
  };

  # The per-user ZFS datasets are mounted by an imperative oneshot rather than
  # ordinary *.mount units. Do not let Home Manager activate into the parent
  # filesystem if that preparation has not completed successfully.
  systemd.services =
    lib.genAttrs (
      map (userName: "home-manager-${utils.escapeSystemdPath userName}") codexUserNames
    ) (_: {
      after = ["zfs-user-datasets.service" "cargo-build-cache.service"];
      requires = ["zfs-user-datasets.service" "cargo-build-cache.service"];
    })
    // {
      # A lingering user manager may start before the imperative home mounts.
      # Order its initial boot after preparation without propagating a later
      # ZFS-helper restart to all of codex's long-running user processes.
      "user@${toString config.users.users.codex.uid}" = {
        overrideStrategy = "asDropin";
        wants = ["zfs-user-datasets.service" "systemd-tmpfiles-setup.service"];
        after = ["zfs-user-datasets.service" "systemd-tmpfiles-setup.service"];
        restartIfChanged = false;
        stopIfChanged = false;
      };
    };

  services.openssh.enable = true;
  services.openssh.settings.PasswordAuthentication = false;
  services.openssh.settings.PermitRootLogin = "no";
  services.openssh.settings.DenyUsers = lib.mkAfter dummyUserNames;
  security.sudo.enable = true;
  security.sudo.wheelNeedsPassword = false;
  clan.core.networking.targetHost = "lcnbr@130.92.184.209";

  security.sudo.execWheelOnly = true;
  networking.hostName = "itphlies";
  networking.hostId = "a1a034da";
  networking.interfaces.eno1np0.ipv4.addresses = [
    {
      address = "130.92.184.209";
      prefixLength = 24;
    }
  ];

  networking.defaultGateway.interface = "eno1np0";

  networking.defaultGateway.address = "130.92.184.1";
  networking.nameservers = ["130.92.9.52" "130.92.9.53"];

  # Allow incoming TCP 5400 on eno1np0 only from UBELIX compute and submit subnets.
  networking.firewall.extraCommands = ''
    iptables -w -A nixos-fw -i eno1np0 -p tcp -s 172.18.13.0/24 --dport 5400 -j nixos-fw-accept
    iptables -w -A nixos-fw -i eno1np0 -p tcp -s 130.92.20.0/26 --dport 5400 -j nixos-fw-accept
  '';
  networking.firewall.extraStopCommands = ''
    iptables -w -D nixos-fw -i eno1np0 -p tcp -s 172.18.13.0/24 --dport 5400 -j nixos-fw-accept 2>/dev/null || true
    iptables -w -D nixos-fw -i eno1np0 -p tcp -s 130.92.20.0/26 --dport 5400 -j nixos-fw-accept 2>/dev/null || true
  '';

  boot.initrd.systemd.enable = true;

  boot.initrd.systemd.emergencyAccess = true;

  # Keep swap independent from the single-device ZFS pool. The logical zram
  # capacity is capped; physical memory is consumed only as pages are swapped.
  zramSwap = {
    enable = true;
    algorithm = "zstd";
    memoryMax = 500 * 1024 * 1024 * 1024;
  };

  programs.nix-ld.enable = true;

  # The Codex phone app probes SSH hosts with PATH=/usr/bin:/bin. Keep uname
  # reachable there so its OS detection works with NixOS's executable layout.
  systemd.tmpfiles.rules = [
    "d /common/claude 0700 codex users -"
    "L /usr/bin/uname - - - - /run/current-system/sw/bin/uname"
    # Preview clients may read HTML with an absolute /bin/cat path.
    "L /bin/cat - - - - /run/current-system/sw/bin/cat"
  ];

  # Duc indexes the full accessible directory trees in the background; only
  # the published directory view is bounded. ZFS supplies exact quota totals.
  services.codexUsageDashboard.storage.zfs.enable = true;
  services.codexUsageDashboard.storage.common.enable = true;
  services.codexUsageDashboard.cleanup.enable = true;

  services.codexUsageDashboard.codexVersionTargets = {
    "/nix/store/al1ya5a2myhlvrwrgsiws3gyr621wa32-codex-0.149.0/bin/codex" = "0.149.0";
    "/nix/store/9cb2ijpwa9hcv8i0qmrxl0pc5731xm9w-codex-0.144.1/bin/codex-raw" = "0.144.1";
    "/nix/store/awb88965qgvy4yszdd6wwc8qiadpfvmb-codex-0.152.1/bin/codex" = "0.152.1";
    "/nix/store/d1rizmwbq8fcbv5p6fqb40dzpn3kv4c7-codex-0.153.4/bin/codex" = "0.153.4";
    "/nix/store/lp8pgfpak48rdgxn3pqgjq51i05kjj7i-codex-0.151.0/bin/.codex-wrapped" = "0.151.0";
    "/nix/store/ndqxkdiqk3krw0xynw43p09q5mr9csk7-codex-0.152.1/bin/codex" = "0.152.1";
    "/nix/store/wv1vgl2264lvq80c2zgxqmqbsm07yj8z-codex-0.153.4/bin/codex" = "0.153.4";
  };
  environment.systemPackages = with pkgs; [
    ipmitool
    # NVIDIA utilities
    nvtopPackages.nvidia
    pciutils
    cudatoolkit
  ];

  # Set mercury as the default user for local login and emergency console
  services.getty.autologinUser = "mercury";

  disko.devices.disk.main.device = "/dev/disk/by-id/nvme-WUS5EA1A1ESP5E3_240420800175";

  # Enable NVIDIA GPU support for compute workloads
  nixpkgs.config.allowUnfree = true;
  hardware.graphics.enable = true;

  # Load NVIDIA driver for Xorg and Wayland
  services.xserver.videoDrivers = ["nvidia"];

  # Load NVIDIA driver for compute
  boot.kernelModules = ["nvidia" "nvidia_modeset" "nvidia_uvm" "nvidia_drm"];
  boot.blacklistedKernelModules = ["nouveau"];

  hardware.nvidia = {
    modesetting.enable = true;
    powerManagement.enable = false;
    powerManagement.finegrained = false;
    open = false;
    nvidiaSettings = false;
    package = config.boot.kernelPackages.nvidiaPackages.production;
  };

  system.stateVersion = "25.05";
}
