#!/usr/bin/env python3
"""Freeze exact EvalScope dataset content and sample identities without generation."""

from __future__ import annotations

import argparse
import hashlib
import json
from pathlib import Path
import sys
from typing import Any, Iterable

from quality_report import artifact_sha256, read_json


def stable_hash(values: list[str]) -> str:
    payload = json.dumps(values, ensure_ascii=False, separators=(",", ":"))
    return hashlib.sha256(payload.encode("utf-8")).hexdigest()


def logical_content_hash(records: list[dict[str, Any]]) -> str:
    payload = json.dumps(records, ensure_ascii=False, sort_keys=True, separators=(",", ":"))
    return hashlib.sha256(payload.encode("utf-8")).hexdigest()


def jsonl_ids(path: Path, field: str) -> Iterable[Any]:
    for line_number, line in enumerate(path.read_text(encoding="utf-8").splitlines(), 1):
        if not line.strip():
            continue
        record = json.loads(line)
        if field not in record:
            raise ValueError(f"{path}:{line_number} has no sample ID field {field!r}")
        yield record[field]


def arrow_ids(path: Path, field: str) -> Iterable[Any]:
    try:
        import pyarrow.ipc as ipc
    except ImportError as error:
        raise ValueError("reading Arrow dataset caches requires pyarrow") from error
    with path.open("rb") as source:
        try:
            table = ipc.open_stream(source).read_all()
        except OSError:
            source.seek(0)
            table = ipc.open_file(source).read_all()
    if field not in table.column_names:
        raise ValueError(f"{path} has no sample ID field {field!r}")
    yield from table[field].to_pylist()


def load_ids(path: Path, field: str, source_format: str) -> list[str]:
    if source_format == "auto":
        source_format = "arrow" if path.suffix == ".arrow" else "jsonl"
    readers = {"arrow": arrow_ids, "jsonl": jsonl_ids}
    if source_format not in readers:
        raise ValueError(f"unsupported dataset source format: {source_format}")
    ids = [str(value) for value in readers[source_format](path, field)]
    if not ids:
        raise ValueError(f"{path} contains no samples")
    if len(ids) != len(set(ids)):
        raise ValueError(f"{path} contains duplicate sample IDs")
    return ids


def load_records(path: Path, source_format: str) -> list[dict[str, Any]]:
    if source_format == "auto":
        source_format = "arrow" if path.suffix == ".arrow" else (
            "parquet" if path.suffix == ".parquet" else "jsonl"
        )
    if source_format == "jsonl":
        return [json.loads(line) for line in path.read_text(encoding="utf-8").splitlines() if line]
    try:
        import pyarrow.ipc as ipc
        import pyarrow.parquet as parquet
    except ImportError as error:
        raise ValueError("reading Arrow or Parquet datasets requires pyarrow") from error
    with path.open("rb") as source:
        table = ipc.open_stream(source).read_all() if source_format == "arrow" else (
            parquet.read_table(source) if source_format == "parquet" else None
        )
    if table is None:
        raise ValueError(f"unsupported dataset source format: {source_format}")
    return table.to_pylist()


def freeze(spec: dict[str, Any], dataset_root: Path) -> dict[str, Any]:
    if spec.get("schema_version") != 1:
        raise ValueError("dataset freeze spec schema_version must be 1")
    holdout_id = str(spec.get("holdout_id") or "").strip()
    datasets = spec.get("datasets")
    if not holdout_id or not isinstance(datasets, list) or not datasets:
        raise ValueError("dataset freeze spec requires holdout_id and datasets")

    frozen = []
    observed_benchmarks = set()
    for dataset in datasets:
        benchmark_id = str(dataset.get("benchmark_id") or "").strip()
        if not benchmark_id or benchmark_id in observed_benchmarks:
            raise ValueError("benchmark_id must be unique and non-empty")
        observed_benchmarks.add(benchmark_id)
        path = Path(str(dataset.get("source_path") or ""))
        if not path.is_file():
            raise ValueError(f"dataset source is not a file: {path}")
        sample_id_field = str(dataset.get("sample_id_field") or "").strip()
        if not sample_id_field:
            raise ValueError(f"{benchmark_id}: sample_id_field is required")
        source_format = str(dataset.get("format") or "auto")
        ordered_ids = load_ids(path, sample_id_field, source_format)
        runtime_records = load_records(path, source_format)

        upstream_path = Path(str(dataset.get("upstream_source_path") or ""))
        upstream_format = str(dataset.get("upstream_format") or "auto")
        upstream_source = None
        content_hash = logical_content_hash(runtime_records)
        upstream_content_hash = ""
        if upstream_path.is_file():
            upstream_records = load_records(upstream_path, upstream_format)
            upstream_content_hash = logical_content_hash(upstream_records)
            upstream_source = {"path": str(upstream_path), "sha256": artifact_sha256(upstream_path)}

        calibration_ids = [str(value) for value in dataset.get("calibration_sample_ids") or []]
        requested_ids = dataset.get("verifier_sample_ids")
        if requested_ids is not None:
            verifier_ids = [str(value) for value in requested_ids]
        elif dataset.get("exclude_calibration") is True:
            verifier_ids = [sample_id for sample_id in ordered_ids if sample_id not in set(calibration_ids)]
        else:
            verifier_ids = ordered_ids
        verifier_limit = dataset.get("verifier_limit")
        if verifier_limit is not None:
            if not isinstance(verifier_limit, int) or isinstance(verifier_limit, bool) or verifier_limit <= 0:
                raise ValueError(f"{benchmark_id}: verifier_limit must be a positive integer")
            verifier_ids = verifier_ids[:verifier_limit]
        if not verifier_ids or len(verifier_ids) != len(set(verifier_ids)):
            raise ValueError(f"{benchmark_id}: verifier sample IDs must be non-empty and unique")
        unknown = set(verifier_ids) - set(ordered_ids)
        if unknown:
            raise ValueError(f"{benchmark_id}: verifier sample IDs are absent from source: {sorted(unknown)}")
        overlap = sorted(set(verifier_ids) & set(calibration_ids))
        revision = str(dataset.get("upstream_revision") or "").strip()
        immutable_revision = dataset.get("upstream_revision_immutable") is True
        blockers = []
        if not revision or not immutable_revision:
            blockers.append("upstream_revision_not_immutable")
        if upstream_source is None:
            blockers.append("upstream_source_missing")
        elif upstream_content_hash != content_hash:
            blockers.append("upstream_content_mismatch")
        if overlap:
            blockers.append("calibration_sample_overlap")
        records_by_id = {
            str(record[sample_id_field]): record for record in runtime_records
        }
        verifier_records = [records_by_id[sample_id] for sample_id in verifier_ids]
        evalscope_dir = dataset_root / benchmark_id
        evalscope_dir.mkdir(parents=True, exist_ok=True)
        evalscope_source = evalscope_dir / "test.jsonl"
        evalscope_source.write_text(
            "".join(
                json.dumps(record, ensure_ascii=False, sort_keys=True) + "\n"
                for record in verifier_records
            ),
            encoding="utf-8",
        )
        frozen.append({
            "benchmark_id": benchmark_id,
            "execution_binding": str(dataset.get("execution_binding") or "local_dataset"),
            "execution_args": dataset.get("execution_args") or {},
            "dataset": str(dataset.get("dataset") or "").strip(),
            "config": str(dataset.get("config") or "").strip(),
            "split": str(dataset.get("split") or "").strip(),
            "upstream_uri": str(dataset.get("upstream_uri") or "").strip(),
            "upstream_revision": revision,
            "upstream_revision_immutable": immutable_revision,
            "format": source_format,
            "source": {"path": str(path), "sha256": artifact_sha256(path)},
            "upstream_format": upstream_format,
            "upstream_source": upstream_source,
            "logical_content_sha256": content_hash,
            "evalscope_dataset_id": str(evalscope_dir),
            "evalscope_subset": "default",
            "evalscope_source": {
                "path": str(evalscope_source), "sha256": artifact_sha256(evalscope_source)
            },
            "verifier_content_sha256": logical_content_hash(verifier_records),
            "sample_id_field": sample_id_field,
            "sample_count": len(ordered_ids),
            "ordered_sample_ids": ordered_ids,
            "ordered_sample_ids_sha256": stable_hash(ordered_ids),
            "verifier_sample_ids": verifier_ids,
            "verifier_sample_ids_sha256": stable_hash(verifier_ids),
            "calibration_sample_ids": calibration_ids,
            "calibration_overlap": overlap,
            "eligible": not blockers,
            "blockers": blockers,
        })
    ready = all(record["eligible"] for record in frozen)
    return {
        "schema_version": 1,
        "holdout_id": holdout_id,
        "ready": ready,
        "status": "ready" if ready else "blocked",
        "datasets": frozen,
    }


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--spec", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--dataset-root", type=Path, required=True)
    arguments = parser.parse_args(argv or sys.argv[1:])
    try:
        evidence = freeze(read_json(arguments.spec), arguments.dataset_root)
        arguments.output.parent.mkdir(parents=True, exist_ok=True)
        arguments.output.write_text(
            json.dumps(evidence, ensure_ascii=False, indent=2, sort_keys=True) + "\n",
            encoding="utf-8",
        )
        print(json.dumps({"output": str(arguments.output), "ready": evidence["ready"]}))
        return 0 if evidence["ready"] else 3
    except (OSError, ValueError, json.JSONDecodeError) as error:
        print(f"error: {error}", file=sys.stderr)
        return 2


if __name__ == "__main__":
    raise SystemExit(main())
