{
  config,
  pkgs,
  lib,
  ...
}: let
  userData = import config.unibe.userListFile;
in {
  # This module sets up Home Manager configurations for all users
  # User creation is handled by machine configurations

  # Create activation script that runs after user creation
  system.activationScripts.setupUserHomes = {
    text = ''
      echo "Setting up Home Manager configurations for all users..."

      # Reuse the owner-only starter writer used by the ZFS service. Never
      # write through user-selected symlinks or recursively reset permissions.
      source ${./zfs-user-home-init.sh}
      export ZFS_USER_SED_BIN=${pkgs.gnused}/bin/sed

      ${lib.concatMapStringsSep "\n" (userSpec: ''
                    USER_NAME="${userSpec.name}"
                    USER_HOME="/home/$USER_NAME"

                    # The helper preserves every existing Home Manager file;
                    # only a missing starter is initialized, as its owner.
                    if [ -d "$USER_HOME" ] && id "$USER_NAME" >/dev/null 2>&1; then
                      ${pkgs.util-linux}/bin/runuser --user "$USER_NAME" -- \
                        ${pkgs.bash}/bin/bash ${./zfs-user-home-init.sh} \
                        --seed-standalone "$USER_NAME" "$USER_HOME" \
                        /etc/home-manager-templates/default-standalone-home.nix || exit 1
                    fi
        '')
        userData.users}

      echo "Home Manager setup complete!"
    '';
    deps = ["users" "etc"];
  };

  # Removed profile.d script to prevent duplication - using only bash interactiveShellInit

  # Create bashrc hook for interactive shells
  programs.bash.interactiveShellInit = ''
    # Show Home Manager greeting if config exists but not activated
    if [[ -f ~/.config/home-manager/home.nix ]]; then
      if ! home-manager generations &>/dev/null || [[ "$(home-manager generations 2>/dev/null | wc -l)" -eq 0 ]]; then
        echo ""
        sed "s/\$(hostname)/$(hostname)/g; s/\$(whoami)/$(whoami)/g" /etc/home-manager-templates/greeting.txt
        echo ""
      fi
    fi
  '';

  # Also create Fish-specific greeting
  programs.fish.interactiveShellInit = ''
    # Override fish_greeting function to replace default Fish welcome message
    if test -f ~/.config/home-manager/home.nix
      # Show Home Manager greeting if config exists but not activated
      if not home-manager generations >/dev/null 2>&1; or test (home-manager generations 2>/dev/null | wc -l) -eq 0
        function fish_greeting
          echo ""
          sed "s/\\\$(hostname)/"(hostname)"/g; s/\\\$(whoami)/"(whoami)"/g" /etc/home-manager-templates/greeting.txt
          echo ""
        end
      end
    end
  '';

  # Universal MOTD as fallback - shows same message as interactive greeting
  environment.etc."motd".source = ../home-manager-templates/greeting.txt;

  # Make sure home-manager is available for users
  environment.systemPackages = with pkgs; [
    home-manager
    # Debug script to check greeting conditions
    (pkgs.writeShellScriptBin "check-hm-greeting" ''
      echo "=== Home Manager Greeting Debug ==="
      echo "User: $(whoami)"
      echo "Home: $HOME"
      echo "Shell: $SHELL"
      echo ""

      if [ -f ~/.config/home-manager/home.nix ]; then
        echo "✅ Home Manager config exists"
      else
        echo "❌ Home Manager config missing"
      fi

      if home-manager generations &>/dev/null && [[ "$(home-manager generations 2>/dev/null | wc -l)" -gt 0 ]]; then
        echo "✅ Home Manager is activated ($(home-manager generations | wc -l) generations)"
      else
        echo "❌ Home Manager not activated yet"
      fi

      echo ""
      if [[ -f ~/.config/home-manager/home.nix ]] && ! home-manager generations &>/dev/null; then
        echo "Greeting should show: YES"
      else
        echo "Greeting should show: NO"
      fi
      echo ""
      echo "To manually test the greeting logic:"
      echo "  Fish: source /etc/fish/config.fish"
      echo "  Bash: Start a new bash session (no profile.d script anymore)"
      echo "  Debug: The greeting uses bash interactiveShellInit only"
    '')
  ];

  # Enable fish shell system-wide (users can override in their home-manager config)
  programs.fish.enable = true;
  programs.bash.enable = true;
}
