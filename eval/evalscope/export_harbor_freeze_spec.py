#!/usr/bin/env python3
"""Export a digest-pinned Harbor dataset as an immutable freeze specification."""

from __future__ import annotations

import argparse
import asyncio
import json
from pathlib import Path
import sys
from typing import Any


def build_export(metadata: dict[str, Any], dataset: str, expected_ref: str) -> tuple[list[dict], dict]:
    actual_ref = str(metadata.get("version") or "")
    if actual_ref != expected_ref or not expected_ref.startswith("sha256:"):
        raise ValueError(f"Harbor dataset resolved to {actual_ref!r}, expected {expected_ref!r}")
    task_ids = metadata.get("task_ids")
    if not isinstance(task_ids, list) or not task_ids:
        raise ValueError("Harbor dataset contains no tasks")
    rows = []
    observed = set()
    for task in task_ids:
        org = str(task.get("org") or "")
        name = str(task.get("name") or "")
        ref = str(task.get("ref") or "")
        sample_id = f"{org}/{name}"
        if not org or not name or not ref.startswith("sha256:") or sample_id in observed:
            raise ValueError("Harbor dataset has invalid or duplicate digest-pinned tasks")
        observed.add(sample_id)
        rows.append({"sample_id": sample_id, "org": org, "name": name, "ref": ref})
    spec = {
        "schema_version": 1,
        "holdout_id": "newapi-auto-verifier-v1",
        "datasets": [{
            "benchmark_id": "terminal_bench_2_1",
            "execution_binding": "harbor_dataset",
            "dataset": "terminal_bench_v2_1",
            "config": "harbor-package",
            "split": "test",
            "format": "jsonl",
            "upstream_format": "jsonl",
            "sample_id_field": "sample_id",
            "upstream_uri": f"harbor://{dataset}",
            "upstream_revision": expected_ref,
            "upstream_revision_immutable": True,
            "calibration_sample_ids": [],
        }],
    }
    return rows, spec


async def resolve_metadata(dataset: str, dataset_ref: str) -> dict[str, Any]:
    from harbor.registry.client.package import PackageDatasetClient

    metadata = await PackageDatasetClient().get_dataset_metadata(f"{dataset}@{dataset_ref}")
    return metadata.model_dump(mode="json")


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--dataset", default="terminal-bench/terminal-bench-2-1")
    parser.add_argument("--dataset-ref", required=True)
    parser.add_argument("--source", type=Path, required=True)
    parser.add_argument("--spec", type=Path, required=True)
    arguments = parser.parse_args(argv or sys.argv[1:])
    try:
        metadata = asyncio.run(resolve_metadata(arguments.dataset, arguments.dataset_ref))
        rows, spec = build_export(metadata, arguments.dataset, arguments.dataset_ref)
        arguments.source.parent.mkdir(parents=True, exist_ok=True)
        arguments.source.write_text(
            "".join(json.dumps(row, sort_keys=True) + "\n" for row in rows), encoding="utf-8"
        )
        dataset_spec = spec["datasets"][0]
        dataset_spec["source_path"] = str(arguments.source)
        dataset_spec["upstream_source_path"] = str(arguments.source)
        arguments.spec.parent.mkdir(parents=True, exist_ok=True)
        arguments.spec.write_text(json.dumps(spec, indent=2, sort_keys=True) + "\n", encoding="utf-8")
        print(json.dumps({"dataset_ref": arguments.dataset_ref, "tasks": len(rows)}))
        return 0
    except (OSError, ValueError, KeyError, json.JSONDecodeError) as error:
        print(f"error: {error}", file=sys.stderr)
        return 2


if __name__ == "__main__":
    raise SystemExit(main())
