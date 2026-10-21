#!/usr/bin/env bash
# Guards for an opt-in, account-owned runner. Directory selection is not a sandbox.

amp_runner_fail() {
  printf 'Amp runner: %s\n' "$1" >&2
  return 1
}

amp_runner_main() {
  if (( $# < 2 || $# > 3 )); then
    amp_runner_fail 'Expected accounts JSON, Amp binary, and optional --check'
    return 2
  fi
  local amp_accounts_file amp_binary amp_mode
  amp_accounts_file=$1
  amp_binary=$2
  amp_mode=${3:-run}
  if [[ "$amp_mode" != run && "$amp_mode" != --check ]]; then
    amp_runner_fail 'Unsupported launcher mode'
    return 2
  fi

  local amp_uid amp_user amp_record amp_expected_uid amp_home amp_workspace amp_runner_id
  amp_uid=$(id -u) || return 1
  amp_user=$(id -un) || return 1
  if [[ ! "$amp_uid" =~ ^[0-9]+$ ]] || (( amp_uid < 1000 || amp_uid >= 60000 )); then
    amp_runner_fail 'A normal non-root account is required'
    return 1
  fi
  if [[ ! "$amp_user" =~ ^[a-z_][a-z0-9_-]*$ || "$amp_user" == root ]]; then
    amp_runner_fail 'A valid configured account is required'
    return 1
  fi
  if [[ ! -f "$amp_accounts_file" || -L "$amp_accounts_file" || ! -r "$amp_accounts_file" ]]; then
    amp_runner_fail 'The configured accounts file is unavailable or unsafe'
    return 1
  fi
  if [[ "$amp_binary" != /* || ! -f "$amp_binary" || ! -x "$amp_binary" ]]; then
    amp_runner_fail 'The pinned Amp executable is unavailable'
    return 1
  fi
  if ! amp_record=$(jq -cer --arg user "$amp_user" '
    select(type == "object") | .[$user] |
    select(type == "object") |
    select((keys | sort) == ["home", "runnerId", "uid", "workspace"]) |
    select((.uid | type) == "number") | select(.uid == (.uid | floor)) |
    select((.home | type) == "string" and (.workspace | type) == "string"
      and (.runnerId | type) == "string") |
    select((.home | startswith("/")) and (.workspace | startswith("/")))
  ' "$amp_accounts_file" 2>/dev/null); then
    amp_runner_fail 'This account has no valid runner configuration'
    return 1
  fi
  amp_expected_uid=$(jq -r '.uid' <<< "$amp_record")
  amp_home=$(jq -r '.home' <<< "$amp_record")
  amp_workspace=$(jq -r '.workspace' <<< "$amp_record")
  amp_runner_id=$(jq -r '.runnerId' <<< "$amp_record")
  if [[ "$amp_expected_uid" != "$amp_uid" || "${HOME:-}" != "$amp_home" ]]; then
    amp_runner_fail 'Account identity or home does not match its configuration'
    return 1
  fi
  if [[ ! "$amp_runner_id" =~ ^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$ ]]; then
    amp_runner_fail 'The runner ID must be a hostname-shaped label'
    return 1
  fi

  local amp_real_home amp_real_workspace amp_home_source amp_workspace_source
  if [[ -L "$amp_home" || ! -d "$amp_home" ]] \
    || ! amp_real_home=$(realpath -e -- "$amp_home" 2>/dev/null) \
    || [[ "$amp_real_home" != "$amp_home" ]] \
    || [[ "$(stat --format=%u -- "$amp_home" 2>/dev/null)" != "$amp_uid" ]]; then
    amp_runner_fail 'The home must be a real directory owned by this account'
    return 1
  fi
  if ! amp_home_source=$(findmnt --noheadings --output SOURCE --mountpoint "$amp_home" 2>/dev/null) \
    || [[ "$amp_home_source" != "zroot/local/home/$amp_user" ]]; then
    amp_runner_fail 'The account ZFS home must be mounted before runner startup'
    return 1
  fi
  if [[ -L "$amp_workspace" || ! -d "$amp_workspace" ]] \
    || ! amp_real_workspace=$(realpath -e -- "$amp_workspace" 2>/dev/null) \
    || [[ "$amp_real_workspace" != "$amp_workspace" ]] \
    || [[ "$(stat --format=%u -- "$amp_workspace" 2>/dev/null)" != "$amp_uid" ]] \
    || [[ "$(stat --format=%a -- "$amp_workspace" 2>/dev/null)" != 700 ]]; then
    amp_runner_fail 'The workspace must be a real private directory owned by this account'
    return 1
  fi
  if [[ "$(pwd -P)" != "$amp_workspace" ]]; then
    amp_runner_fail 'The inherited working directory must be the configured workspace'
    return 1
  fi
  if ! amp_workspace_source=$(findmnt --noheadings --output SOURCE --target "$amp_workspace" 2>/dev/null) \
    || [[ "$amp_workspace_source" != zroot/local/shared ]]; then
    amp_runner_fail 'The shared ZFS workspace volume must be mounted'
    return 1
  fi

  if [[ "$amp_mode" == --check ]]; then
    jq -cn --arg user "$amp_user" --arg runnerId "$amp_runner_id" \
      --arg workspace "$amp_workspace" '{user: $user, runnerId: $runnerId, workspace: $workspace}'
    return
  fi

  # The Nix package sets this too. Never let a runner replace the pinned CLI.
  export AMP_SKIP_UPDATE_CHECK=1
  exec "$amp_binary" --no-tui --runner-id "$amp_runner_id" \
    --no-serve-cwd --dir "$amp_workspace"
}

if [[ "${BASH_SOURCE[0]}" == "$0" ]]; then
  amp_runner_main "$@"
fi
