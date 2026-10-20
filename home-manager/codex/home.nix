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
  claudePackageSource = pkgs.writeText "claude-code.nix" (builtins.readFile ./claude-code.nix);
  claudeManifestSource = pkgs.writeText "claude-code-manifest.json" (builtins.readFile ./claude-code-manifest.json);
  cargoBuildCacheSource = pkgs.writeText "cargo-build-cache.nix" (builtins.readFile ./cargo-build-cache.nix);
  configureClaudeRemoteControlSource = pkgs.writeText "configure-claude-remote-control.sh" (builtins.readFile ./configure-claude-remote-control.sh);
  configureClaudeRemoteControl = pkgs.writeShellApplication {
    name = "configure-claude-remote-control";
    runtimeInputs = [pkgs.coreutils pkgs.jq];
    text = builtins.readFile ./configure-claude-remote-control.sh;
  };
  claudeRemoteControlLauncher = pkgs.writeShellApplication {
    name = "claude-remote-control-launcher";
    runtimeInputs = [pkgs.util-linux pkgs.coreutils];
    text = ''
      # Check the actual inherited cwd as well as the public pathname. /common
      # is shared; never start in a symlink or another account's replacement.
      if [[ -L /common/claude || ! -d /common/claude || ! -O /common/claude \
        || ! -O . || "$(pwd -P)" != /common/claude ]]; then
        echo "Claude workspace must be a real directory owned by this account" >&2
        exit 1
      fi
      claude_workspace_mode=$(stat --format '%a' .)
      if (( (8#$claude_workspace_mode & 077) != 0 )); then
        echo "Claude workspace must not be accessible to other accounts" >&2
        exit 1
      fi
      # The home is mounted by an imperative ZFS helper. Do not create auth or
      # session files in the parent filesystem if that mount is unavailable.
      if [[ "$(findmnt --noheadings --output SOURCE --mountpoint ${lib.escapeShellArg config.home.homeDirectory})" \
        != ${lib.escapeShellArg "zroot/local/home/${codexUsername}"} ]]; then
        echo "Claude requires the account's ZFS home to be mounted" >&2
        exit 1
      fi
      if [[ "$(findmnt --noheadings --output SOURCE --mountpoint /common)" != zroot/local/common ]]; then
        echo "Claude requires the ZFS common workspace volume to be mounted" >&2
        exit 1
      fi
      exec ${lib.getExe config.programs.claude-code.package} remote-control \
        --name itphlies-codex --spawn same-dir --capacity 32 --permission-mode default
    '';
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
      source = cargoBuildCacheSource;
      target = "cargo-build-cache.nix";
    }
    {
      source = sharedHomeSource;
      target = "home.nix";
    }
    {
      source = sharedUsersSource;
      target = "users.nix";
    }
    {
      source = claudePackageSource;
      target = "claude-code.nix";
    }
    {
      source = claudeManifestSource;
      target = "claude-code-manifest.json";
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
  imports = [ ./cargo-build-cache.nix ];

  assertions = [
    {
      assertion = builtins.elem codexUsername allowedUsernames;
      message = "the shared Codex home module may only be used by its configured itphlies accounts";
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
  # byte-identical for every account. Ordinary `nh home switch` uses these
  # deployed local files, retaining this policy without reading another dirty
  # shared worktree. Host deployments still update every account centrally.
  # Both entrypoints use the same pinned Codex derivation.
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

  # Only codex has opted into a boot-persistent server and chosen a workspace.
  # Other accounts retain the interactive auto-connect preference only.
  systemd.user.services.claude-remote-control = lib.mkIf (codexUsername == "codex") {
    Unit = {
      Description = "Claude Remote Control for codex in /common/claude";
      ConditionPathIsDirectory = "/common/claude";
      ConditionPathIsMountPoint = [config.home.homeDirectory "/common"];
      StartLimitIntervalSec = 300;
      StartLimitBurst = 3;
      # CLI upgrades must not terminate active remote sessions. A deliberate
      # service restart picks up the newly installed binary when convenient.
      "X-SwitchMethod" = "keep-old";
    };
    Service = {
      Type = "simple";
      WorkingDirectory = "/common/claude";
      ExecStart = lib.getExe claudeRemoteControlLauncher;
      Environment = ["PATH=${config.home.profileDirectory}/bin:/run/wrappers/bin:/run/current-system/sw/bin"];
      Restart = "on-failure";
      RestartSec = 30;
      TimeoutStopSec = 30;
      KillMode = "control-group";
      UMask = "0077";
      StandardInput = "null";
      StandardOutput = "journal";
      StandardError = "journal";
    };
    Install.WantedBy = ["default.target"];
  };

  programs = {
    claude-code = {
      enable = true;
      package = import ./claude-code.nix pkgs;
    };
    git.enable = true;
    gh.enable = true;

    nh = {
      enable = true;
      # Use the self-contained deployed flake, not an unrelated/older shared
      # worktree. The explicit path URI also avoids enclosing Git metadata.
      homeFlake = "path:${config.xdg.configHome}/home-manager";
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
        echo "📝 Deployed home config: ~/.config/home-manager/home.nix"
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
