#!/usr/bin/env python3
"""Export scored, single-turn EvalScope tasks for an exact RouterDC route probe."""

from __future__ import annotations

import argparse
import hashlib
import json
import math
from pathlib import Path
import sys

from quality_report import load_evalscope_scores, read_json


def build_cases(suite: dict, manifest: dict, tolerance: float, manifest_path: Path) -> list[dict]:
    if tolerance < 0 or not math.isfinite(tolerance):
        raise ValueError("tolerance must be finite and non-negative")
    fixed_arms = [arm for arm in suite.get("arms") or [] if arm.get("mode") == "fixed"]
    auto_arms = [arm for arm in suite.get("arms") or [] if arm.get("mode") == "semantic-auto"]
    if not fixed_arms or len(auto_arms) != 1:
        raise ValueError("suite must contain fixed candidates and one semantic-auto arm")

    scores, samples, inputs = load_evalscope_scores(manifest)
    fixed_arm_ids = {str(arm["id"]) for arm in fixed_arms}
    evidence = "evalscope:" + hashlib.sha256(manifest_path.read_bytes()).hexdigest()
    cases = []
    # Keep EvalScope's source order so a route replay is directly comparable to
    # the generation run. Sorting string IDs would place sample 10 before 2.
    for key in scores:
        sample = samples[key]
        if sample["benchmark_id"] not in {
            run.get("benchmark_id")
            for run in manifest.get("runs") or []
            if run.get("kind") == "quality"
        }:
            continue
        missing = fixed_arm_ids - set(scores[key])
        if missing:
            raise ValueError(f"{key}: missing fixed-arm scores: {', '.join(sorted(missing))}")
        candidate_scores = {str(arm["candidate"]): scores[key][str(arm["id"])] for arm in fixed_arms}
        best = max(candidate_scores.values())
        expected = sorted(candidate for candidate, score in candidate_scores.items() if score >= best - tolerance)
        cases.append({
            "id": key,
            "messages": inputs[key],
            "task_class": sample["benchmark_id"],
            "objective": "quality",
            "expected_models": expected,
            "label_basis": evidence,
            "tags": ["evalscope", sample["benchmark_id"], sample["subset"]],
            "source": "EvalScope review cache",
        })
    if not cases:
        raise ValueError("manifest contains no completed text quality samples")
    return cases


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--suite", type=Path, default=Path(__file__).with_name("suite.json"))
    parser.add_argument("--manifest", type=Path, required=True)
    parser.add_argument("--tolerance", type=float, default=0.0)
    parser.add_argument("--out", type=Path, required=True)
    arguments = parser.parse_args(argv or sys.argv[1:])
    try:
        cases = build_cases(
            read_json(arguments.suite),
            read_json(arguments.manifest),
            arguments.tolerance,
            arguments.manifest,
        )
        arguments.out.parent.mkdir(parents=True, exist_ok=True)
        arguments.out.write_text(
            "".join(json.dumps(case, ensure_ascii=False) + "\n" for case in cases),
            encoding="utf-8",
        )
        print(json.dumps({"cases": len(cases), "out": str(arguments.out)}, sort_keys=True))
        return 0
    except (OSError, ValueError, json.JSONDecodeError) as error:
        print(f"error: {error}", file=sys.stderr)
        return 2


if __name__ == "__main__":
    raise SystemExit(main())
