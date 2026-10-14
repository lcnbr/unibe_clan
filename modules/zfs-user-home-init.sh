# Shared by the ZFS service and its synthetic regression tests. Do not source
# anything from a user's home while running as root.

zfs_user_home_is_mounted() {
  local user_home=$1 expected_dataset=$2 mount_info mount_target mount_type mount_source extra
  if [[ -L "$user_home" || ! -d "$user_home" ]] ||
    [[ $(readlink -f -- "$user_home") != "$user_home" ]]; then
    echo "Refusing non-directory or symlinked home: $user_home" >&2
    return 1
  fi
  mount_info=$("${ZFS_USER_FINDMNT_BIN:-findmnt}" --noheadings --raw \
    --mountpoint "$user_home" --output TARGET,FSTYPE,SOURCE) || return 1
  read -r mount_target mount_type mount_source extra <<< "$mount_info"
  if [[ "$mount_target" != "$user_home" || "$mount_type" != zfs ||
    "$mount_source" != "$expected_dataset" || -n "$extra" ]]; then
    echo "Refusing home not mounted from $expected_dataset: $user_home" >&2
    return 1
  fi
}

zfs_user_owned_directory() {
  local directory=$1 owner_uid=$2
  if [[ -L "$directory" ]]; then
    echo "Refusing symlinked initialization directory: $directory" >&2
    return 1
  fi
  if [[ -e "$directory" ]]; then
    if [[ ! -d "$directory" || $(stat -c %u -- "$directory") != "$owner_uid" ]]; then
      echo "Refusing foreign-owned or non-directory initialization path: $directory" >&2
      return 1
    fi
    # Existing permissions and contents belong to the user; leave them alone.
    return 0
  fi
  mkdir -m 0700 -- "$directory"
}

zfs_user_home_flake() {
  local username=$1
  printf '{\n  description = "Home Manager configuration for %s";\n' "$username"
  printf '%s\n' \
    '  inputs = {' \
    '    nixpkgs.url = "github:nixos/nixpkgs/nixos-unstable";' \
    '    home-manager.url = "github:nix-community/home-manager";' \
    '    home-manager.inputs.nixpkgs.follows = "nixpkgs";' \
    '  };' \
    '  outputs = { nixpkgs, home-manager, ... }: {'
  printf '    homeConfigurations."%s" = home-manager.lib.homeManagerConfiguration {\n' "$username"
  printf '%s\n' \
    '      pkgs = nixpkgs.legacyPackages.x86_64-linux;' \
    '      modules = [ ./home.nix ];' \
    '    };' \
    '  };' \
    '}'
}

zfs_user_create_file() (
  local destination=$1
  shift
  # Preserve even dangling symlinks and existing preferences; never replace
  # them. noclobber also closes the check/create race for existing entries.
  if [[ -e "$destination" || -L "$destination" ]]; then
    echo "Preserving existing Home Manager entry: $destination"
    return 0
  fi
  set -o noclobber
  "$@" > "$destination" || return 1
  chmod 0644 -- "$destination"
)

zfs_user_seed_home() (
  local username=$1 user_home=$2 expected_dataset=$3 template=$4 owner_uid
  owner_uid=$(id -u "$username") || return 1
  if [[ $(id -u) != "$owner_uid" ]]; then
    echo "Home initialization must run as its owner: $username" >&2
    return 1
  fi
  zfs_user_home_is_mounted "$user_home" "$expected_dataset" || return 1
  if [[ $(stat -c %u -- "$user_home") != "$owner_uid" ]]; then
    echo "Refusing foreign-owned home: $user_home" >&2
    return 1
  fi

  umask 0077
  local relative
  for relative in .config .local .local/share .cache; do
    zfs_user_owned_directory "$user_home/$relative" "$owner_uid" || return 1
  done
  local hm_config="$user_home/.config/home-manager"
  zfs_user_owned_directory "$hm_config" "$owner_uid" || return 1
  if [[ -e "$hm_config/home.nix" || -L "$hm_config/home.nix" ]]; then
    # This includes existing user-selected Home Manager symlinks.
    return 0
  fi
  if [[ ! -r "$template" ]]; then
    echo "Home Manager template unavailable; leaving preferences alone: $template" >&2
    return 0
  fi
  zfs_user_create_file "$hm_config/home.nix" "${ZFS_USER_SED_BIN:-sed}" \
    "s/USERNAME_PLACEHOLDER/$username/g" "$template" || return 1
  zfs_user_create_file "$hm_config/flake.nix" zfs_user_home_flake "$username" || return 1
  zfs_user_create_file "$hm_config/.gitignore" printf '%s\n' result 'result-*'
)

zfs_user_prepare_home() {
  local username=$1 user_home=$2 expected_dataset=$3 dataset_created=$4 template=$5 owner_uid
  zfs_user_home_is_mounted "$user_home" "$expected_dataset" || return 1
  owner_uid=$(id -u "$username") || return 1
  if [[ "$dataset_created" == true ]]; then
    chown "$owner_uid:users" -- "$user_home" || return 1
    chmod 0755 -- "$user_home" || return 1
  elif [[ $(stat -c %u -- "$user_home") != "$owner_uid" ]]; then
    echo "Refusing to change ownership of existing home: $user_home" >&2
    return 1
  fi
  # Drop privileges before inspecting or creating anything inside the home.
  # A concurrent user rename/symlink can never gain root filesystem access.
  "${ZFS_USER_RUNUSER_BIN:-runuser}" --user "$username" -- \
    "${ZFS_USER_BASH_BIN:-bash}" "$ZFS_USER_HELPER_FILE" --seed \
    "$username" "$user_home" "$expected_dataset" "$template"
}

if [[ ${1:-} == --seed ]]; then
  shift
  zfs_user_seed_home "$@" || exit 1
fi
