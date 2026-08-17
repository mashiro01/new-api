#!/usr/bin/env python3
"""Export BFCL package-native rows and an immutable dataset freeze specification."""

from __future__ import annotations

import argparse
import importlib.metadata
import json
from pathlib import Path
import sys

from quality_report import artifact_sha256, read_json


def artifact(path: Path) -> dict[str, str]:
    return {"path": str(path), "sha256": artifact_sha256(path)}


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--suite", type=Path, required=True)
    parser.add_argument("--calibration-ids", type=Path, required=True)
    parser.add_argument("--source", type=Path, required=True)
    parser.add_argument("--spec", type=Path, required=True)
    arguments = parser.parse_args(argv or sys.argv[1:])
    try:
        from evalscope.benchmarks.bfcl.v4 import bfcl_v4_adapter, utils
        import bfcl_eval

        version = importlib.metadata.version("bfcl-eval")
        suite = read_json(arguments.suite)
        benchmark = next(
            item for item in suite["benchmarks"] if item["id"] == "bfcl_v4"
        )
        categories = benchmark["dataset_args"]["subset_list"]
        test_entries, ground_truth = utils.load_bfcl_data(categories)
        rows = []
        for category in categories:
            truth_by_id = {
                str(entry["id"]): entry for entry in ground_truth.get(category, [])
            }
            for entry in test_entries.get(category, []):
                sample_id = str(entry["id"])
                rows.append({
                    "sample_id": sample_id,
                    "category": category,
                    "record": entry,
                    "ground_truth": truth_by_id.get(sample_id),
                })
        calibration_ids = [
            str(value)
            for value in json.loads(arguments.calibration_ids.read_text(encoding="utf-8"))
        ]
        if not rows or not calibration_ids:
            raise ValueError("BFCL export requires package rows and calibration IDs")

        arguments.source.parent.mkdir(parents=True, exist_ok=True)
        arguments.source.write_text(
            "".join(
                json.dumps(row, ensure_ascii=False, sort_keys=True) + "\n" for row in rows
            ),
            encoding="utf-8",
        )
        package_root = Path(bfcl_eval.__file__).resolve().parent
        package_files = sorted(path for path in (package_root / "data").rglob("*") if path.is_file())
        package_files.extend((Path(bfcl_v4_adapter.__file__).resolve(), Path(utils.__file__).resolve()))
        spec = {
            "schema_version": 1,
            "holdout_id": "newapi-auto-verifier-v1",
            "datasets": [{
                "benchmark_id": "bfcl_v4",
                "execution_binding": "bfcl_package",
                "execution_args": {
                    "package_spec": f"bfcl-eval=={version}",
                    "package_artifacts": [artifact(path) for path in package_files],
                },
                "dataset": "bfcl_v4",
                "config": "package-native",
                "split": "train",
                "source_path": str(arguments.source),
                "format": "jsonl",
                "upstream_source_path": str(arguments.source),
                "upstream_format": "jsonl",
                "sample_id_field": "sample_id",
                "upstream_uri": f"pypi://bfcl-eval/{version}",
                "upstream_revision": f"bfcl-eval=={version}",
                "upstream_revision_immutable": True,
                "exclude_calibration": True,
                "calibration_sample_ids": calibration_ids,
            }],
        }
        arguments.spec.parent.mkdir(parents=True, exist_ok=True)
        arguments.spec.write_text(
            json.dumps(spec, ensure_ascii=False, indent=2, sort_keys=True) + "\n",
            encoding="utf-8",
        )
        print(json.dumps({"categories": len(categories), "samples": len(rows), "version": version}))
        return 0
    except (OSError, ValueError, KeyError, StopIteration, json.JSONDecodeError) as error:
        print(f"error: {error}", file=sys.stderr)
        return 2


if __name__ == "__main__":
    raise SystemExit(main())
