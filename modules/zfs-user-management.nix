{
  config,
  lib,
  pkgs,
  ...
}: let
  userData = import config.unibe.userListFile;
  sharedMounts = lib.filter (lib.hasPrefix "/shared/")
    (map (fs: fs.mountPoint) (builtins.attrValues config.fileSystems));
  sharedCleanupGuard = ''
    isUserSharedDirectory() {
      local path=$1 mount
      for mount in /shared/deleted-users ${lib.escapeShellArgs sharedMounts}; do
        if [[ "$mount" == "$path" || "$mount" == "$path/"* ]]; then
          return 1
        fi
      done
      # A mount from the previous generation can still be active during a switch.
      if ${pkgs.util-linux}/bin/findmnt --kernel --nocanonicalize --mountpoint "$path" >/dev/null; then
        return 1
      fi
      [[ ! -L "$path" && -d "$path" ]]
    }
  '';
in {
  # ZFS configuration
  boot.supportedFilesystems = ["zfs"];
  boot.zfs.devNodes = "/dev/disk/by-id";
  boot.zfs.forceImportRoot = false;

  # Required packages for ZFS user management
  environment.systemPackages = [
    pkgs.zfs
    pkgs.rsync
    pkgs.gnused
    pkgs.acl
  ];

  # Ensure the directory structure persists
  systemd.tmpfiles.rules = let
    userDirRules = builtins.concatStringsSep "\n" (map (user: ''
        d /shared/${user.name} 0750 ${user.name} users -
      '')
      userData.users);
  in [
    "d /common 2775 root users -"
    "d /shared 0755 root root -"
    "d /shared/deleted-users 0700 root wheel -"
    userDirRules
  ];

  system.activationScripts.commonVolumePermissions = {
    text = ''
      if [[ -d /common ]]; then
        chown root:users /common
        chmod 2775 /common
        ${pkgs.acl}/bin/setfacl -m g:users:rwx /common
        ${pkgs.acl}/bin/setfacl -m d:g:users:rwx /common
        ${pkgs.acl}/bin/setfacl -m d:o::rx /common
      fi
    '';
    deps = ["users" "groups"];
  };

  # Activation script to clean up orphaned shared directories immediately during deployment
  system.activationScripts.cleanupOrphanedSharedDirs = {
    text = ''
      ${sharedCleanupGuard}
      echo "Checking for orphaned shared directories during activation..."

      # Get current list of configured users
      CONFIGURED_USERS=(${builtins.concatStringsSep " " (map (u: u.name) userData.users)})

      # Check existing shared directories
      if [[ -d /shared ]]; then
        for shared_dir in /shared/*; do
          if isUserSharedDirectory "$shared_dir"; then
            dir_name=$(basename "$shared_dir")

            # Check if this user is still configured
            user_found=false
            for configured_user in "''${CONFIGURED_USERS[@]}"; do
              if [[ "$dir_name" == "$configured_user" ]]; then
                user_found=true
                break
              fi
            done

            # If user not found in configuration, clean up their shared directory
            if [[ "$user_found" == "false" ]]; then
              echo "Activation cleanup: Orphaned shared directory found: /shared/$dir_name"

              TIMESTAMP=$(date +%Y%m%d-%H%M%S)

              # Create backup of shared directory content if it exists and has files
              if [[ "$(ls -A "/shared/$dir_name" 2>/dev/null)" ]]; then
                SHARED_BACKUP_DIR="/shared/deleted-users/$dir_name-shared-$TIMESTAMP"
                echo "Activation cleanup: Backing up shared directory content to $SHARED_BACKUP_DIR"
                if mkdir -p "$SHARED_BACKUP_DIR" 2>/dev/null; then
                  ${pkgs.rsync}/bin/rsync -av "/shared/$dir_name/" "$SHARED_BACKUP_DIR/" || echo "Shared directory backup failed"
                  chown -R root:wheel "$SHARED_BACKUP_DIR" 2>/dev/null || true
                  chmod -R 700 "$SHARED_BACKUP_DIR" 2>/dev/null || true
                fi
              fi

              # Remove the shared directory
              rm -rf "/shared/$dir_name" || echo "Warning: Could not remove shared directory /shared/$dir_name"
              echo "Activation cleanup: Successfully removed orphaned shared directory for user $dir_name"
            fi
          fi
        done
      fi

      echo "Activation cleanup of shared directories completed"
    '';
    deps = ["users" "groups"];
  };

  # ZFS user dataset management service
  systemd.services.zfs-user-datasets = {
    description = "Manage ZFS datasets for users";
    wantedBy = ["multi-user.target"];
    after = ["zfs-import.target" "local-fs.target"];
    wants = ["zfs-import.target"];
    # Run on every system activation to ensure cleanup happens
    restartIfChanged = true;

    script = ''
      # Verify the exact home mount before writes, then initialize missing
      # entries as their owner. Existing private modes and contents are not
      # recursively rewritten during an additive account deployment.
      source ${./zfs-user-home-init.sh}
      export ZFS_USER_HELPER_FILE=${./zfs-user-home-init.sh}
      export ZFS_USER_FINDMNT_BIN=${pkgs.util-linux}/bin/findmnt
      export ZFS_USER_RUNUSER_BIN=${pkgs.util-linux}/bin/runuser
      export ZFS_USER_BASH_BIN=${pkgs.bash}/bin/bash
      export ZFS_USER_SED_BIN=${pkgs.gnused}/bin/sed

      ${sharedCleanupGuard}
      # Check if ZFS pool exists
      if ${pkgs.zfs}/bin/zfs list zroot/local/home >/dev/null 2>&1; then
        echo "Managing per-user ZFS datasets..."

        # Get current list of configured users
        CONFIGURED_USERS=(${builtins.concatStringsSep " " (map (u: u.name) userData.users)})

        # Get existing user datasets
        EXISTING_DATASETS=$(${pkgs.zfs}/bin/zfs list -H -o name -r zroot/local/home | grep "^zroot/local/home/[^/]*$" | sed 's|zroot/local/home/||' || true)

        # Create datasets for new users
        ${builtins.concatStringsSep "\n" (map (user: ''
                    # Check if user exists in system before proceeding
                    if ! id ${user.name} >/dev/null 2>&1; then
                      echo "User ${user.name} does not exist; refusing home initialization"
                      exit 1
                    fi

                    DATASET_CREATED=false
                    if ! ${pkgs.zfs}/bin/zfs list zroot/local/home/${user.name} >/dev/null 2>&1; then
                      echo "Creating ZFS dataset for user ${user.name}..."
                      ${pkgs.zfs}/bin/zfs create -o refquota=50G -o compression=lz4 -o mountpoint=/home/${user.name} zroot/local/home/${user.name} || {
                        echo "Failed to create dataset for ${user.name}"
                        exit 1
                      }
                      DATASET_CREATED=true
                    fi

                    if ! zfs_user_prepare_home ${user.name} /home/${user.name} \
                      zroot/local/home/${user.name} "$DATASET_CREATED" \
                      /etc/home-manager-templates/default-standalone-home.nix; then
                      echo "Refusing unsafe home initialization for ${user.name}"
                      exit 1
                    fi
        '')
        userData.users)}

        # Handle user deletion - backup and remove datasets for users no longer configured
        for existing_user in $EXISTING_DATASETS; do
          user_found=false
          for configured_user in "''${CONFIGURED_USERS[@]}"; do
            if [ "$existing_user" = "$configured_user" ]; then
              user_found=true
              break
            fi
          done

          if [ "$user_found" = "false" ] && [ -n "$existing_user" ]; then
            echo "User $existing_user is no longer configured, handling cleanup..."

            # Create backup snapshot before deletion
            TIMESTAMP=$(date +%Y%m%d-%H%M%S)
            SNAPSHOT_NAME="zroot/local/home/$existing_user@deleted-$TIMESTAMP"

            echo "Creating backup snapshot: $SNAPSHOT_NAME"
            if ${pkgs.zfs}/bin/zfs snapshot "$SNAPSHOT_NAME"; then
              echo "Backup snapshot created successfully"

              # Optional: Export user data to /shared/deleted-users for additional backup
              BACKUP_DIR="/shared/deleted-users/$existing_user-$TIMESTAMP"
              if mkdir -p "$BACKUP_DIR" 2>/dev/null; then
                echo "Creating additional backup in $BACKUP_DIR"
                ${pkgs.rsync}/bin/rsync -av "/home/$existing_user/" "$BACKUP_DIR/" || echo "Additional backup failed, but snapshot exists"
                chown -R root:wheel "$BACKUP_DIR" 2>/dev/null || true
                chmod -R 700 "$BACKUP_DIR" 2>/dev/null || true
              fi

              # Unmount and destroy the dataset (with snapshots)
              echo "Removing ZFS dataset for deleted user: $existing_user"
              ${pkgs.zfs}/bin/zfs unmount "zroot/local/home/$existing_user" 2>/dev/null || true
              if ${pkgs.zfs}/bin/zfs destroy -r "zroot/local/home/$existing_user"; then
                echo "Successfully removed dataset for user $existing_user"
                echo "All snapshots for $existing_user were also removed"

                # Clean up the empty mountpoint directory
                if [ -d "/home/$existing_user" ]; then
                  echo "Removing empty mountpoint directory: /home/$existing_user"
                  rm -rf "/home/$existing_user" || echo "Warning: Could not remove mountpoint directory"
                fi

                # Clean up shared directory for the deleted user
                SHARED_DIR="/shared/$existing_user"
                if isUserSharedDirectory "$SHARED_DIR"; then
                  echo "Backing up and removing shared directory: $SHARED_DIR"

                  # Create backup of shared directory content if it exists and has files
                  if [ "$(ls -A "$SHARED_DIR" 2>/dev/null)" ]; then
                    SHARED_BACKUP_DIR="/shared/deleted-users/$existing_user-shared-$TIMESTAMP"
                    echo "Backing up shared directory content to $SHARED_BACKUP_DIR"
                    if mkdir -p "$SHARED_BACKUP_DIR" 2>/dev/null; then
                      ${pkgs.rsync}/bin/rsync -av "$SHARED_DIR/" "$SHARED_BACKUP_DIR/" || echo "Shared directory backup failed"
                      chown -R root:wheel "$SHARED_BACKUP_DIR" 2>/dev/null || true
                      chmod -R 700 "$SHARED_BACKUP_DIR" 2>/dev/null || true
                    fi
                  fi

                  # Remove the shared directory
                  rm -rf "$SHARED_DIR" || echo "Warning: Could not remove shared directory $SHARED_DIR"
                  echo "Successfully removed shared directory for user $existing_user"
                fi
              else
                echo "Failed to destroy dataset for user $existing_user"
              fi
            else
              echo "Failed to create backup snapshot, keeping dataset for safety"
            fi
          fi
        done

        # Also check for orphaned shared directories (not tied to ZFS datasets)
        echo "Checking for orphaned shared directories..."
        if [[ -d /shared ]]; then
          for shared_dir in /shared/*; do
            if isUserSharedDirectory "$shared_dir"; then
              dir_name=$(basename "$shared_dir")

              # Check if this user is still configured
              user_found=false
              for configured_user in "''${CONFIGURED_USERS[@]}"; do
                if [[ "$dir_name" == "$configured_user" ]]; then
                  user_found=true
                  break
                fi
              done

              # If user not found in configuration, clean up their shared directory
              if [[ "$user_found" == "false" ]]; then
                echo "Orphaned shared directory found: /shared/$dir_name, cleaning up..."

                TIMESTAMP=$(date +%Y%m%d-%H%M%S)

                # Create backup of shared directory content if it exists and has files
                if [[ "$(ls -A "/shared/$dir_name" 2>/dev/null)" ]]; then
                  SHARED_BACKUP_DIR="/shared/deleted-users/$dir_name-shared-$TIMESTAMP"
                  echo "Backing up shared directory content to $SHARED_BACKUP_DIR"
                  if mkdir -p "$SHARED_BACKUP_DIR" 2>/dev/null; then
                    ${pkgs.rsync}/bin/rsync -av "/shared/$dir_name/" "$SHARED_BACKUP_DIR/" || echo "Shared directory backup failed"
                    chown -R root:wheel "$SHARED_BACKUP_DIR" 2>/dev/null || true
                    chmod -R 700 "$SHARED_BACKUP_DIR" 2>/dev/null || true
                  fi
                fi

                # Remove the shared directory
                rm -rf "/shared/$dir_name" || echo "Warning: Could not remove shared directory /shared/$dir_name"
                echo "Successfully removed orphaned shared directory for user $dir_name"
              fi
            fi
          done
        fi
      else
        echo "ZFS dataset zroot/local/home not found, skipping ZFS dataset management"

        # Still check for orphaned shared directories even without ZFS
        echo "Checking for orphaned shared directories (non-ZFS mode)..."
        if [[ -d /shared ]]; then
          for shared_dir in /shared/*; do
            if isUserSharedDirectory "$shared_dir"; then
              dir_name=$(basename "$shared_dir")

              # Check if this user is still configured
              user_found=false
              for configured_user in "''${CONFIGURED_USERS[@]}"; do
                if [[ "$dir_name" == "$configured_user" ]]; then
                  user_found=true
                  break
                fi
              done

              # If user not found in configuration, clean up their shared directory
              if [[ "$user_found" == "false" ]]; then
                echo "Orphaned shared directory found: /shared/$dir_name, cleaning up..."

                TIMESTAMP=$(date +%Y%m%d-%H%M%S)

                # Create backup of shared directory content if it exists and has files
                if [[ "$(ls -A "/shared/$dir_name" 2>/dev/null)" ]]; then
                  SHARED_BACKUP_DIR="/shared/deleted-users/$dir_name-shared-$TIMESTAMP"
                  echo "Backing up shared directory content to $SHARED_BACKUP_DIR"
                  if mkdir -p "$SHARED_BACKUP_DIR" 2>/dev/null; then
                    ${pkgs.rsync}/bin/rsync -av "/shared/$dir_name/" "$SHARED_BACKUP_DIR/" || echo "Shared directory backup failed"
                    chown -R root:wheel "$SHARED_BACKUP_DIR" 2>/dev/null || true
                    chmod -R 700 "$SHARED_BACKUP_DIR" 2>/dev/null || true
                  fi
                fi

                # Remove the shared directory
                rm -rf "/shared/$dir_name" || echo "Warning: Could not remove shared directory /shared/$dir_name"
                echo "Successfully removed orphaned shared directory for user $dir_name"
              fi
            fi
          done
        fi
      fi
    '';

    serviceConfig = {
      Type = "oneshot";
      RemainAfterExit = true;
      User = "root";
    };
  };

  # Automatic cleanup of old deleted-user snapshots (older than 30 days)
  systemd.services.cleanup-deleted-user-snapshots = {
    description = "Cleanup old deleted-user ZFS snapshots";
    script = ''
      echo "Cleaning up deleted-user snapshots older than 30 days..."

      # Find and destroy snapshots older than 30 days
      CUTOFF_DATE=$(date -d '30 days ago' +%Y%m%d)

      ${pkgs.zfs}/bin/zfs list -H -o name -t snapshot | grep '@deleted-' | while read -r snapshot; do
        # Extract timestamp from snapshot name (format: @deleted-YYYYMMDD-HHMMSS)
        if [[ "$snapshot" =~ @deleted-([0-9]{8})-[0-9]{6}$ ]]; then
          SNAPSHOT_DATE="''${BASH_REMATCH[1]}"

          # Compare dates (simple string comparison works for YYYYMMDD format)
          if [[ "$SNAPSHOT_DATE" < "$CUTOFF_DATE" ]]; then
            echo "Destroying old snapshot: $snapshot"
            ${pkgs.zfs}/bin/zfs destroy "$snapshot" || echo "Failed to destroy $snapshot"
          fi
        fi
      done

      echo "Snapshot cleanup completed"
    '';
    serviceConfig = {
      Type = "oneshot";
      User = "root";
    };
  };

  # Run snapshot cleanup daily at 2 AM
  systemd.timers.cleanup-deleted-user-snapshots = {
    wantedBy = ["timers.target"];
    timerConfig = {
      OnCalendar = "daily";
      RandomizedDelaySec = "1h";
      Persistent = true;
    };
  };

  # Cleanup old file backups in /shared/deleted-users (older than 90 days)
  systemd.services.cleanup-deleted-user-files = {
    description = "Cleanup old deleted-user file backups";
    script = ''
      echo "Cleaning up deleted-user file backups older than 90 days..."

      if [[ -d /shared/deleted-users ]]; then
        # Find and remove directories older than 90 days
        find /shared/deleted-users -maxdepth 1 -type d -name "*-20[0-9][0-9][0-9][0-9][0-9][0-9]-*" -mtime +90 -exec rm -rf {} \; -print | while read -r dir; do
          echo "Removed old backup directory: $dir"
        done
      fi

      echo "File backup cleanup completed"
    '';
    serviceConfig = {
      Type = "oneshot";
      User = "root";
    };
  };

  # Run file backup cleanup weekly on Sunday at 3 AM
  systemd.timers.cleanup-deleted-user-files = {
    wantedBy = ["timers.target"];
    timerConfig = {
      OnCalendar = "Sun *-*-* 03:00:00";
      RandomizedDelaySec = "1h";
      Persistent = true;
    };
  };
}
