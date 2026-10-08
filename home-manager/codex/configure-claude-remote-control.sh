# Merge one preference without managing credentials, trust, or permissions.
# Home Manager supplies this account's .claude directory explicitly.
set -euo pipefail

if [[ $# -ne 1 ]]; then
  echo "Expected one Claude settings directory" >&2
  exit 1
fi

settings_dir=$1
settings_path="$settings_dir/settings.json"
backup_path="$settings_path.before-claude-remote-control"

if [[ -L "$settings_dir" ]]; then
  echo "Refusing a symlinked Claude settings directory" >&2
  exit 1
fi
umask 077
mkdir -p -- "$settings_dir"
if [[ ! -d "$settings_dir" || ! -O "$settings_dir" ]]; then
  echo "Claude settings directory must belong to the activating account" >&2
  exit 1
fi

if [[ -e "$settings_path" || -L "$settings_path" ]]; then
  if [[ -L "$settings_path" || ! -f "$settings_path" || ! -O "$settings_path" ]]; then
    echo "Refusing to replace Claude settings not owned as a regular file" >&2
    exit 1
  fi
  if ! jq -e -s 'length == 1 and (.[0] | type == "object")' "$settings_path" >/dev/null 2>&1; then
    echo "Claude settings must contain a valid JSON object; left unchanged" >&2
    exit 1
  fi
  if jq -e '.remoteControlAtStartup == true' "$settings_path" >/dev/null; then
    exit 0
  fi
  if [[ -L "$backup_path" || ( -e "$backup_path" && ( ! -f "$backup_path" || ! -O "$backup_path" ) ) ]]; then
    echo "Refusing an unsafe Claude settings backup path" >&2
    exit 1
  fi
  if [[ ! -e "$backup_path" ]]; then
    install -m 0600 -- "$settings_path" "$backup_path"
  fi
fi

staged_path=$(mktemp "$settings_dir/.settings.json.remote-control.XXXXXX")
trap 'rm -f -- "$staged_path"' EXIT
if [[ -f "$settings_path" ]]; then
  jq '.remoteControlAtStartup = true' "$settings_path" >"$staged_path"
else
  jq -n '{remoteControlAtStartup: true}' >"$staged_path"
fi
mv -fT -- "$staged_path" "$settings_path"
