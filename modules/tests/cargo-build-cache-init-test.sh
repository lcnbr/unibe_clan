#!/usr/bin/env bash
set -euo pipefail

source "${1:?pass the cargo-build-cache-init.sh path}"

test_root=$(mktemp -d "${TMPDIR:-/tmp}/cargo-build-cache-test.XXXXXX")
trap 'rm -rf -- "$test_root"' EXIT
test_uid=$(id -u)
test_gid=$(id -g)
if [[ "$test_uid" == 0 ]]; then
  echo "Run these synthetic tests as an unprivileged user" >&2
  exit 1
fi
export CARGO_CACHE_ROOT_UID=$test_uid
export CARGO_CACHE_ZFS_BIN=fake_zfs
export CARGO_CACHE_FINDMNT_BIN=fake_findmnt
export CARGO_CACHE_ID_BIN=fake_id
export CARGO_CACHE_GETFACL_BIN=fake_getfacl
export CARGO_CACHE_SETFACL_BIN=fake_setfacl
test_count=0
declare -A fake_acl=()

# Nix's /build may live on a filesystem without POSIX ACL support. Model the
# ACL metadata here while retaining real directories, modes and symlinks.
# The same scenarios were also exercised with real ACL tools on itphlies.
fake_getfacl() {
  local directory=${!#} parent inherited=
  printf 'user::rwx\ngroup::---\nother::---\n'
  if [[ -v "fake_acl[$directory]" ]]; then
    [[ -z ${fake_acl[$directory]} ]] || printf '%s\n' "${fake_acl[$directory]}"
  else
    parent=${directory%/*}
    if [[ -v "fake_acl[$parent]" && -n ${fake_acl[$parent]} ]]; then
      inherited=${fake_acl[$parent]}
      printf '%s\n' "$inherited"
    fi
  fi
}

fake_setfacl() {
  local directory=${!#}
  if [[ "$1" == -b && "$2" == -k ]]; then
    fake_acl[$directory]=
  elif [[ "$1" == -m && "$2" == d:* ]]; then
    fake_acl[$directory]=$'default:user::rwx\ndefault:group::---\ndefault:other::---'
  else
    echo "Unsupported synthetic setfacl arguments: $*" >&2
    return 1
  fi
}

reset_fixture() {
  test_count=$((test_count + 1))
  fixture="$test_root/$test_count"
  mkdir -m 0755 -- "$fixture"
  export CARGO_CACHE_PARENT_MOUNT="$fixture/common"
  export CARGO_CACHE_MOUNT="$fixture/common/build-cache"
  export CARGO_CACHE_PARENT_DATASET=zroot/local/common
  export CARGO_CACHE_DATASET=zroot/local/common/build-cache
  mkdir -m 0755 -- "$CARGO_CACHE_PARENT_MOUNT"
  dataset_exists=false
  dataset_kind=filesystem
  fake_dataset_mount=$CARGO_CACHE_MOUNT
  mounted=false
  parent_ok=true
  foreign_mount=false
  wrong_owner_path=
  zfs_calls="$fixture/zfs-calls"
  : > "$zfs_calls"
}

fake_id() {
  case "$1:$3" in
    -u:alice) echo "$test_uid" ;;
    -g:alice) echo "$test_gid" ;;
    *) return 1 ;;
  esac
}

fake_findmnt() {
  local requested=$4
  if [[ "$requested" == "$CARGO_CACHE_PARENT_MOUNT" && "$parent_ok" == true ]]; then
    printf '%s zfs %s\n' "$CARGO_CACHE_PARENT_MOUNT" "$CARGO_CACHE_PARENT_DATASET"
  elif [[ "$requested" == "$CARGO_CACHE_MOUNT" && "$foreign_mount" == true ]]; then
    printf '%s ext4 /dev/other\n' "$CARGO_CACHE_MOUNT"
  elif [[ "$requested" == "$CARGO_CACHE_MOUNT" && "$mounted" == true ]]; then
    printf '%s zfs %s\n' "$CARGO_CACHE_MOUNT" "$CARGO_CACHE_DATASET"
  else
    return 1
  fi
}

fake_zfs() {
  printf '%s\n' "$*" >> "$zfs_calls"
  case "$1" in
    list)
      [[ "$dataset_exists" == true ]] || return 1
      echo "$dataset_kind"
      ;;
    get) echo "$fake_dataset_mount" ;;
    create)
      [[ "$*" == *'create -u '* && "$*" == *'com.sun:auto-snapshot=false'* &&
        "$*" == *'devices=off'* && "$*" == *'setuid=off'* && "$*" == *'overlay=off'* ]]
      dataset_exists=true
      ;;
    set)
      [[ "$*" == *'com.sun:auto-snapshot=false'* && "$*" == *'overlay=off'* ]]
      ;;
    mount)
      [[ "$foreign_mount" == false ]] || return 1
      # Simulate the new filesystem's root, not its covered mountpoint.
      chmod 0755 -- "$CARGO_CACHE_MOUNT"
      mounted=true
      ;;
    *) return 1 ;;
  esac
}

stat() {
  if [[ "$1" == -c && "$2" == %u && "${4:-}" == "$wrong_owner_path" &&
    -n "$wrong_owner_path" ]]; then
    echo 0
  else
    command stat "$@"
  fi
}

expect_rejected() {
  if cargo_cache_main "${1:-alice:$test_uid}" > "$fixture/output" 2>&1; then
    echo "Expected rejection in fixture $test_count" >&2
    exit 1
  fi
}

reset_fixture
cargo_cache_main "alice:$test_uid"
[[ "$mounted" == true && $(stat -c %a -- "$CARGO_CACHE_MOUNT") == 755 ]]
[[ $(stat -c %a -- "$CARGO_CACHE_MOUNT/alice") == 700 ]]
[[ $(stat -c %u -- "$CARGO_CACHE_MOUNT/alice") == "$test_uid" ]]
cargo_cache_plain_acl "$CARGO_CACHE_MOUNT/alice"
echo 'ok: new private cache dataset and account directory'

# Existing data is neither moved, removed, chmodded nor chowned on reactivation.
printf 'keep\n' > "$CARGO_CACHE_MOUNT/alice/important-result"
chmod 0600 -- "$CARGO_CACHE_MOUNT/alice/important-result"
before=$(stat -c '%i:%a:%u:%g:%s:%Y:%Z' -- "$CARGO_CACHE_MOUNT/alice/important-result")
cargo_cache_main "alice:$test_uid"
[[ $(stat -c '%i:%a:%u:%g:%s:%Y:%Z' -- "$CARGO_CACHE_MOUNT/alice/important-result") == "$before" ]]
[[ $(< "$CARGO_CACHE_MOUNT/alice/important-result") == keep ]]
echo 'ok: idempotent reactivation preserves existing user data'

reset_fixture
parent_ok=false
expect_rejected
[[ ! -s "$zfs_calls" && ! -e "$CARGO_CACHE_MOUNT" ]]
echo 'ok: missing parent mount refuses all provisioning'

reset_fixture
expect_rejected "alice:$((test_uid + 1))"
[[ ! -s "$zfs_calls" && ! -e "$CARGO_CACHE_MOUNT" ]]
echo 'ok: mismatched account identity fails before mutations'

reset_fixture
expect_rejected "../alice:$test_uid"
[[ ! -s "$zfs_calls" ]]
echo 'ok: traversal account name rejected'

reset_fixture
mkdir -- "$fixture/outside"
ln -s -- "$fixture/outside" "$CARGO_CACHE_MOUNT"
expect_rejected
[[ ! -s "$zfs_calls" && -L "$CARGO_CACHE_MOUNT" ]]
echo 'ok: symlinked mountpoint rejected'

reset_fixture
mkdir -- "$CARGO_CACHE_MOUNT"
printf 'keep\n' > "$CARGO_CACHE_MOUNT/existing-data"
expect_rejected
[[ ! -s "$zfs_calls" && $(< "$CARGO_CACHE_MOUNT/existing-data") == keep ]]
echo 'ok: nonempty unmounted directory never covered'

reset_fixture
mkdir -- "$CARGO_CACHE_MOUNT"
foreign_mount=true
expect_rejected
[[ ! -s "$zfs_calls" ]]
echo 'ok: unrelated mount never covered'

reset_fixture
dataset_exists=true
fake_dataset_mount=/elsewhere
expect_rejected
[[ "$mounted" == false ]]
[[ $(wc -l < "$zfs_calls") == 2 ]]
echo 'ok: dataset with different mountpoint is not modified'

reset_fixture
dataset_exists=true
dataset_kind=volume
expect_rejected
[[ "$mounted" == false && $(wc -l < "$zfs_calls") == 1 ]]
echo 'ok: zvol cannot be treated as a cache filesystem'

reset_fixture
cargo_cache_main "alice:$test_uid" >/dev/null
mkdir -- "$fixture/outside"
rmdir -- "$CARGO_CACHE_MOUNT/alice"
ln -s -- "$fixture/outside" "$CARGO_CACHE_MOUNT/alice"
expect_rejected
[[ -L "$CARGO_CACHE_MOUNT/alice" && -z $(find "$fixture/outside" -mindepth 1 -print -quit) ]]
echo 'ok: symlinked account directory is never traversed'

reset_fixture
cargo_cache_main "alice:$test_uid" >/dev/null
chmod 0755 -- "$CARGO_CACHE_MOUNT/alice"
expect_rejected
[[ $(stat -c %a -- "$CARGO_CACHE_MOUNT/alice") == 755 ]]
echo 'ok: existing account permissions are not silently rewritten'

reset_fixture
cargo_cache_main "alice:$test_uid" >/dev/null
wrong_owner_path="$CARGO_CACHE_MOUNT/alice"
expect_rejected
echo 'ok: foreign-owned account directory rejected'

reset_fixture
cargo_cache_main "alice:$test_uid" >/dev/null
fake_setfacl -m d:u::rwx,d:g::---,d:o::--- -- "$CARGO_CACHE_MOUNT/alice"
expect_rejected
fake_getfacl --omit-header -- "$CARGO_CACHE_MOUNT/alice" | command grep -q '^default:'
echo 'ok: existing default ACL is rejected without rewriting it'

reset_fixture
# /common's default ACL must not turn a new user's cache root into a share.
fake_setfacl -m d:u::rwx,d:g::rwx,d:o::r-x -- "$CARGO_CACHE_PARENT_MOUNT"
cargo_cache_main "alice:$test_uid" >/dev/null
cargo_cache_plain_acl "$CARGO_CACHE_MOUNT"
cargo_cache_plain_acl "$CARGO_CACHE_MOUNT/alice"
[[ $(stat -c %a -- "$CARGO_CACHE_MOUNT/alice") == 700 ]]
echo 'ok: inherited shared ACLs cleared only from newly created directories'

reset_fixture
cargo_cache_main "alice:$test_uid" >/dev/null
chmod 0775 -- "$CARGO_CACHE_MOUNT"
expect_rejected
[[ $(stat -c %a -- "$CARGO_CACHE_MOUNT") == 775 ]]
echo 'ok: existing writable cache root rejected, not repaired implicitly'

echo 'All Cargo cache provisioning tests passed.'
