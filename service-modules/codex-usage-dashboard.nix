{ inputs, ... }: {
  _class = "clan.service";
  manifest.name = "codex-usage-dashboard";
  manifest.description = "Authenticated dashboard for isolated local Codex account quotas";
  manifest.categories = [
    "Network"
    "System"
  ];
  manifest.readme = builtins.readFile ../packages/codex-usage-dashboard/README.md;

  roles.server = {
    description = "Host the Codex usage dashboard and its per-user collectors";

    perInstance = { ... }: {
      nixosModule =
        {
          config,
          lib,
          pkgs,
          ...
        }:
        let
          codexPackage = inputs.codex-nix.packages.${pkgs.stdenv.hostPlatform.system}.default;
        in
        {
          imports = [
            ../packages/codex-usage-dashboard/nix/module.nix
          ];

          clan.core.vars.generators.codex-dashboard-public-auth = {
            validation.version = 1;
            files = {
              htpasswd = {
                secret = true;
                restartUnits = [ "codex-dashboard-public-proxy.service" ];
              };
              password = {
                secret = true;
                deploy = false;
              };
            };
            runtimeInputs = [
              pkgs.apacheHttpd
              pkgs.openssl
            ];
            script = ''
              password="$(openssl rand -hex 24)"
              printf '%s\n' "$password" > "$out/password"
              printf '%s\n' "$password" |
                htpasswd -niB -C 12 dashboard > "$out/htpasswd"
            '';
          };

          services.codexUsageDashboard = {
            enable = true;
            package = pkgs.callPackage ../packages/codex-usage-dashboard/package.nix { };
            inherit codexPackage;
            expectedCodexVersion = "0.163.0";
            users = lib.attrNames (lib.filterAttrs (_: user: user.isNormalUser or false) config.users.users);
            expectedAnchors = {
              codex-dummy-0 = "localunitarity@gmail.com";
              codex-dummy-1 = "localunitarity+1@gmail.com";
              codex-dummy-2 = "localunitarity+2@gmail.com";
              codex-dummy-3 = "localunitarity+3@gmail.com";
              codex-dummy-4 = "localunitarity+4@gmail.com";
              codex-dummy-5 = "localunitarity+5@gmail.com";
            };
            # Per-user child datasets are created and mounted by this host's
            # ZFS management unit. Prepare `.codex` only after it completes.
            homePreparationRequires = [ "zfs-user-datasets.service" ];
            listen = "127.0.0.1:8787";
            allowedHosts = [ "itphlies.tailb3264.ts.net" ];

            # Reuse the existing OAuth login; the optional worker has its own
            # private state and cannot reach dashboard runtime sockets.
            notices = {
              enable = true;
              user = "lcnbr";
            };

            publicAccess = {
              enable = true;
              hostname = "itphlies.tailb3264.ts.net";
              proxyPort = 8788;
              funnelPort = 10000;
              htpasswdFile = config.clan.core.vars.generators.codex-dashboard-public-auth.files.htpasswd.path;
            };

            # Tailscale is already owned by the Clan tailscale service.
            tailscale.enable = false;
          };
        };
    };
  };
}
