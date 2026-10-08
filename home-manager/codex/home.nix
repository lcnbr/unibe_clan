{
  config,
  lib,
  pkgs,
  codexUsername,
  codexPackage,
  ...
}: let
  sharedHomeSource = pkgs.writeText "codex-home.nix" (builtins.readFile ./home.nix);
  sharedUsersSource = pkgs.writeText "codex-users.nix" (builtins.readFile ./users.nix);
  configureClaudeRemoteControlSource = pkgs.writeText "configure-claude-remote-control.sh" (builtins.readFile ./configure-claude-remote-control.sh);
  configureClaudeRemoteControl = pkgs.writeShellApplication {
    name = "configure-claude-remote-control";
    runtimeInputs = [pkgs.coreutils pkgs.jq];
    text = builtins.readFile ./configure-claude-remote-control.sh;
  };
  standaloneFlakeSource = pkgs.writeText "codex-flake-${codexUsername}.nix" ''
    {
      description = "Unified Codex Home Manager configuration";

      inputs = {
        nixpkgs.url = "github:nixos/nixpkgs/nixos-unstable";
        home-manager.url = "github:nix-community/home-manager";
        home-manager.inputs.nixpkgs.follows = "nixpkgs";
        codex-nix = {
          url = "github:SecBear/codex-nix";
          inputs.nixpkgs.follows = "nixpkgs";
        };
      };

      outputs = { nixpkgs, home-manager, codex-nix, ... }: {
        homeConfigurations."${codexUsername}" = home-manager.lib.homeManagerConfiguration {
          pkgs = import nixpkgs {
            system = "x86_64-linux";
            config.allowUnfreePredicate = package:
              builtins.elem (nixpkgs.lib.getName package) ["claude-code"];
          };
          modules = [ ./home.nix ];
          extraSpecialArgs = {
            codexUsername = "${codexUsername}";
            codexPackage = codex-nix.packages.x86_64-linux.default;
          };
        };
      };
    }
  '';
  managedHomeManagerFiles = [
    {
      source = sharedHomeSource;
      target = "home.nix";
    }
    {
      source = sharedUsersSource;
      target = "users.nix";
    }
    {
      source = configureClaudeRemoteControlSource;
      target = "configure-claude-remote-control.sh";
    }
    {
      source = standaloneFlakeSource;
      target = "flake.nix";
    }
    {
      source = ./flake.lock;
      target = "flake.lock";
    }
  ];
  allowedUsernames = import ./users.nix;
in {
  assertions = [
    {
      assertion = builtins.elem codexUsername allowedUsernames;
      message = "the shared Codex home module may only be used by its ten fixed itphlies users";
    }
  ];

  home.username = codexUsername;
  home.homeDirectory = "/home/${codexUsername}";
  home.stateVersion = "25.05";

  programs.home-manager.enable = true;

  home.packages =
    (with pkgs; [
      uv
      zellij
      vim
      devenv
      helix
      htop
      tree
      curl
      bat
      fd
      ripgrep
      nixfmt-rfc-style
      nil
      nixd
    ])
    ++ [codexPackage];

  # Home Manager normally links managed files back into the Nix store. A flake
  # cannot follow those out-of-tree links during pure evaluation, so install
  # regular files atomically instead. The identity-neutral home.nix is
  # byte-identical for every account. These per-user files remain a recovery
  # copy; ordinary `nh home switch` uses the editable shared flake under
  # /common/nix/clan. The pinned codex-nix input supplies the same Codex
  # derivation to the host deployment and standalone flake.
  home.activation.installUnifiedCodexHome = lib.hm.dag.entryAfter ["linkGeneration"] ''
    targetDir=${lib.escapeShellArg "${config.xdg.configHome}/home-manager"}
    backupSuffix=.before-codex-unification

    installUnifiedFile() {
      local sourcePath="$1"
      local targetPath="$2"
      local backupPath="$targetPath$backupSuffix"
      local stagedPath="$targetPath.unified-new"

      if [[ -v DRY_RUN ]]; then
        echo "Would install unified Codex config $targetPath"
        return
      fi

      mkdir -p -- "$targetDir"
      if { [[ -e "$targetPath" ]] || [[ -L "$targetPath" ]]; } \
        && ! cmp --quiet "$sourcePath" "$targetPath" \
        && [[ ! -e "$backupPath" ]] \
        && [[ ! -L "$backupPath" ]]; then
        mv -- "$targetPath" "$backupPath"
      fi

      install -m 0644 -T "$sourcePath" "$stagedPath"
      mv -fT -- "$stagedPath" "$targetPath"
    }

    ${lib.concatMapStringsSep "\n" (file: ''
        installUnifiedFile ${lib.escapeShellArg (toString file.source)} "$targetDir/${file.target}"
      '')
      managedHomeManagerFiles}
  '';

  # Keep user settings writable and preserve unrelated preferences. Claude's
  # credentials and workspace-trust/consent state are deliberately unmanaged.
  home.activation.configureClaudeRemoteControl = lib.hm.dag.entryAfter ["linkGeneration"] ''
    if [[ -v DRY_RUN ]]; then
      echo "Would enable Claude Remote Control auto-connect for ${codexUsername}"
    else
      ${lib.getExe configureClaudeRemoteControl} ${lib.escapeShellArg "${config.home.homeDirectory}/.claude"}
    fi
  '';

  programs = {
    claude-code.enable = true;
    git.enable = true;
    gh.enable = true;

    nh = {
      enable = true;
      # The explicit path: URI prevents Nix from treating the enclosing shared
      # checkout as a Git flake, whose metadata is intentionally owner-only.
      homeFlake = "path:/common/nix/clan/home-manager/codex";
    };

    jujutsu.enable = true;
    nix-search-tv.enable = true;
    television.enable = true;
    helix.enable = true;

    fish = {
      enable = true;
      functions.fish_greeting.body = ''
        echo "🔬 ITP@unibe $(hostname) | Welcome $(whoami)!"
        echo ""
        echo "📝 Shared config: /common/nix/clan/home-manager/codex/home.nix"
        echo "🚀 Update: nh home switch"
        echo "🔍 Find packages: nh search <name>"
        echo ""
        echo "💬 Help: https://alphaloop.zulipchat.com/join/5azdr7ob7c3gdozln7vereyr/"
      '';
    };

    bash = {
      enable = true;
      enableCompletion = true;
    };

    starship = {
      enable = true;
      enableFishIntegration = true;
      enableBashIntegration = true;

      settings = {
        add_newline = false;
        format = lib.concatStrings [
          "$all"
          "$fill"
          "$direnv"
          "$shell"
          "$shlvl"
          "$time"
          "$line_break"
          "$directory"
          "$character"
        ];
        fill = {
          disabled = false;
          symbol = " ";
        };
        direnv.disabled = false;
        shell.disabled = false;
        shlvl = {
          disabled = false;
          format = "[$shlvl]($style) levels deep ";
        };
        time.disabled = false;
        username = {
          disabled = false;
          show_always = true;
        };
        hostname.disabled = false;
      };
    };

    direnv = {
      enable = true;
      nix-direnv.enable = true;
    };
  };
}
