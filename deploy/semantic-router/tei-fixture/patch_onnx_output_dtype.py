#!/usr/bin/env python3
"""Adapt an FP16 ONNX embedding output to TEI 1.9.3's FP32 contract."""

from __future__ import annotations

import argparse
import hashlib
import json
from pathlib import Path

import onnx
from onnx import TensorProto, helper


def sha256(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as source:
        while chunk := source.read(1024 * 1024):
            digest.update(chunk)
    return digest.hexdigest()


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--source", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--output-name", default="last_hidden_state")
    arguments = parser.parse_args()

    model = onnx.load(arguments.source, load_external_data=False)
    outputs = [output for output in model.graph.output if output.name == arguments.output_name]
    if len(outputs) != 1:
        raise ValueError(
            f"expected one graph output named {arguments.output_name!r}, found {len(outputs)}"
        )

    output = outputs[0]
    element_type = output.type.tensor_type.elem_type
    if element_type != TensorProto.FLOAT16:
        raise ValueError(
            f"output {arguments.output_name!r} has element type {element_type}, want FLOAT16"
        )

    producers = [
        (node, index)
        for node in model.graph.node
        for index, name in enumerate(node.output)
        if name == arguments.output_name
    ]
    if len(producers) != 1:
        raise ValueError(
            f"expected one producer for {arguments.output_name!r}, found {len(producers)}"
        )

    internal_name = arguments.output_name + "_fp16"
    if any(internal_name in node.output for node in model.graph.node):
        raise ValueError(f"internal output name {internal_name!r} already exists")

    producer, output_index = producers[0]
    producer.output[output_index] = internal_name
    model.graph.node.append(
        helper.make_node(
            "Cast",
            [internal_name],
            [arguments.output_name],
            name="routerdc_output_fp16_to_fp32",
            to=TensorProto.FLOAT,
        )
    )
    output.type.tensor_type.elem_type = TensorProto.FLOAT

    arguments.output.parent.mkdir(parents=True, exist_ok=True)
    onnx.save(model, arguments.output)
    onnx.checker.check_model(arguments.output)
    print(
        json.dumps(
            {
                "source": str(arguments.source),
                "source_sha256": sha256(arguments.source),
                "output": str(arguments.output),
                "output_sha256": sha256(arguments.output),
                "graph_output": arguments.output_name,
                "conversion": "float16_to_float32",
            },
            sort_keys=True,
        )
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
