{
  description = "Unibe Clan";

  inputs = {
    nixpkgs.url = "github:nixos/nixpkgs?ref=nixos-unstable";
    home-manager.url = "github:nix-community/home-manager";
    home-manager.inputs.nixpkgs.follows = "nixpkgs";
    zen-browser.url = "github:0xc000022070/zen-browser-flake";

    nixos-cosmic.url = "github:lilyinstarlight/nixos-cosmic";
    # New flake-parts input
    flake-parts.url = "github:hercules-ci/flake-parts";
    flake-parts.inputs.nixpkgs-lib.follows = "nixpkgs";
    codex-nix = {
      url = "github:SecBear/codex-nix";
      inputs.nixpkgs.follows = "nixpkgs";
      inputs.flake-parts.follows = "flake-parts";
    };
    impermanence.url = "github:nix-community/impermanence";
    cargo-dyndrv = {
      url = "github:lcnbr/cargo-dyndrv/d9a088bff32c7adaacf140160a26cd655b8dcfbc";
      inputs.nixpkgs.follows = "nixpkgs";
    };
    clan-core = {
      url = "git+https://git.clan.lol/clan/clan-core";
      inputs.nixpkgs.follows = "nixpkgs"; # Needed if your configuration uses nixpkgs unstable.
      # New
      inputs.flake-parts.follows = "flake-parts";
    };
  };

  outputs = inputs @ {
    flake-parts,
    clan-core,
    impermanence,
    home-manager,
    nixos-cosmic,
    ...
  }:
    flake-parts.lib.mkFlake {inherit inputs;} ({
      self,
      pkgs,
      ...
    }: {
      # We define our own systems below. you can still use this to add system specific outputs to your flake.
      # See: https://flake.parts/getting-started
      systems = [
        "x86_64-linux"
        "aarch64-linux"
        "x86_64-darwin"
        "aarch64-darwin"
      ];

      # import clan-core modules
      imports = [
        clan-core.flakeModules.default
      ];
      # Define your clan
      # See: https://docs.clan.lol/reference/nix-api/buildclan/
      clan = {
        # Clan wide settings. (Required)
        meta.name = "unibe-clan"; # Ensure to choose a unique name.

        modules.resstore = import ./service-modules/resstore.nix;
        modules.tailscale = import ./service-modules/tailscale.nix;
        modules.amp-runner = import ./service-modules/amp-runner.nix;
        modules.nixci-cache = import ./service-modules/nixci-cache.nix;
        modules.cargo-dyndrv-store = import ./service-modules/cargo-dyndrv-store.nix {
          inherit inputs;
        };
        modules.codex-usage-dashboard = import ./service-modules/codex-usage-dashboard.nix {
          inherit inputs;
        };

        inventory.instances.resstore = {
          module = {
            name = "resstore";
            input = "self";
          };
          roles.client.machines.itphlies.settings.members = [
            "lcnbr"
            "kaapo"
            "nfink"
            "vhirschi"
            "ben"
            "cedric"
            "codex-1"
            "codex-2"
            "codex-3"
            "codex-4"
          ];
        };

        inventory.instances.tailscale = {
          module = {
            name = "tailscale";
            input = "self";
          };

          roles.peer.machines.itpbowser = {};
          roles.peer.machines.itpmario = {};
          roles.peer.machines.itppeach = {};
          roles.peer.machines.itphlies = {};
        };

        inventory.instances.amp-runner = {
          module = {
            name = "amp-runner";
            input = "self";
          };
          roles.host.machines.itphlies = { };
        };

        inventory.instances.cargo-dyndrv-store = {
          module = {
            name = "cargo-dyndrv-store";
            input = "self";
          };
          roles.default.machines.itphlies = {};
        };

        inventory.instances.nixci-cache = {
          module = {
            name = "nixci-cache";
            input = "self";
          };

          roles.client.machines.itpbowser = {};
          roles.client.machines.itpmario = {};
          roles.client.machines.itppeach = {};
          roles.client.machines.itphlies = {};
        };

        inventory.instances.codex-usage-dashboard = {
          module = {
            name = "codex-usage-dashboard";
            input = "self";
          };

          roles.server.machines.itphlies = {};
        };

        machines = {
          itpbowser = {
            imports = [
              ./machines/itpbowser/configuration.nix
              home-manager.nixosModules.home-manager
            ];
            nixpkgs.hostPlatform = "x86_64-linux";
          };

          itpmario = {
            imports = [
              ./machines/itpmario/configuration.nix
              home-manager.nixosModules.home-manager
            ];
            nixpkgs.hostPlatform = "x86_64-linux";
          };

          itppeach = {
            imports = [
              ./machines/itppeach/configuration.nix
              home-manager.nixosModules.home-manager
            ];
            nixpkgs.hostPlatform = "x86_64-linux";
          };

          itphlies = {
            imports = [
              ./machines/itphlies/configuration.nix
              home-manager.nixosModules.home-manager
            ];
            nixpkgs.hostPlatform = "x86_64-linux";
            home-manager.extraSpecialArgs.codexPackage =
              inputs.codex-nix.packages.x86_64-linux.default;
          };
        };
      };

      perSystem = {
        lib,
        pkgs,
        system,
        ...
      }: {
        packages = {
          tailscale-policy-check = import ./tailscale/package.nix { inherit pkgs; };
        } // lib.optionalAttrs pkgs.stdenv.hostPlatform.isLinux (
          {
            codex-usage-dashboard =
              pkgs.callPackage ./packages/codex-usage-dashboard/package.nix {};
          }
          // lib.optionalAttrs (system == "x86_64-linux") {
            codex-cli = inputs.codex-nix.packages.${system}.default;
            amp-cli = import ./packages/amp/package.nix { inherit pkgs; };
          }
        );

        checks = {
          tailscale-policy = (import ./tailscale/package.nix { inherit pkgs; }).tests.policy;
        } // lib.optionalAttrs pkgs.stdenv.hostPlatform.isLinux (
          {
            codex-usage-dashboard =
              pkgs.callPackage ./packages/codex-usage-dashboard/package.nix {};
            codex-usage-dashboard-module = import ./packages/codex-usage-dashboard/nix/module-test.nix {
              nixpkgs = inputs.nixpkgs;
              inherit system;
            };
            codex-context-size =
              (pkgs.callPackage ./home-manager/codex/context-size-package.nix {}).tests.context-size;
            codex-agent-limit =
              (pkgs.callPackage ./home-manager/codex/agent-limit-package.nix {}).tests.agent-limit;
            codex-agent-limit-module = import ./modules/tests/codex-agent-limit-module-test.nix { inherit pkgs; };
            zfs-user-home-init = import ./modules/tests/zfs-user-home-init-test.nix { inherit pkgs; };
            cargo-build-cache-home-manager = import ./home-manager/codex/tests/cargo-build-cache-test.nix {
              inherit pkgs;
              home-manager = inputs.home-manager;
            };
            cargo-build-cache-init = import ./modules/tests/cargo-build-cache-init-test.nix { inherit pkgs; };
            cargo-build-cache-session = import ./modules/tests/cargo-build-cache-session-test.nix { inherit pkgs; };
            cargo-cache-prune = import ./modules/tests/cargo-cache-prune-test.nix { inherit pkgs; };
            cargo-cache-pruning-module = import ./modules/tests/cargo-cache-pruning-module-test.nix { inherit pkgs; };
          }
          // lib.optionalAttrs (system == "x86_64-linux") {
            codex-cli = inputs.codex-nix.packages.${system}.default;
            amp-cli = import ./packages/amp/package.nix { inherit pkgs; };
            amp-runner-module = import ./modules/tests/amp-runner-module-test.nix { inherit pkgs; };
            amp-runner-launcher = import ./modules/tests/amp-runner-launcher-test.nix { inherit pkgs; };
            home-manager-starter = import ./home-manager-templates/tests/default-home-test.nix {
              inherit pkgs;
              home-manager = inputs.home-manager;
              codexPackage = inputs.codex-nix.packages.${system}.default;
            };
          }
        );

        devShells.default = pkgs.mkShell {
          packages = [
            clan-core.packages.${system}.clan-cli
            pkgs.nil
            pkgs.nixd
            pkgs.alejandra
            pkgs.just
          ];
          shellHook = ''
            export NIX_PATH=""
          '';
        };
      };
    });
}
