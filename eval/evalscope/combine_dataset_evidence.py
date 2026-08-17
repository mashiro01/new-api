#!/usr/bin/env python3
"""Combine independently frozen dataset evidence into one verifier holdout."""

from __future__ import annotations

import argparse
import json
from pathlib import Path
import sys
from typing import Any


def combine(documents: list[dict[str, Any]], holdout_id: str) -> dict[str, Any]:
    records = []
    observed = set()
    for document in documents:
        if document.get("schema_version") != 1 or document.get("ready") is not True:
            raise ValueError("all dataset evidence inputs must be ready schema v1 documents")
        for record in document.get("datasets") or []:
            benchmark_id = str(record.get("benchmark_id") or "")
            if not benchmark_id or benchmark_id in observed:
                raise ValueError("combined dataset benchmark IDs must be unique and non-empty")
            observed.add(benchmark_id)
            records.append(record)
    if not records:
        raise ValueError("combined dataset evidence contains no records")
    return {
        "schema_version": 1,
        "holdout_id": holdout_id,
        "ready": True,
        "status": "ready",
        "datasets": records,
    }


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--input", type=Path, action="append", required=True)
    parser.add_argument("--holdout-id", required=True)
    parser.add_argument("--output", type=Path, required=True)
    arguments = parser.parse_args(argv or sys.argv[1:])
    try:
        documents = [json.loads(path.read_text(encoding="utf-8")) for path in arguments.input]
        evidence = combine(documents, arguments.holdout_id)
        arguments.output.parent.mkdir(parents=True, exist_ok=True)
        arguments.output.write_text(
            json.dumps(evidence, indent=2, ensure_ascii=False, sort_keys=True) + "\n",
            encoding="utf-8",
        )
        print(json.dumps({"datasets": len(evidence["datasets"]), "output": str(arguments.output)}))
        return 0
    except (OSError, ValueError, json.JSONDecodeError) as error:
        print(f"error: {error}", file=sys.stderr)
        return 2


if __name__ == "__main__":
    raise SystemExit(main())
