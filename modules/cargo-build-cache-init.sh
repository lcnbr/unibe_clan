# Provision only the disposable Cargo cache volume, never move or delete data.
# This file is sourced by synthetic tests; the service executes it directly.

cargo_cache_error() {
  echo "Cargo build cache: $*" >&2
  return 1
}

cargo_cache_real_directory() {
  local directory=$1 expected=${2:-$1}
  [[ ! -L "$directory" && -d "$directory" ]] &&
    [[ $(readlink -e -- "$directory") == "$expected" ]] ||
    cargo_cache_error "refusing symlinked or non-directory path: $directory"
}

cargo_cache_exact_mount() {
  local directory=$1 dataset=$2 mount_info target filesystem source extra
  cargo_cache_real_directory "$directory" || return 1
  mount_info=$("${CARGO_CACHE_FINDMNT_BIN:-findmnt}" --noheadings --raw \
    --mountpoint "$directory" --output TARGET,FSTYPE,SOURCE) || return 1
  read -r target filesystem source extra <<< "$mount_info"
  [[ "$target" == "$directory" && "$filesystem" == zfs &&
    "$source" == "$dataset" && -z "$extra" ]] ||
    cargo_cache_error "expected $dataset mounted exactly on $directory"
}

cargo_cache_plain_acl() {
  local directory=$1 permissions line
  permissions=$("${CARGO_CACHE_GETFACL_BIN:-getfacl}" --omit-header \
    --absolute-names -- "$directory") || return 1
  while IFS= read -r line; do
    case "$line" in
      user::* | group::* | other::* | "") ;;
      *) return 1 ;;
    esac
  done <<< "$permissions"
}

cargo_cache_main_pinned() {
  local parent_mount=${CARGO_CACHE_PARENT_MOUNT:-/common}
  local parent_dataset=${CARGO_CACHE_PARENT_DATASET:-zroot/local/common}
  local cache_mount=${CARGO_CACHE_MOUNT:-/common/build-cache}
  local cache_dataset=${CARGO_CACHE_DATASET:-zroot/local/common/build-cache}
  local root_uid=${CARGO_CACHE_ROOT_UID:-0}
  local zfs_bin=${CARGO_CACHE_ZFS_BIN:-zfs}
  local cache_access="/proc/self/fd/$cargo_cache_parent_fd/build-cache"
  local dataset_type dataset_mount created=false user_spec username uid gid user_dir

  # The shared parent must already be the expected ZFS mount. In particular,
  # do not initialize an ordinary directory on the root filesystem at boot.
  cargo_cache_exact_mount "$parent_mount" "$parent_dataset" || {
    cargo_cache_error "parent volume is not ready; no changes made"
    return 1
  }
  [[ "$cache_mount" == "$parent_mount/build-cache" ]] || {
    cargo_cache_error "unexpected cache mount path: $cache_mount"
    return 1
  }

  # Check all account identities before creating a dataset or directory.
  for user_spec in "$@"; do
    username=${user_spec%:*}
    uid=${user_spec##*:}
    [[ "$username" =~ ^[a-z_][a-z0-9_-]*\$?$ && "$uid" =~ ^[0-9]+$ && "$uid" -gt 0 ]] &&
      [[ $("${CARGO_CACHE_ID_BIN:-id}" -u -- "$username") == "$uid" ]] || {
      cargo_cache_error "account identity mismatch: $user_spec"
      return 1
    }
  done

  # Never cover a pre-existing directory containing data. overlay=off also
  # enforces this at mount time, including a concurrent directory creation.
  if [[ -e "$cache_mount" || -L "$cache_mount" ]]; then
    cargo_cache_real_directory "$cache_mount" || return 1
    if "${CARGO_CACHE_FINDMNT_BIN:-findmnt}" --noheadings --raw \
      --mountpoint "$cache_mount" --output TARGET,FSTYPE,SOURCE >/dev/null; then
      cargo_cache_exact_mount "$cache_mount" "$cache_dataset" || return 1
    else
      [[ $(stat -c %u -- "$cache_mount") == "$root_uid" ]] || {
        cargo_cache_error "refusing foreign-owned unmounted directory: $cache_mount"
        return 1
      }
      [[ -z $(find -P "$cache_mount" -mindepth 1 -maxdepth 1 -print -quit) ]] || {
        cargo_cache_error "refusing to cover existing files in $cache_mount"
        return 1
      }
    fi
  fi

  if dataset_type=$("$zfs_bin" list -H -o type "$cache_dataset" 2>/dev/null); then
    [[ "$dataset_type" == filesystem ]] || {
      cargo_cache_error "cache dataset is not a filesystem: $cache_dataset"
      return 1
    }
    dataset_mount=$("$zfs_bin" get -H -o value mountpoint "$cache_dataset") || return 1
    [[ "$dataset_mount" == "$cache_mount" ]] || {
      cargo_cache_error "refusing dataset with unexpected mountpoint: $dataset_mount"
      return 1
    }
    # No mounts, quota changes, destruction, or recursive property changes.
    "$zfs_bin" set com.sun:auto-snapshot=false \
      com.sun:auto-snapshot:frequent=false com.sun:auto-snapshot:hourly=false \
      com.sun:auto-snapshot:daily=false com.sun:auto-snapshot:weekly=false \
      com.sun:auto-snapshot:monthly=false devices=off setuid=off overlay=off \
      "$cache_dataset" || return 1
  else
    # -u is important: inspect/create the mountpoint before any mounting.
    "$zfs_bin" create -u -o "mountpoint=$cache_mount" \
      -o com.sun:auto-snapshot=false -o devices=off -o setuid=off -o overlay=off \
      -o com.sun:auto-snapshot:frequent=false -o com.sun:auto-snapshot:hourly=false \
      -o com.sun:auto-snapshot:daily=false -o com.sun:auto-snapshot:weekly=false \
      -o com.sun:auto-snapshot:monthly=false \
      "$cache_dataset" || return 1
    created=true
  fi

  if [[ ! -e "$cache_mount" && ! -L "$cache_mount" ]]; then
    # Pin the already checked parent during creation. Do not chmod, chown or
    # clear ACLs through this users-writable parent before the cache mounts.
    mkdir -m 0700 -- "$cache_access" || return 1
  fi
  cargo_cache_real_directory "$cache_access" "$cache_mount" || return 1

  if ! cargo_cache_exact_mount "$cache_mount" "$cache_dataset"; then
    # Refuse an unexpected mount rather than mounting over it.
    if "${CARGO_CACHE_FINDMNT_BIN:-findmnt}" --noheadings --raw \
      --mountpoint "$cache_mount" --output TARGET,FSTYPE,SOURCE >/dev/null; then
      cargo_cache_error "refusing to cover another mounted filesystem"
      return 1
    fi
    cargo_cache_real_directory "$cache_access" "$cache_mount" || return 1
    [[ $(stat -c %u -- "$cache_access") == "$root_uid" &&
      -z $(find -P "$cache_access" -mindepth 1 -maxdepth 1 -print -quit) ]] || {
      cargo_cache_error "mountpoint changed or is no longer an empty root-owned directory"
      return 1
    }
    "$zfs_bin" mount "$cache_dataset" || return 1
  fi
  cargo_cache_exact_mount "$cache_mount" "$cache_dataset" || return 1

  # Mounted directories cannot be renamed by another user. From here on the
  # cache root is root-owned and non-writable to users, so child names cannot
  # be swapped during creation. Never traverse any user-controlled children.
  [[ $(stat -c %u -- "$cache_mount") == "$root_uid" ]] || {
    cargo_cache_error "cache volume root is not root-owned"
    return 1
  }
  if [[ "$created" == true ]]; then
    "${CARGO_CACHE_SETFACL_BIN:-setfacl}" -b -k -- "$cache_mount" || return 1
    chmod 0755 -- "$cache_mount" || return 1
  fi
  [[ $(stat -c %a -- "$cache_mount") == 755 ]] &&
    cargo_cache_plain_acl "$cache_mount" || {
    cargo_cache_error "cache root must already be plain root-owned mode 0755"
    return 1
  }

  for user_spec in "$@"; do
    username=${user_spec%:*}
    uid=${user_spec##*:}
    user_dir="$cache_mount/$username"
    if [[ -e "$user_dir" || -L "$user_dir" ]]; then
      cargo_cache_real_directory "$user_dir" || return 1
      [[ $(stat -c %u -- "$user_dir") == "$uid" &&
        $(stat -c %a -- "$user_dir") == 700 ]] &&
        cargo_cache_plain_acl "$user_dir" || {
        cargo_cache_error "refusing to rewrite existing ownership, mode or ACL: $user_dir"
        return 1
      }
    else
      # Root owns the new empty directory until all permission setup is done.
      mkdir -m 0700 -- "$user_dir" || return 1
      "${CARGO_CACHE_SETFACL_BIN:-setfacl}" -b -k -- "$user_dir" || return 1
      chmod 0700 -- "$user_dir" || return 1
      gid=$("${CARGO_CACHE_ID_BIN:-id}" -g -- "$username") || return 1
      [[ "$gid" =~ ^[0-9]+$ ]] || return 1
      chown "$uid:$gid" -- "$user_dir" || return 1
    fi
  done
  echo "Cargo build cache ready: $cache_dataset on $cache_mount (not snapshotted)"
}

cargo_cache_main() {
  local parent_mount=${CARGO_CACHE_PARENT_MOUNT:-/common}
  local parent_dataset=${CARGO_CACHE_PARENT_DATASET:-zroot/local/common}
  local cargo_cache_parent_fd result
  cargo_cache_exact_mount "$parent_mount" "$parent_dataset" || return 1
  exec {cargo_cache_parent_fd}<"$parent_mount" || return 1
  if cargo_cache_main_pinned "$@"; then
    result=0
  else
    result=$?
  fi
  exec {cargo_cache_parent_fd}<&-
  return "$result"
}

if [[ ${BASH_SOURCE[0]} == "$0" ]]; then
  set -euo pipefail
  cargo_cache_main "$@"
fi
