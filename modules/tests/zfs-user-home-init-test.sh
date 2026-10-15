#!/usr/bin/env bash
set -euo pipefail

test_root=$(mktemp -d "${TMPDIR:-/tmp}/zfs-user-home-init-test.XXXXXX")
test_root=$(readlink -f -- "$test_root")
trap 'rm -rf -- "$test_root"' EXIT
mkdir "$test_root/homes" "$test_root/outside"
test_template="$test_root/default-standalone-home.nix"
printf '%s\n' 'home.username = "USERNAME_PLACEHOLDER";' > "$test_template"
printf '%s\n' \
  '{ codex-nix, ... }: {' \
  '  homeConfigurations."USERNAME_PLACEHOLDER" = {' \
  '    extraSpecialArgs = {' \
  '      codexPackage = codex-nix.packages.x86_64-linux.default;' \
  '      claudePackage = import ./claude-code.nix {};' \
  '    };' \
  '  };' \
  '}' > "$test_root/default-standalone-flake.nix"
printf '%s\n' '{"fixture":"locked-inputs-USERNAME_PLACEHOLDER"}' > "$test_root/default-standalone-flake.lock"
printf '%s\n' '{ }: "claude-package-fixture"' > "$test_root/claude-code.nix"
printf '%s\n' '{"version":"fixture-USERNAME_PLACEHOLDER"}' > "$test_root/claude-code-manifest.json"
printf '%s\n' '{ ... }: { }' > "$test_root/cargo-build-cache.nix"
printf '%s\n' private > "$test_root/outside/secret"
chmod 0600 "$test_root/outside/secret"

test_username=$(id -un)
test_uid=$(id -u)
test_helper=$(readlink -f -- "${1:-$(dirname "${BASH_SOURCE[0]}")/../zfs-user-home-init.sh}")
export ZFS_USER_HELPER_FILE="$test_helper"
export ZFS_USER_FINDMNT_BIN=fake_findmnt
export ZFS_USER_RUNUSER_BIN=fake_runuser
export ZFS_USER_BASH_BIN="$(command -v bash)"
export ZFS_USER_SED_BIN="$(command -v sed)"
export TEST_USERNAME="$test_username" TEST_UID="$test_uid" TEST_CHOWN_LOG="$test_root/chown.log"

fake_findmnt() {
  [[ ${FAKE_MOUNTED:-true} == true ]] || return 1
  printf '%s %s %s\n' "${FAKE_MOUNT_TARGET}" "${FAKE_MOUNT_TYPE:-zfs}" "${FAKE_MOUNT_SOURCE}"
}
fake_runuser() {
  [[ "$1" == --user && "$2" == "$TEST_USERNAME" && "$3" == -- ]] || return 1
  shift 3
  "$@"
}
# The derivation runs without root. Simulate a foreign-owner metadata result,
# and record the only privileged chown without changing any real account.
stat() {
  if [[ "$1" == -c && "$2" == %u && ${!#} == "${FAKE_FOREIGN_PATH:-}" ]]; then
    printf '%s\n' "$((TEST_UID + 1))"
  else
    command stat "$@"
  fi
}
chown() {
  printf '%s\n' "$*" >> "$TEST_CHOWN_LOG"
}
export -f fake_findmnt fake_runuser stat chown
source "$test_helper"

checks=0
pass() { checks=$((checks + 1)); printf 'ok %s - %s\n' "$checks" "$1"; }
make_home() {
  local label=$1
  current_home="$test_root/homes/$label"
  mkdir -m 0755 "$current_home"
  export FAKE_MOUNTED=true FAKE_MOUNT_TARGET="$current_home" FAKE_MOUNT_TYPE=zfs
  export FAKE_MOUNT_SOURCE="zroot/local/home/$test_username"
  export FAKE_FOREIGN_PATH=
}
seed_home() { zfs_user_seed_home "$test_username" "$current_home" "$FAKE_MOUNT_SOURCE" "$test_template"; }
prepare_home() { zfs_user_prepare_home "$test_username" "$current_home" "zroot/local/home/$test_username" "$1" "$test_template"; }
expect_failure() {
  if "$@"; then
    echo "Expected refusal, but command succeeded: $*" >&2
    exit 1
  fi
}
assert_empty() { [[ -z $(find "$current_home" -mindepth 1 -print -quit) ]]; }

make_home missing-mount
export FAKE_MOUNTED=false
expect_failure prepare_home true
assert_empty
[[ $(command stat -c %a "$current_home") == 755 ]]
pass 'missing exact mount prevents writes'

make_home wrong-dataset
export FAKE_MOUNT_SOURCE=zroot/local/home/another-account
expect_failure prepare_home false
assert_empty
pass 'another account dataset prevents writes'

make_home wrong-fstype
export FAKE_MOUNT_TYPE=ext4
expect_failure prepare_home false
assert_empty
pass 'non-ZFS filesystem prevents writes'

make_home parent-mount
export FAKE_MOUNT_TARGET="$test_root/homes"
expect_failure prepare_home false
assert_empty
pass 'parent filesystem does not count as the home mount'

current_home="$test_root/homes/symlink-home"
ln -s "$test_root/outside" "$current_home"
export FAKE_MOUNT_TARGET="$current_home" FAKE_MOUNT_TYPE=zfs
expect_failure prepare_home true
[[ ! -e "$test_root/outside/.config" ]]
pass 'symlinked home is refused'

ln -s "$test_root/homes" "$test_root/home-alias"
make_home ancestor-symlink
current_home="$test_root/home-alias/ancestor-symlink"
export FAKE_MOUNT_TARGET="$current_home"
expect_failure prepare_home true
assert_empty
pass 'symlinked home ancestor is refused'

for asset in default-standalone-home.nix default-standalone-flake.nix \
  default-standalone-flake.lock claude-code.nix claude-code-manifest.json cargo-build-cache.nix; do
  make_home "missing-asset-$asset"
  mv "$test_root/$asset" "$test_root/$asset.unavailable"
  expect_failure prepare_home true
  assert_empty
  [[ ! -e "$test_root/chown.log" ]]
  mv "$test_root/$asset.unavailable" "$test_root/$asset"
  pass "missing $asset prevents all home writes"
done

make_home existing-private-modes
chmod 0710 "$current_home"
mkdir -m 0700 "$current_home/.config" "$current_home/.cache"
printf '%s\n' secret > "$current_home/.cache/private"
chmod 0600 "$current_home/.cache/private"
prepare_home false
[[ $(command stat -c %a "$current_home") == 710 ]]
[[ $(command stat -c %a "$current_home/.cache") == 700 ]]
[[ $(command stat -c %a "$current_home/.cache/private") == 600 ]]
[[ $(command stat -c %a "$current_home/.local/share") == 700 ]]
[[ $(command stat -c %a "$current_home/.config/home-manager/home.nix") == 644 ]]
[[ $(command stat -c %u "$current_home/.config/home-manager/home.nix") == "$test_uid" ]]
[[ $(< "$current_home/.config/home-manager/home.nix") == "home.username = \"$test_username\";" ]]
pass 'existing private modes preserved; missing entries created privately as owner'

hm_config="$current_home/.config/home-manager"
for entry in home.nix flake.nix flake.lock claude-code.nix claude-code-manifest.json cargo-build-cache.nix .gitignore; do
  [[ -f "$hm_config/$entry" && ! -L "$hm_config/$entry" ]]
  [[ $(command stat -c %a "$hm_config/$entry") == 644 ]]
  [[ $(command stat -c %u "$hm_config/$entry") == "$test_uid" ]]
done
for entry in claude-code.nix claude-code-manifest.json cargo-build-cache.nix; do
  cmp "$test_root/$entry" "$hm_config/$entry"
done
cmp "$test_root/default-standalone-flake.lock" "$hm_config/flake.lock"
[[ $(< "$hm_config/flake.nix") == *"homeConfigurations.\"$test_username\""* ]]
[[ $(< "$hm_config/flake.nix") == *'codexPackage = codex-nix.packages.x86_64-linux.default;'* ]]
[[ $(< "$hm_config/flake.nix") == *'claudePackage = import ./claude-code.nix {};'* ]]
[[ $(< "$hm_config/flake.nix") != *USERNAME_PLACEHOLDER* ]]
pass 'locked Codex and Claude starter files are owner-created regular files with exact companions'

printf '%s\n' '# personal config' > "$current_home/.config/home-manager/home.nix"
chmod 0600 "$current_home/.config/home-manager/home.nix"
prepare_home false
[[ $(< "$current_home/.config/home-manager/home.nix") == '# personal config' ]]
[[ $(command stat -c %a "$current_home/.config/home-manager/home.nix") == 600 ]]
[[ ! -e "$test_root/chown.log" ]]
pass 'repeat initialization preserves preferences and performs no existing-home chown'

make_home existing-config-without-assets
mkdir -m 0700 "$current_home/.config" "$current_home/.config/home-manager"
printf '%s\n' '# existing personal config' > "$current_home/.config/home-manager/home.nix"
chmod 0600 "$current_home/.config/home-manager/home.nix"
mv "$test_root/default-standalone-flake.nix" "$test_root/default-standalone-flake.nix.unavailable"
prepare_home false
[[ $(< "$current_home/.config/home-manager/home.nix") == '# existing personal config' ]]
[[ $(command stat -c %a "$current_home/.config/home-manager/home.nix") == 600 ]]
[[ ! -e "$current_home/.config/home-manager/flake.nix" ]]
[[ ! -e "$current_home/.cache" && ! -e "$current_home/.local" ]]
mv "$test_root/default-standalone-flake.nix.unavailable" "$test_root/default-standalone-flake.nix"
pass 'existing personal config needs no starter assets and receives no retrofit'

make_home symlink-config
ln -s "$test_root/outside" "$current_home/.config"
expect_failure seed_home
[[ ! -e "$test_root/outside/home-manager" ]]
pass 'symlinked config path is refused without traversal'

make_home symlink-local
ln -s "$test_root/outside" "$current_home/.local"
expect_failure seed_home
[[ ! -e "$test_root/outside/share" ]]
pass 'symlinked local path is refused without traversal'

make_home symlink-hm-directory
mkdir -m 0700 "$current_home/.config"
ln -s "$test_root/outside" "$current_home/.config/home-manager"
expect_failure seed_home
[[ ! -e "$test_root/outside/home.nix" ]]
pass 'symlinked Home Manager directory is refused without traversal'

make_home foreign-directory
mkdir -m 0751 "$current_home/.config"
export FAKE_FOREIGN_PATH="$current_home/.config"
expect_failure seed_home
[[ $(command stat -c %a "$current_home/.config") == 751 ]]
[[ ! -e "$current_home/.config/home-manager" ]]
pass 'foreign-owned directory is not changed or traversed'

make_home foreign-home
export FAKE_FOREIGN_PATH="$current_home"
expect_failure prepare_home false
assert_empty
[[ ! -e "$test_root/chown.log" ]]
pass 'existing foreign-owned home is not reassigned'

make_home preserved-flake-link
mkdir -m 0700 "$current_home/.config" "$current_home/.config/home-manager"
ln -s "$test_root/outside/missing-flake.nix" "$current_home/.config/home-manager/flake.nix"
seed_home
[[ -L "$current_home/.config/home-manager/flake.nix" ]]
[[ ! -e "$test_root/outside/missing-flake.nix" ]]
pass 'dangling user-selected flake symlink is preserved, never followed'

make_home preserved-package-preferences
mkdir -m 0700 "$current_home/.config" "$current_home/.config/home-manager"
hm_config="$current_home/.config/home-manager"
printf '%s\n' '# personal flake' > "$hm_config/flake.nix"
printf '%s\n' '{"personal":true}' > "$hm_config/claude-code-manifest.json"
chmod 0600 "$hm_config/flake.nix" "$hm_config/claude-code-manifest.json"
ln -s "$test_root/outside/missing-lock" "$hm_config/flake.lock"
ln -s "$test_root/outside/secret" "$hm_config/claude-code.nix"
seed_home
[[ $(< "$hm_config/flake.nix") == '# personal flake' ]]
[[ $(< "$hm_config/claude-code-manifest.json") == '{"personal":true}' ]]
[[ $(command stat -c %a "$hm_config/flake.nix") == 600 ]]
[[ $(command stat -c %a "$hm_config/claude-code-manifest.json") == 600 ]]
[[ -L "$hm_config/flake.lock" && -L "$hm_config/claude-code.nix" ]]
[[ ! -e "$test_root/outside/missing-lock" ]]
[[ $(command stat -c %a "$test_root/outside/secret") == 600 ]]
pass 'existing package preferences and companion symlinks remain untouched'

make_home preserved-home-link
mkdir -m 0700 "$current_home/.config" "$current_home/.config/home-manager"
ln -s "$test_root/outside/secret" "$current_home/.config/home-manager/home.nix"
seed_home
[[ -L "$current_home/.config/home-manager/home.nix" ]]
[[ ! -e "$current_home/.config/home-manager/flake.nix" ]]
[[ ! -e "$current_home/.config/home-manager/flake.lock" ]]
[[ ! -e "$current_home/.config/home-manager/claude-code.nix" ]]
[[ ! -e "$current_home/.config/home-manager/claude-code-manifest.json" ]]
[[ $(command stat -c %a "$test_root/outside/secret") == 600 ]]
pass 'existing Home Manager file symlink and target permissions preserved'

make_home standalone-owner-seeding
export FAKE_MOUNTED=false
"$ZFS_USER_BASH_BIN" "$test_helper" --seed-standalone "$test_username" "$current_home" "$test_template"
[[ -f "$current_home/.config/home-manager/home.nix" ]]
[[ -f "$current_home/.config/home-manager/flake.lock" ]]
[[ $(command stat -c %a "$current_home/.config/home-manager") == 700 ]]
pass 'legacy non-ZFS entrypoint seeds the same starter as its owner'

make_home new-dataset-root
chmod 0700 "$current_home"
prepare_home true
[[ $(command stat -c %a "$current_home") == 755 ]]
[[ $(< "$test_root/chown.log") == "$test_uid:users -- $current_home" ]]
[[ $(command stat -c %a "$current_home/.config") == 700 ]]
[[ $(command stat -c %a "$current_home/.config/home-manager") == 700 ]]
[[ $(command stat -c %a "$current_home/.config/home-manager/flake.nix") == 644 ]]
pass 'only newly created dataset root gets privileged owner/mode initialization'

printf '%s checks passed\n' "$checks"
