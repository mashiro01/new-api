#!/bin/sh
set -eu

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
run_root=$(mktemp -d "${TMPDIR:-/tmp}/new-api-opencode-verify.XXXXXX")
cleanup() {
  rm -rf -- "$run_root"
}
trap cleanup EXIT HUP INT TERM

config_home="$run_root/config"
data_home="$run_root/data"
cache_home="$run_root/cache"
state_home="$run_root/state"
work_dir="$run_root/work"
mkdir -p "$config_home/opencode" "$data_home" "$cache_home" "$state_home" "$work_dir"
jq --arg model "newapi-auto" '
  .model = ("new-api/" + $model) |
  .provider["new-api"].models = {($model): {name: $model}}
' "$script_dir/opencode.json" >"$config_home/opencode/opencode.json"

python3 -m json.tool "$script_dir/opencode.json" >/dev/null
sh -n "$script_dir/run.sh" "$script_dir/verify.sh"

if ! command -v opencode >/dev/null 2>&1; then
  echo "configuration and shell syntax valid (opencode not installed; resolution skipped)"
  exit 0
fi

resolved=$(
  cd "$work_dir"
  NEW_API_BASE_URL=http://127.0.0.1:9/v1 \
  NEW_API_API_KEY=offline-placeholder \
  NEW_API_PUBLIC_MODEL=newapi-auto \
  XDG_CONFIG_HOME="$config_home" \
  XDG_DATA_HOME="$data_home" \
  XDG_CACHE_HOME="$cache_home" \
  XDG_STATE_HOME="$state_home" \
    opencode debug config --pure
)

printf '%s\n' "$resolved" | grep -q '"new-api"'
printf '%s\n' "$resolved" | grep -q '"newapi-auto"'
printf '%s\n' "$resolved" | grep -q 'http://127.0.0.1:9/v1'

echo "OpenCode configuration resolves in isolated offline mode"
