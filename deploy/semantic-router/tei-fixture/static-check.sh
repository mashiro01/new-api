#!/bin/sh
set -eu

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
compose_file="$script_dir/docker-compose.yml"
config_file="$script_dir/config.yaml"
temporary_dir=$(mktemp -d "${TMPDIR:-/tmp}/routerdc-tei-static.XXXXXX")
trap 'rm -rf "$temporary_dir"' EXIT HUP INT TERM

docker compose --profile tei -f "$compose_file" config >"$temporary_dir/compose.yaml"

grep -Fq 'sha256:35c50d7494de22deecdb783b8f5b7e1d05765709bd90071b03469b9440d28656' "$temporary_dir/compose.yaml"
grep -Fq -- '--auto-truncate=false' "$temporary_dir/compose.yaml"
grep -Fq 'max-batch-tokens' "$temporary_dir/compose.yaml"
grep -Fq '262176' "$temporary_dir/compose.yaml"
grep -Fq 'max-client-batch-size' "$temporary_dir/compose.yaml"
grep -Fq 'max-batch-requests' "$temporary_dir/compose.yaml"
grep -Fq 'backend: openai_compatible' "$config_file"
grep -Fq 'model_type: remote' "$config_file"
grep -Fq 'base_url: http://tei:80/v1' "$config_file"

if grep -Eiq '(api_key|hf_token|secret)' "$compose_file" "$config_file"; then
  echo 'fixture must not contain API keys, hub tokens, or secrets' >&2
  exit 1
fi
if grep -Eq '(mmbert_model_path|backend: candle|target_layer)' "$config_file"; then
  echo 'VSR fixture must not retain a local embedding fallback' >&2
  exit 1
fi

docker volume inspect new-api-routerdc-fixture-only_fixture_only_models >/dev/null
echo 'TEI fixture static attestation passed'
