# Shared by the home initialization services and synthetic regression tests.
# Do not source anything from a user's home while running as root.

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
  local username=$1 template=$2
  "${ZFS_USER_SED_BIN:-sed}" "s/USERNAME_PLACEHOLDER/$username/g" "$template"
}

zfs_user_home_templates_available() {
  local template=$1 template_directory asset
  template_directory=$(dirname -- "$template")
  # Validate the complete immutable starter before creating anything in a
  # home. In particular, home.nix must not be installed without its package
  # arguments, locked inputs, and Claude package definition.
  for asset in "$template" \
    "$template_directory/default-standalone-flake.nix" \
    "$template_directory/default-standalone-flake.lock" \
    "$template_directory/claude-code.nix" \
    "$template_directory/claude-code-manifest.json" \
    "$template_directory/cargo-build-cache.nix"; do
    if [[ ! -f "$asset" || ! -r "$asset" ]]; then
      echo "Home Manager starter asset unavailable; leaving home unchanged: $asset" >&2
      return 1
    fi
  done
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

zfs_user_seed_standalone_home() (
  local username=$1 user_home=$2 template=$3 owner_uid
  owner_uid=$(id -u "$username") || return 1
  if [[ $(id -u) != "$owner_uid" ]]; then
    echo "Home initialization must run as its owner: $username" >&2
    return 1
  fi
  if [[ -L "$user_home" || ! -d "$user_home" ]] ||
    [[ $(readlink -f -- "$user_home") != "$user_home" ]]; then
    echo "Refusing non-directory or symlinked home: $user_home" >&2
    return 1
  fi
  if [[ $(stat -c %u -- "$user_home") != "$owner_uid" ]]; then
    echo "Refusing foreign-owned home: $user_home" >&2
    return 1
  fi

  local hm_config="$user_home/.config/home-manager"
  if [[ ! -L "$user_home/.config" && -d "$user_home/.config" &&
    $(stat -c %u -- "$user_home/.config") == "$owner_uid" &&
    ! -L "$hm_config" && -d "$hm_config" &&
    $(stat -c %u -- "$hm_config") == "$owner_uid" &&
    ( -e "$hm_config/home.nix" || -L "$hm_config/home.nix" ) ]]; then
    # Existing personal configurations do not need starter assets and must
    # never be retrofitted just because another system deployment runs.
    return 0
  fi

  zfs_user_home_templates_available "$template" || return 1

  umask 0077
  local relative
  for relative in .config .local .local/share .cache; do
    zfs_user_owned_directory "$user_home/$relative" "$owner_uid" || return 1
  done
  zfs_user_owned_directory "$hm_config" "$owner_uid" || return 1
  if [[ -e "$hm_config/home.nix" || -L "$hm_config/home.nix" ]]; then
    # This includes existing user-selected Home Manager symlinks.
    return 0
  fi
  local template_directory
  template_directory=$(dirname -- "$template")
  # Install package companions first and home.nix last. Existing entries,
  # including user-selected symlinks, remain untouched throughout.
  zfs_user_create_file "$hm_config/flake.nix" zfs_user_home_flake \
    "$username" "$template_directory/default-standalone-flake.nix" || return 1
  zfs_user_create_file "$hm_config/flake.lock" cat \
    "$template_directory/default-standalone-flake.lock" || return 1
  zfs_user_create_file "$hm_config/claude-code.nix" cat \
    "$template_directory/claude-code.nix" || return 1
  zfs_user_create_file "$hm_config/claude-code-manifest.json" cat \
    "$template_directory/claude-code-manifest.json" || return 1
  zfs_user_create_file "$hm_config/cargo-build-cache.nix" cat \
    "$template_directory/cargo-build-cache.nix" || return 1
  zfs_user_create_file "$hm_config/.gitignore" printf '%s\n' result 'result-*' || return 1
  zfs_user_create_file "$hm_config/home.nix" "${ZFS_USER_SED_BIN:-sed}" \
    "s/USERNAME_PLACEHOLDER/$username/g" "$template"
)

zfs_user_seed_home() (
  local username=$1 user_home=$2 expected_dataset=$3 template=$4
  zfs_user_home_is_mounted "$user_home" "$expected_dataset" || return 1
  zfs_user_seed_standalone_home "$username" "$user_home" "$template"
)

zfs_user_prepare_home() {
  local username=$1 user_home=$2 expected_dataset=$3 dataset_created=$4 template=$5 owner_uid
  zfs_user_home_is_mounted "$user_home" "$expected_dataset" || return 1
  owner_uid=$(id -u "$username") || return 1
  if [[ "$dataset_created" == true ]]; then
    zfs_user_home_templates_available "$template" || return 1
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
elif [[ ${1:-} == --seed-standalone ]]; then
  shift
  zfs_user_seed_standalone_home "$@" || exit 1
fi
