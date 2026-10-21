#!/usr/bin/env bash
# HOME changes deliberately stay inside each isolated test subprocess.
# shellcheck disable=SC2030,SC2031
set -euo pipefail

amp_launcher_source=${1:?Expected the launcher source path}
# shellcheck source=/dev/null
source "$amp_launcher_source"

amp_test_root=$(mktemp -d "${TMPDIR:-/tmp}/amp-runner-launcher-tests.XXXXXXXX")
trap 'rm -rf -- "$amp_test_root"' EXIT
amp_actual_uid=$(command id -u)
if (( amp_actual_uid < 1000 || amp_actual_uid >= 60000 )); then
  printf 'Run synthetic launcher tests as a normal account or Nix build user\n' >&2
  exit 1
fi
amp_test_binary=$(type -P true)
amp_test_counter=0
amp_test_checks=0

amp_test_setup() {
  amp_test_counter=$((amp_test_counter + 1))
  amp_case_root="$amp_test_root/case-$amp_test_counter"
  amp_case_home="$amp_case_root/home"
  amp_case_workspace="$amp_case_root/workspace with spaces"
  amp_case_records="$amp_case_root/accounts.json"
  mkdir -m 0700 -- "$amp_case_root" "$amp_case_home" "$amp_case_workspace"
  amp_case_uid=$amp_actual_uid
  amp_case_user=runner_fixture
  amp_case_runner=itphlies-fixture
  amp_case_home_mount=zroot/local/home/runner_fixture
  amp_case_workspace_mount=zroot/local/shared
  amp_case_foreign_home=0
  amp_case_foreign_workspace=0
  amp_case_binary=$amp_test_binary
  amp_test_write_records
}

amp_test_write_records() {
  jq -cn --arg user "$amp_case_user" --argjson uid "$amp_case_uid" \
    --arg home "$amp_case_home" --arg workspace "$amp_case_workspace" \
    --arg runnerId "$amp_case_runner" \
    '{($user): {uid: $uid, home: $home, workspace: $workspace, runnerId: $runnerId}}' \
    > "$amp_case_records"
}

# Only the synthetic test shell supplies these mocks; the production launcher
# has no test-mode environment variables or alternate identity implementation.
id() {
  case "$1" in
    -u) printf '%s\n' "$amp_case_uid" ;;
    -un) printf '%s\n' "$amp_case_user" ;;
    *) return 1 ;;
  esac
}

findmnt() {
  case "$*" in
    *--mountpoint*) printf '%s\n' "$amp_case_home_mount" ;;
    *--target*) printf '%s\n' "$amp_case_workspace_mount" ;;
    *) return 1 ;;
  esac
}

stat() {
  if [[ "$1" == --format=%u ]]; then
    if [[ "${*: -1}" == "$amp_case_home" && "$amp_case_foreign_home" == 1 ]] \
      || [[ "${*: -1}" == "$amp_case_workspace" && "$amp_case_foreign_workspace" == 1 ]]; then
      printf '%s\n' "$((amp_actual_uid + 1))"
      return
    fi
  fi
  command stat "$@"
}

amp_test_run() (
  export HOME="$amp_case_home"
  cd -- "$amp_case_workspace"
  amp_runner_main "$amp_case_records" "$amp_case_binary" "$@"
)

amp_test_rejected() {
  local amp_case_name=$1
  shift
  if amp_test_run "$@" > "$amp_case_root/stdout" 2> "$amp_case_root/stderr"; then
    printf 'FAIL: expected rejection: %s\n' "$amp_case_name" >&2
    exit 1
  fi
  if [[ -s "$amp_case_root/stdout" ]]; then
    printf 'FAIL: rejection printed unsafe output: %s\n' "$amp_case_name" >&2
    exit 1
  fi
  amp_test_checks=$((amp_test_checks + 1))
}

amp_test_setup
amp_check_json=$(amp_test_run --check)
jq -e --arg workspace "$amp_case_workspace" \
  '.user == "runner_fixture" and .runnerId == "itphlies-fixture" and .workspace == $workspace' \
  <<< "$amp_check_json" > /dev/null
amp_test_checks=$((amp_test_checks + 1))

amp_test_setup
# Replace exec only inside this test shell: capture the exact vector without
# executing Amp or registering any runner, and prove the wrapper suppresses updates.
amp_exec_json=$(
  # Called indirectly by the sourced launcher, never by this test driver.
  # shellcheck disable=SC2329
  exec() {
    [[ "${AMP_SKIP_UPDATE_CHECK:-}" == 1 ]]
    jq -cn --args '$ARGS.positional' -- "$@"
  }
  amp_test_run
)
jq -e --arg binary "$amp_test_binary" --arg workspace "$amp_case_workspace" \
  '. == [$binary, "--no-tui", "--runner-id", "itphlies-fixture", "--no-serve-cwd", "--dir", $workspace]' \
  <<< "$amp_exec_json" > /dev/null
amp_test_checks=$((amp_test_checks + 1))

amp_test_setup
amp_case_uid=0
amp_test_rejected root --check
amp_test_setup
amp_case_uid=999
amp_test_rejected system-user --check
amp_test_setup
amp_case_uid=65534
amp_test_rejected overflow-user --check
amp_test_setup
amp_case_uid='1000+1'
amp_test_rejected malformed-uid --check
amp_test_setup
amp_case_user='bad;identity'
amp_test_rejected malformed-username --check
amp_test_setup
amp_case_user=unconfigured
amp_test_rejected missing-account --check

amp_test_setup
jq '.runner_fixture.uid += 1' "$amp_case_records" > "$amp_case_root/replacement.json"
mv -- "$amp_case_root/replacement.json" "$amp_case_records"
amp_test_rejected mismatched-uid --check
amp_test_setup
printf '%s\n' '{"fixture_sentinel":' > "$amp_case_records"
amp_test_rejected malformed-json --check
if command grep -q fixture_sentinel "$amp_case_root/stderr"; then
  printf 'FAIL: malformed record leaked input contents\n' >&2
  exit 1
fi
amp_test_setup
printf '%s\n' '[]' > "$amp_case_records"
amp_test_rejected non-object-records --check
amp_test_setup
jq '.runner_fixture.extra = true' "$amp_case_records" > "$amp_case_root/replacement.json"
mv -- "$amp_case_root/replacement.json" "$amp_case_records"
amp_test_rejected unexpected-record-field --check
amp_test_setup
mv -- "$amp_case_records" "$amp_case_root/real-records.json"
ln -s -- "$amp_case_root/real-records.json" "$amp_case_records"
amp_test_rejected symlink-records --check

amp_test_setup
amp_case_runner=-invalid
amp_test_write_records
amp_test_rejected invalid-runner-id --check
amp_test_setup
amp_case_runner=invalid_underscore
amp_test_write_records
amp_test_rejected invalid-runner-id-underscore --check
amp_test_setup
amp_case_runner=$(printf '%064d' 1)
amp_test_write_records
amp_test_rejected too-long-runner-id --check

amp_test_setup
amp_case_foreign_home=1
amp_test_rejected foreign-home --check
amp_test_setup
mv -- "$amp_case_home" "$amp_case_root/real-home"
ln -s -- "$amp_case_root/real-home" "$amp_case_home"
amp_test_rejected symlink-home --check
amp_test_setup
amp_case_home_mount=zroot/local/home/somebody-else
amp_test_rejected wrong-home-mount --check
amp_test_setup
amp_case_foreign_workspace=1
amp_test_rejected foreign-workspace --check
amp_test_setup
chmod 0755 -- "$amp_case_workspace"
amp_test_rejected non-private-workspace --check
amp_test_setup
mv -- "$amp_case_workspace" "$amp_case_root/real-workspace"
ln -s -- "$amp_case_root/real-workspace" "$amp_case_workspace"
amp_test_rejected symlink-workspace --check
amp_test_setup
amp_case_workspace_mount=zroot/local/root
amp_test_rejected wrong-workspace-volume --check

amp_test_setup
if (export HOME="$amp_case_home"; cd -- "$amp_case_root"; amp_runner_main "$amp_case_records" "$amp_test_binary" --check) \
  > "$amp_case_root/stdout" 2> "$amp_case_root/stderr"; then
  printf 'FAIL: wrong inherited working directory was accepted\n' >&2
  exit 1
fi
amp_test_checks=$((amp_test_checks + 1))
amp_test_setup
if (export HOME="$amp_case_root"; cd -- "$amp_case_workspace"; amp_runner_main "$amp_case_records" "$amp_test_binary" --check) \
  > "$amp_case_root/stdout" 2> "$amp_case_root/stderr"; then
  printf 'FAIL: wrong inherited home was accepted\n' >&2
  exit 1
fi
amp_test_checks=$((amp_test_checks + 1))

amp_test_setup
amp_test_rejected unsupported-mode --unsafe
amp_test_setup
amp_case_binary="$amp_case_root/missing-amp"
amp_test_rejected missing-executable --check
amp_test_setup
amp_case_binary="$amp_case_root/non-executable"
: > "$amp_case_binary"
chmod 0600 -- "$amp_case_binary"
amp_test_rejected non-executable-binary --check
amp_test_setup
amp_case_binary=relative-path
amp_test_rejected relative-executable --check
amp_test_setup
amp_test_rejected excess-arguments --check extra
amp_test_setup
if amp_runner_main > "$amp_case_root/stdout" 2> "$amp_case_root/stderr"; then
  printf 'FAIL: missing arguments were accepted\n' >&2
  exit 1
fi
amp_test_checks=$((amp_test_checks + 1))

printf 'Amp runner launcher: %s synthetic checks passed\n' "$amp_test_checks"
