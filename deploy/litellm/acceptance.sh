#!/usr/bin/env bash
set -euo pipefail

: "${NEW_API_BASE_URL:?set NEW_API_BASE_URL, for example https://api.example.com}"
: "${NEW_API_KEY:?set NEW_API_KEY}"

for command in curl jq grep; do
  command -v "$command" >/dev/null || { echo "missing command: $command" >&2; exit 1; }
done

base_url=${NEW_API_BASE_URL%/}
tmp_dir=$(mktemp -d)
trap 'rm -rf "$tmp_dir"' EXIT
passed=0

pass() {
  passed=$((passed + 1))
  printf 'ok %02d - %s\n' "$passed" "$1"
}

openai_post() {
  local path=$1 body=$2 output=$3
  curl --fail-with-body --silent --show-error --max-time 180 \
    -H "Authorization: Bearer $NEW_API_KEY" -H 'Content-Type: application/json' \
    --data "$body" "$base_url$path" >"$output"
}

anthropic_post() {
  local body=$1 output=$2
  curl --fail-with-body --silent --show-error --max-time 180 \
    -H "x-api-key: $NEW_API_KEY" -H 'anthropic-version: 2023-06-01' \
    -H 'Content-Type: application/json' --data "$body" \
    "$base_url/v1/messages" >"$output"
}

curl --fail-with-body --silent --show-error --max-time 30 \
  -H "Authorization: Bearer $NEW_API_KEY" "$base_url/v1/models" >"$tmp_dir/models.json"
jq -e '.object == "list" and ([.data[] | select(.id == "smartrouter/openai")] | length == 1) and ([.data[] | select(.id == "smartrouter/anthropic")] | length == 1)' "$tmp_dir/models.json" >/dev/null
pass 'Standard OpenAI model list'

openai_post /v1/chat/completions \
  '{"model":"smartrouter/openai","messages":[{"role":"user","content":"Reply with OK only."}],"max_tokens":32}' \
  "$tmp_dir/chat.json"
jq -e '.choices[0].message.content | type == "string"' "$tmp_dir/chat.json" >/dev/null
pass 'OpenAI Chat completion'

openai_post /v1/chat/completions \
  '{"model":"smartrouter/openai","stream":true,"messages":[{"role":"user","content":"Count 1, 2, 3."}],"max_tokens":64}' \
  "$tmp_dir/chat-stream.txt"
grep -q '^data: .*choices' "$tmp_dir/chat-stream.txt"
grep -q '^data: \[DONE\]' "$tmp_dir/chat-stream.txt"
pass 'OpenAI Chat streaming'

openai_post /v1/chat/completions \
  '{"model":"smartrouter/openai","messages":[{"role":"user","content":"What is the weather in Paris? Use the tool."}],"tools":[{"type":"function","function":{"name":"weather","description":"Get weather","parameters":{"type":"object","properties":{"city":{"type":"string"}},"required":["city"]}}}],"tool_choice":{"type":"function","function":{"name":"weather"}}}' \
  "$tmp_dir/chat-tool.json"
jq -e '.choices[0].message.tool_calls[0].function.name == "weather"' "$tmp_dir/chat-tool.json" >/dev/null
pass 'OpenAI Chat tool call'

openai_post /v1/responses \
  '{"model":"smartrouter/openai","input":"Reply with OK only.","max_output_tokens":64}' \
  "$tmp_dir/responses.json"
jq -e '.status == "completed" and ([.output[]?.content[]? | select(.type == "output_text")] | length > 0)' "$tmp_dir/responses.json" >/dev/null
pass 'OpenAI Responses completion'

openai_post /v1/responses \
  '{"model":"smartrouter/openai","stream":true,"input":"Count 1, 2, 3.","max_output_tokens":128}' \
  "$tmp_dir/responses-stream.txt"
grep -q '^event: response.output_text.delta' "$tmp_dir/responses-stream.txt"
grep -q '^event: response.completed' "$tmp_dir/responses-stream.txt"
pass 'OpenAI Responses streaming'

openai_post /v1/responses \
  '{"model":"smartrouter/openai","input":"What is the weather in Paris? Use the tool.","tools":[{"type":"function","name":"weather","description":"Get weather","parameters":{"type":"object","properties":{"city":{"type":"string"}},"required":["city"]}}],"tool_choice":{"type":"function","name":"weather"}}' \
  "$tmp_dir/responses-tool.json"
jq -e '[.output[] | select(.type == "function_call" and .name == "weather")] | length > 0' "$tmp_dir/responses-tool.json" >/dev/null
pass 'OpenAI Responses tool call'

openai_post /v1/responses \
  '{"model":"smartrouter/openai","input":"Return the integer answer 42.","text":{"format":{"type":"json_schema","name":"answer","strict":true,"schema":{"type":"object","properties":{"answer":{"type":"integer"}},"required":["answer"],"additionalProperties":false}}},"max_output_tokens":128}' \
  "$tmp_dir/responses-schema.json"
schema_output=$(jq -r '[.output[]?.content[]? | select(.type == "output_text") | .text] | join("")' "$tmp_dir/responses-schema.json")
jq -e '.answer == 42 and (keys == ["answer"])' <<<"$schema_output" >/dev/null
pass 'OpenAI Responses JSON Schema output'

long_prefix=$(printf 'stable cache prefix phrase %.0s' {1..3000})
responses_cache_body=$(jq -cn --arg prefix "$long_prefix" '{model:"smartrouter/openai",input:($prefix + " Reply with OK only."),prompt_cache_key:"acceptance-openai-cache",max_output_tokens:32}')
openai_post /v1/responses "$responses_cache_body" "$tmp_dir/responses-cache-1.json"
openai_post /v1/responses "$responses_cache_body" "$tmp_dir/responses-cache-2.json"
jq -e '.usage.input_tokens_details.cached_tokens > 0' "$tmp_dir/responses-cache-2.json" >/dev/null
pass 'OpenAI Responses repeated-prefix cache hit'

anthropic_post \
  '{"model":"smartrouter/anthropic","max_tokens":64,"messages":[{"role":"user","content":"Reply with OK only."}]}' \
  "$tmp_dir/messages.json"
jq -e '.type == "message" and ([.content[] | select(.type == "text")] | length > 0)' "$tmp_dir/messages.json" >/dev/null
pass 'Anthropic Messages completion'

anthropic_post \
  '{"model":"smartrouter/anthropic","stream":true,"max_tokens":512,"thinking":{"type":"adaptive"},"output_config":{"effort":"high"},"messages":[{"role":"user","content":"Calculate 37 * 41 carefully, then give the answer."}]}' \
  "$tmp_dir/messages-stream.txt"
grep -q '^event: content_block_delta' "$tmp_dir/messages-stream.txt"
grep -q '"type":"thinking_delta"' "$tmp_dir/messages-stream.txt"
grep -q '^event: message_stop' "$tmp_dir/messages-stream.txt"
pass 'Anthropic adaptive-thinking streaming'

anthropic_post \
  '{"model":"smartrouter/anthropic","max_tokens":256,"messages":[{"role":"user","content":"What is the weather in Paris? Use the tool."}],"tools":[{"name":"weather","description":"Get weather","input_schema":{"type":"object","properties":{"city":{"type":"string"}},"required":["city"]}}],"tool_choice":{"type":"tool","name":"weather"}}' \
  "$tmp_dir/messages-tool.json"
jq -e '[.content[] | select(.type == "tool_use" and .name == "weather")] | length > 0' "$tmp_dir/messages-tool.json" >/dev/null
pass 'Anthropic Messages tool use'

anthropic_cache_body=$(jq -cn --arg prefix "$long_prefix" '{model:"smartrouter/anthropic",max_tokens:32,system:[{type:"text",text:$prefix,cache_control:{type:"ephemeral"}}],messages:[{role:"user",content:"Reply with OK only."}]}')
anthropic_post "$anthropic_cache_body" "$tmp_dir/messages-cache-1.json"
anthropic_post "$anthropic_cache_body" "$tmp_dir/messages-cache-2.json"
jq -e '.usage.cache_read_input_tokens > 0' "$tmp_dir/messages-cache-2.json" >/dev/null
pass 'Anthropic repeated-prefix cache hit'

aliases=(haiku claude-sonnet-4-5 'claude-sonnet-4-6[1m]' claude-sonnet-5 claude-opus-4-8 claude-opus-5)
if [[ ${CHECK_ALL_ALIASES:-0} == 1 ]]; then
  aliases=(best opusplan haiku sonnet 'sonnet[1m]' opus 'opus[1m]' claude-haiku-4-5 claude-haiku-4-5-20251001 claude-sonnet-4-5 claude-sonnet-4-5-20250929 claude-sonnet-4-6 'claude-sonnet-4-6[1m]' claude-sonnet-5 'claude-sonnet-5[1m]' claude-opus-4-5 claude-opus-4-5-20251101 claude-opus-4-6 'claude-opus-4-6[1m]' claude-opus-4-7 'claude-opus-4-7[1m]' claude-opus-4-8 'claude-opus-4-8[1m]' claude-opus-5 'claude-opus-5[1m]')
fi
for alias in "${aliases[@]}"; do
  alias_body=$(jq -cn --arg model "$alias" '{model:$model,max_tokens:16,messages:[{role:"user",content:"Reply OK."}]}')
  anthropic_post "$alias_body" "$tmp_dir/alias.json"
  jq -e '.type == "message"' "$tmp_dir/alias.json" >/dev/null
done
pass "Anthropic model aliases (${#aliases[@]})"

invalid_status=$(curl --silent --output "$tmp_dir/invalid.json" --write-out '%{http_code}' --max-time 30 \
  -H 'Authorization: Bearer invalid-key' -H 'Content-Type: application/json' \
  --data '{"model":"smartrouter/openai","input":"hello"}' "$base_url/v1/responses")
[[ $invalid_status == 401 ]]
pass 'Invalid credentials rejected'

cross_openai_status=$(curl --silent --output "$tmp_dir/cross-openai.json" --write-out '%{http_code}' --max-time 60 \
  -H "Authorization: Bearer $NEW_API_KEY" -H 'Content-Type: application/json' \
  --data '{"model":"smartrouter/anthropic","messages":[{"role":"user","content":"hello"}]}' "$base_url/v1/chat/completions")
[[ $cross_openai_status != 2* ]]
cross_anthropic_status=$(curl --silent --output "$tmp_dir/cross-anthropic.json" --write-out '%{http_code}' --max-time 60 \
  -H "x-api-key: $NEW_API_KEY" -H 'anthropic-version: 2023-06-01' -H 'Content-Type: application/json' \
  --data '{"model":"smartrouter/openai","max_tokens":16,"messages":[{"role":"user","content":"hello"}]}' "$base_url/v1/messages")
[[ $cross_anthropic_status != 2* ]]
pass 'Protocol/model isolation'

pids=()
labels=()
for index in {1..6}; do
  openai_post /v1/responses \
    "{\"model\":\"smartrouter/openai\",\"input\":\"Reply OK. Request $index\",\"max_output_tokens\":32}" \
    "$tmp_dir/concurrent-openai-$index.json" &
  pids+=("$!")
  labels+=("OpenAI $index")
  anthropic_post \
    "{\"model\":\"smartrouter/anthropic\",\"max_tokens\":32,\"messages\":[{\"role\":\"user\",\"content\":\"Reply OK. Request $index\"}]}" \
    "$tmp_dir/concurrent-anthropic-$index.json" &
  pids+=("$!")
  labels+=("Anthropic $index")
done
concurrent_failed=0
for index in "${!pids[@]}"; do
  if ! wait "${pids[$index]}"; then
    printf 'concurrent request failed: %s\n' "${labels[$index]}" >&2
    concurrent_failed=1
  fi
done
[[ $concurrent_failed == 0 ]]
for index in {1..6}; do
  jq -e '.status == "completed"' "$tmp_dir/concurrent-openai-$index.json" >/dev/null
  jq -e '.type == "message"' "$tmp_dir/concurrent-anthropic-$index.json" >/dev/null
done
pass 'Concurrent OpenAI and Anthropic requests (12)'

printf '\n%d acceptance checks passed.\n' "$passed"
