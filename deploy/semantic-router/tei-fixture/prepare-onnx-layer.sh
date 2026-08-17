#!/bin/sh
set -eu

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
layer=${1:-6}
output_dir=${2:-"/tmp/routerdc-mmbert-onnx-layer-$layer"}
source_volume=${TEI_SOURCE_MODEL_VOLUME:-new-api-routerdc-fixture-only_fixture_only_models}
revision=c544097d7603b10c546560e8be5d7fe0965a7909
repository=llm-semantic-router/mmbert-embed-32k-2d-matryoshka

case "$layer" in
  6|11|16|22) ;;
  *)
    echo "layer must be one of: 6, 11, 16, 22" >&2
    exit 2
    ;;
esac

mkdir -p "$output_dir/onnx" "$output_dir/1_Pooling"
docker run --rm \
  -v "$source_volume:/source:ro" \
  -v "$output_dir:/target" \
  alpine:3.22 sh -eu -c '
    source_dir=/source/mmbert-embed-32k-2d-matryoshka
    cp \
      "$source_dir/config.json" \
      "$source_dir/config_sentence_transformers.json" \
      "$source_dir/modules.json" \
      "$source_dir/special_tokens_map.json" \
      "$source_dir/tokenizer.json" \
      "$source_dir/tokenizer_config.json" \
      /target/
    cp "$source_dir/1_Pooling/config.json" /target/1_Pooling/config.json
  '

base_url="https://huggingface.co/$repository/resolve/$revision/onnx/layer-$layer"
curl -L --fail --output "$output_dir/onnx/model.official.onnx" "$base_url/model.onnx"
curl -L --fail --output "$output_dir/onnx/model.onnx.data" "$base_url/model.onnx.data"

uv run --with onnx python "$script_dir/patch_onnx_output_dtype.py" \
  --source "$output_dir/onnx/model.official.onnx" \
  --output "$output_dir/onnx/model.onnx"

sha256sum \
  "$output_dir/onnx/model.official.onnx" \
  "$output_dir/onnx/model.onnx" \
  "$output_dir/onnx/model.onnx.data"
