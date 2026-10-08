#!/usr/bin/env bash
set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
script_path="$test_dir/../configure-claude-remote-control.sh"
test_root=$(mktemp -d /tmp/claude-remote-control-tests.XXXXXX)
trap 'rm -rf -- "$test_root"' EXIT
tests_passed=0

pass() {
  tests_passed=$((tests_passed + 1))
  printf 'ok %s - %s\n' "$tests_passed" "$1"
}

fail() {
  printf 'not ok - %s\n' "$1" >&2
  exit 1
}

assert_rejected() {
  if bash "$script_path" "$1" >"$test_root/output" 2>"$test_root/error"; then
    fail "expected rejection of $2"
  fi
}

# A new account receives a private, mutable settings file without a backup.
new_dir="$test_root/new/.claude"
bash "$script_path" "$new_dir"
jq -e '. == {remoteControlAtStartup: true}' "$new_dir/settings.json" >/dev/null
[[ $(stat -c '%a' "$new_dir") == 700 ]] || fail 'new directory permissions'
[[ $(stat -c '%a' "$new_dir/settings.json") == 600 ]] || fail 'new file permissions'
[[ ! -e "$new_dir/settings.json.before-claude-remote-control" ]] || fail 'new file backup'
pass 'new settings are private and valid'

# Existing nested preferences and unrelated authentication state survive.
existing_home="$test_root/existing"
existing_dir="$existing_home/.claude"
mkdir -m 0700 -p -- "$existing_dir"
printf '%s\n' '{"theme":"dark","remoteControlAtStartup":false,"permissions":{"allow":["Read"],"deny":["Bash(rm:*)"]},"env":{"CUSTOM":"unchanged"},"nested":{"array":[1,{"value":false}]}}' >"$existing_dir/settings.json"
printf '%s\n' 'auth-state-sentinel-do-not-touch' >"$existing_home/.claude.json"
cp -- "$existing_dir/settings.json" "$test_root/original-settings.json"
auth_digest=$(sha256sum "$existing_home/.claude.json")
bash "$script_path" "$existing_dir"
backup_path="$existing_dir/settings.json.before-claude-remote-control"
cmp -- "$test_root/original-settings.json" "$backup_path"
jq -S 'del(.remoteControlAtStartup)' "$existing_dir/settings.json" >"$test_root/actual.json"
jq -S 'del(.remoteControlAtStartup)' "$test_root/original-settings.json" >"$test_root/expected.json"
cmp -- "$test_root/actual.json" "$test_root/expected.json"
jq -e '.remoteControlAtStartup == true' "$existing_dir/settings.json" >/dev/null
[[ $(sha256sum "$existing_home/.claude.json") == "$auth_digest" ]] || fail 'authentication state changed'
[[ $(stat -c '%a' "$backup_path") == 600 ]] || fail 'backup permissions'
[[ $(stat -c '%a' "$existing_dir/settings.json") == 600 ]] || fail 'merged file permissions'
pass 'nested preferences and authentication are preserved with a private backup'

# Already-enabled settings should not be rewritten, even on repeated activation.
settings_metadata=$(stat -c '%i:%s:%y' "$existing_dir/settings.json")
backup_metadata=$(stat -c '%i:%s:%y' "$backup_path")
bash "$script_path" "$existing_dir"
[[ $(stat -c '%i:%s:%y' "$existing_dir/settings.json") == "$settings_metadata" ]] || fail 'idempotent settings write'
[[ $(stat -c '%i:%s:%y' "$backup_path") == "$backup_metadata" ]] || fail 'idempotent backup write'
pass 'repeated activation is a no-op'

# Later activations must retain the first backup rather than overwrite it.
printf '%s\n' '{"theme":"light","remoteControlAtStartup":false}' >"$existing_dir/settings.json"
bash "$script_path" "$existing_dir"
cmp -- "$test_root/original-settings.json" "$backup_path"
jq -e '.theme == "light" and .remoteControlAtStartup == true' "$existing_dir/settings.json" >/dev/null
pass 'later settings changes retain the original backup'

# Each invalid input remains byte-identical and creates no backup.
invalid_inputs=('not JSON' '[]' 'null' '"string"' '{"broken":' '{} {}')
invalid_index=0
for invalid_json in "${invalid_inputs[@]}"; do
  invalid_dir="$test_root/invalid-$invalid_index"
  mkdir -- "$invalid_dir"
  printf '%s\n' "$invalid_json" >"$invalid_dir/settings.json"
  cp -- "$invalid_dir/settings.json" "$test_root/invalid-original.json"
  assert_rejected "$invalid_dir" 'invalid or multiple-document JSON'
  cmp -- "$invalid_dir/settings.json" "$test_root/invalid-original.json"
  [[ ! -e "$invalid_dir/settings.json.before-claude-remote-control" ]] || fail 'invalid settings backup'
  invalid_index=$((invalid_index + 1))
done
pass 'malformed, non-object and multiple-document JSON are rejected unchanged'

# Never follow a symlinked settings directory or settings file.
real_dir="$test_root/real-dir"
mkdir -- "$real_dir"
ln -s -- "$real_dir" "$test_root/symlink-dir"
assert_rejected "$test_root/symlink-dir" 'symlinked settings directory'
[[ ! -e "$real_dir/settings.json" ]] || fail 'symlinked directory target changed'
file_link_dir="$test_root/file-link-dir"
mkdir -- "$file_link_dir"
printf '%s\n' '{"theme":"unchanged"}' >"$test_root/settings-target.json"
cp -- "$test_root/settings-target.json" "$test_root/settings-target-original.json"
ln -s -- "$test_root/settings-target.json" "$file_link_dir/settings.json"
assert_rejected "$file_link_dir" 'symlinked settings file'
[[ -L "$file_link_dir/settings.json" ]] || fail 'settings symlink replaced'
cmp -- "$test_root/settings-target.json" "$test_root/settings-target-original.json"
pass 'symlinked settings directories and files are rejected'

# An unsafe backup destination must not be followed or replaced.
backup_link_dir="$test_root/backup-link-dir"
mkdir -- "$backup_link_dir"
printf '%s\n' '{"theme":"preserve-me"}' >"$backup_link_dir/settings.json"
cp -- "$backup_link_dir/settings.json" "$test_root/backup-link-original.json"
printf '%s\n' 'backup-target-sentinel' >"$test_root/backup-target"
backup_target_digest=$(sha256sum "$test_root/backup-target")
ln -s -- "$test_root/backup-target" "$backup_link_dir/settings.json.before-claude-remote-control"
assert_rejected "$backup_link_dir" 'symlinked backup path'
cmp -- "$backup_link_dir/settings.json" "$test_root/backup-link-original.json"
[[ $(sha256sum "$test_root/backup-target") == "$backup_target_digest" ]] || fail 'backup symlink target changed'
[[ -L "$backup_link_dir/settings.json.before-claude-remote-control" ]] || fail 'backup symlink replaced'
pass 'symlinked backup destination is rejected unchanged'

# A directory is not a regular settings file or a regular backup file.
nonregular_dir="$test_root/nonregular"
mkdir -p -- "$nonregular_dir/settings.json"
assert_rejected "$nonregular_dir" 'non-regular settings path'
[[ -d "$nonregular_dir/settings.json" ]] || fail 'non-regular settings path changed'
nonregular_backup_dir="$test_root/nonregular-backup"
mkdir -p -- "$nonregular_backup_dir/settings.json.before-claude-remote-control"
printf '%s\n' '{}' >"$nonregular_backup_dir/settings.json"
assert_rejected "$nonregular_backup_dir" 'non-regular backup path'
jq -e '. == {}' "$nonregular_backup_dir/settings.json" >/dev/null
pass 'non-regular settings and backup paths are rejected'

# Invalid invocation must not start a migration.
if bash "$script_path" >"$test_root/output" 2>"$test_root/error"; then
  fail 'missing directory argument accepted'
fi
if bash "$script_path" "$new_dir" extra >"$test_root/output" 2>"$test_root/error"; then
  fail 'extra argument accepted'
fi
pass 'invalid invocation is rejected'

printf '%s tests passed\n' "$tests_passed"
