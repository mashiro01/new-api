#!/usr/bin/env python3
"""Join EvalScope sample scores with RouterDC decisions."""

from __future__ import annotations

import argparse
from collections import Counter, defaultdict
import hashlib
import json
import math
from pathlib import Path
import statistics
import sys
from typing import Any


SCORING_KINDS = {"quality", "tool_protocol", "agent"}
ROUTE_SCORABLE_STATUSES = {"accepted", "output_limit_violation", "routing_decision"}


def read_json(path: Path) -> dict[str, Any]:
    with path.open(encoding="utf-8") as handle:
        value = json.load(handle)
    if not isinstance(value, dict):
        raise ValueError(f"{path}: expected a JSON object")
    return value


def read_jsonl(path: Path) -> list[dict[str, Any]]:
    records = []
    with path.open(encoding="utf-8") as handle:
        for line_number, line in enumerate(handle, 1):
            if not line.strip():
                continue
            value = json.loads(line)
            if not isinstance(value, dict):
                raise ValueError(f"{path}:{line_number}: expected a JSON object")
            records.append(value)
    return records


def artifact_sha256(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as handle:
        for chunk in iter(lambda: handle.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def suite_artifact(path: Path, manifest: dict[str, Any]) -> dict[str, Any]:
    actual = artifact_sha256(path)
    declared = str(manifest.get("suite_sha256") or "").strip() or None
    return {
        "path": str(path),
        "sha256": actual,
        "manifest_declared_sha256": declared,
        "matches_manifest": declared == actual if declared is not None else None,
    }


def review_artifacts(manifest: dict[str, Any]) -> list[dict[str, str]]:
    artifacts = []
    for run in manifest.get("runs") or []:
        if run.get("kind") not in SCORING_KINDS or run.get("status") != "completed":
            continue
        output_dir = Path(str(run.get("output_dir") or ""))
        for path in sorted(output_dir.glob("reviews/**/*.jsonl")):
            artifacts.append({
                "arm_id": str(run.get("arm_id") or ""),
                "benchmark_id": str(run.get("benchmark_id") or ""),
                "path": str(path),
                "sha256": artifact_sha256(path),
            })
    return artifacts


def score_value(record: dict[str, Any], metric: str | None, source: str) -> float:
    sample_score = record.get("sample_score")
    score = sample_score.get("score") if isinstance(sample_score, dict) else None
    values = score.get("value") if isinstance(score, dict) else None
    if not isinstance(values, dict) or not values:
        raise ValueError(f"{source}: missing sample_score.score.value")
    key = score.get("main_score_name") or metric
    if key not in values:
        if score.get("main_score_name"):
            raise ValueError(f"{source}: main score {key!r} is absent")
        key = next(iter(values))
    value = values[key]
    if isinstance(value, bool):
        return float(value)
    if not isinstance(value, (int, float)) or not math.isfinite(value):
        raise ValueError(f"{source}: score {key!r} must be finite and numeric")
    return float(value)


def sample_id(record: dict[str, Any], source: str) -> str:
    sample_score = record.get("sample_score")
    value = sample_score.get("sample_id") if isinstance(sample_score, dict) else None
    if value is None:
        value = record.get("index")
    result = str(value).strip() if value is not None else ""
    if not result:
        raise ValueError(f"{source}: missing sample ID")
    return result


def review_set(benchmark_id: str, path: Path) -> str:
    stem = path.stem
    for prefix in (benchmark_id + "_", benchmark_id + "-"):
        if stem.startswith(prefix):
            return stem[len(prefix) :]
    return stem


def input_messages(record: dict[str, Any], source: str) -> list[dict[str, str]]:
    raw_messages = record.get("messages")
    if not isinstance(raw_messages, list):
        raise ValueError(f"{source}: missing EvalScope messages")
    messages = []
    for message in raw_messages:
        if not isinstance(message, dict):
            raise ValueError(f"{source}: invalid EvalScope message")
        if message.get("source") == "generate":
            continue
        role = message.get("role")
        content = message.get("content")
        if role not in {"system", "user", "assistant"} or not isinstance(content, str):
            raise ValueError(f"{source}: route export only accepts text system/user/assistant inputs")
        if message.get("tool_calls") or message.get("tool_call_id"):
            raise ValueError(f"{source}: route export cannot discard tool-call fields")
        messages.append({"role": role, "content": content})
    if not any(message["role"] == "user" for message in messages):
        raise ValueError(f"{source}: route input has no user message")
    return messages


def load_evalscope_scores(
    manifest: dict[str, Any],
) -> tuple[dict[str, dict[str, float]], dict[str, dict[str, Any]], dict[str, list[dict[str, str]]]]:
    scores: dict[str, dict[str, float]] = defaultdict(dict)
    samples: dict[str, dict[str, Any]] = {}
    inputs: dict[str, list[dict[str, str]]] = {}
    for run in manifest.get("runs") or []:
        if run.get("kind") not in SCORING_KINDS or run.get("status") != "completed":
            continue
        arm_id = str(run.get("arm_id") or "").strip()
        benchmark_id = str(run.get("benchmark_id") or "").strip()
        output_dir = Path(str(run.get("output_dir") or ""))
        if not arm_id or not benchmark_id or not output_dir.is_dir():
            raise ValueError(f"completed run {arm_id}/{benchmark_id} has no output directory")
        files = sorted(output_dir.glob("reviews/**/*.jsonl"))
        if not files:
            raise ValueError(f"completed run {arm_id}/{benchmark_id} has no EvalScope review cache")
        for path in files:
            subset = review_set(benchmark_id, path)
            for line_number, record in enumerate(read_jsonl(path), 1):
                source = f"{path}:{line_number}"
                key = f"{benchmark_id}/{subset}/{sample_id(record, source)}"
                if arm_id in scores[key]:
                    raise ValueError(f"{source}: duplicate score for {key}/{arm_id}")
                scores[key][arm_id] = score_value(record, run.get("metric"), source)
                sample_score = record.get("sample_score")
                metadata = sample_score.get("sample_metadata") if isinstance(sample_score, dict) else None
                if run.get("kind") == "quality":
                    messages = input_messages(record, source)
                    if key in inputs and inputs[key] != messages:
                        raise ValueError(f"{source}: candidate arms received different input messages for {key}")
                    inputs[key] = messages
                samples.setdefault(
                    key,
                    {
                        "sample_id": key,
                        "benchmark_id": benchmark_id,
                        "subset": subset,
                        "source_sample_id": sample_id(record, source),
                        "metadata": metadata if isinstance(metadata, dict) else {},
                    },
                )
    if not scores:
        raise ValueError("manifest contains no completed scoring runs")
    return dict(scores), samples, inputs


def load_routes(path: Path) -> dict[str, dict[str, Any]]:
    routes = {}
    for line_number, record in enumerate(read_jsonl(path), 1):
        key = str(record.get("id") or "").strip()
        if not key:
            raise ValueError(f"{path}:{line_number}: missing route ID")
        if key in routes:
            raise ValueError(f"{path}:{line_number}: duplicate route ID {key!r}")
        routes[key] = record
    return routes


def percentile(values: list[float], percentile_value: float) -> float | None:
    if not values:
        return None
    ordered = sorted(values)
    rank = max(1, math.ceil(percentile_value * len(ordered)))
    return ordered[rank - 1]


def summarize(samples: list[dict[str, Any]]) -> dict[str, Any]:
    scored = [sample for sample in samples if sample.get("routing_regret") is not None]
    regrets = [sample["routing_regret"] for sample in scored]
    hits = sum(sample["acceptable_set_hit"] is True for sample in scored)
    routed = [sample for sample in samples if sample.get("route_status")]
    conformance_observed = [
        sample for sample in routed
        if sample["route_status"] in {"accepted", "output_limit_violation"}
    ]
    conforming = sum(sample["route_status"] == "accepted" for sample in conformance_observed)
    routing_latencies = [
        float(sample["routing_latency_ms"])
        for sample in samples
        if isinstance(sample.get("routing_latency_ms"), (int, float))
        and not isinstance(sample["routing_latency_ms"], bool)
        and math.isfinite(sample["routing_latency_ms"])
        and sample["routing_latency_ms"] >= 0
    ]
    raw_margins = [
        float(sample["raw_top2_margin"])
        for sample in samples
        if isinstance(sample.get("raw_top2_margin"), (int, float))
        and not isinstance(sample["raw_top2_margin"], bool)
        and math.isfinite(sample["raw_top2_margin"])
        and sample["raw_top2_margin"] >= 0
    ]
    return {
        "samples": len(samples),
        "scored_routes": len(scored),
        "acceptable_set_hits": hits,
        "acceptable_set_hit_rate": hits / len(scored) if scored else None,
        "routing_regret_mean": statistics.fmean(regrets) if regrets else None,
        "routing_regret_p50": percentile(regrets, 0.50),
        "routing_regret_p95": percentile(regrets, 0.95),
        "routing_latency_ms_mean": statistics.fmean(routing_latencies) if routing_latencies else None,
        "routing_latency_ms_p50": percentile(routing_latencies, 0.50),
        "routing_latency_ms_p95": percentile(routing_latencies, 0.95),
        "routing_latency_ms_p99": percentile(routing_latencies, 0.99),
        "raw_top2_margin_p50": percentile(raw_margins, 0.50),
        "raw_top2_margin_p95": percentile(raw_margins, 0.95),
        "selected_candidate_counts": dict(sorted(Counter(
            sample["selected_candidate"] for sample in samples if sample.get("selected_candidate")
        ).items())),
        "route_status_counts": dict(sorted(Counter(sample["route_status"] for sample in routed).items())),
        "generation_conformance_rate": (
            conforming / len(conformance_observed) if conformance_observed else None
        ),
        "unscored_reasons": dict(sorted(Counter(
            sample["unscored_reason"] for sample in samples if sample.get("unscored_reason")
        ).items())),
    }


def build_report(
    suite: dict[str, Any],
    manifest: dict[str, Any],
    routes: dict[str, dict[str, Any]],
    tolerance: float,
) -> dict[str, Any]:
    if tolerance < 0 or not math.isfinite(tolerance):
        raise ValueError("tolerance must be finite and non-negative")
    fixed_arms = [arm for arm in suite.get("arms") or [] if arm.get("mode") == "fixed"]
    auto_arms = [arm for arm in suite.get("arms") or [] if arm.get("mode") == "semantic-auto"]
    if len(auto_arms) != 1 or not fixed_arms:
        raise ValueError("suite must contain one semantic-auto arm and fixed candidates")
    candidate_to_arm = {str(arm["candidate"]): str(arm["id"]) for arm in fixed_arms}
    required_arms = {str(arm["id"]) for arm in fixed_arms} | {str(auto_arms[0]["id"])}
    scores, sample_info, _ = load_evalscope_scores(manifest)

    rows = []
    for key in sorted(scores):
        arm_scores = scores[key]
        row = {**sample_info[key], "scores": dict(sorted(arm_scores.items()))}
        missing = sorted(required_arms - set(arm_scores))
        route = routes.get(key)
        row.update({
            "best_fixed_score": None,
            "acceptable_candidates": [],
            "auto_score": arm_scores.get(str(auto_arms[0]["id"])),
            "fixed_oracle_gap": None,
            "selected_candidate": route.get("selected_model") if route else None,
            "route_status": route.get("status") if route else None,
            "routing_latency_ms": route.get("routing_latency_ms") if route else None,
            "ranked_candidates": route.get("ranked_candidates") if route else None,
            "raw_top2_margin": None,
            "acceptable_set_hit": None,
            "routing_regret": None,
            "unscored_reason": None,
        })
        if route and isinstance(route.get("ranked_candidates"), list):
            raw_scores = sorted(
                (
                    float(candidate["raw_score"])
                    for candidate in route["ranked_candidates"]
                    if isinstance(candidate, dict)
                    and isinstance(candidate.get("raw_score"), (int, float))
                    and not isinstance(candidate["raw_score"], bool)
                    and math.isfinite(candidate["raw_score"])
                ),
                reverse=True,
            )
            if len(raw_scores) >= 2:
                row["raw_top2_margin"] = raw_scores[0] - raw_scores[1]
        if missing:
            row["unscored_reason"] = "missing_arm_scores"
            row["missing_arms"] = missing
        else:
            fixed_scores = {str(arm["candidate"]): arm_scores[str(arm["id"])] for arm in fixed_arms}
            best = max(fixed_scores.values())
            acceptable = sorted(candidate for candidate, value in fixed_scores.items() if value >= best - tolerance)
            row["best_fixed_score"] = best
            row["acceptable_candidates"] = acceptable
            row["fixed_oracle_gap"] = best - row["auto_score"]
            if route is None:
                row["unscored_reason"] = "missing_route"
            elif route.get("status") not in ROUTE_SCORABLE_STATUSES:
                row["unscored_reason"] = "route_not_accepted"
            elif row["selected_candidate"] not in candidate_to_arm:
                row["unscored_reason"] = "unknown_candidate"
            else:
                selected_score = arm_scores[candidate_to_arm[row["selected_candidate"]]]
                row["acceptable_set_hit"] = row["selected_candidate"] in acceptable
                row["routing_regret"] = best - selected_score
        rows.append(row)

    by_benchmark = {}
    for benchmark_id in sorted({row["benchmark_id"] for row in rows}):
        by_benchmark[benchmark_id] = summarize([row for row in rows if row["benchmark_id"] == benchmark_id])
    return {
        "experiment_id": manifest.get("experiment_id") or manifest.get("profile"),
        "tolerance": tolerance,
        "overall": summarize(rows),
        "by_benchmark": by_benchmark,
        "samples": rows,
    }


def parse_args(argv: list[str]) -> argparse.Namespace:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--suite", type=Path, default=Path(__file__).with_name("suite.json"))
    parser.add_argument("--manifest", type=Path, required=True)
    parser.add_argument("--routes", type=Path, required=True)
    parser.add_argument("--tolerance", type=float, default=0.0)
    parser.add_argument("--out", type=Path, required=True)
    return parser.parse_args(argv)


def main(argv: list[str] | None = None) -> int:
    arguments = parse_args(argv or sys.argv[1:])
    try:
        report = build_report(
            read_json(arguments.suite),
            read_json(arguments.manifest),
            load_routes(arguments.routes),
            arguments.tolerance,
        )
        report["artifacts"] = {
            "suite": suite_artifact(arguments.suite, read_json(arguments.manifest)),
            "manifest": {"path": str(arguments.manifest), "sha256": artifact_sha256(arguments.manifest)},
            "routes": {"path": str(arguments.routes), "sha256": artifact_sha256(arguments.routes)},
            "evalscope_reviews": review_artifacts(read_json(arguments.manifest)),
        }
        arguments.out.parent.mkdir(parents=True, exist_ok=True)
        arguments.out.write_text(json.dumps(report, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
        print(json.dumps(report["overall"], sort_keys=True))
        overall = report["overall"]
        if overall["samples"] <= 0 or overall["unscored_reasons"]:
            return 1
        return 0
    except (OSError, ValueError, json.JSONDecodeError) as error:
        print(f"error: {error}", file=sys.stderr)
        return 2


if __name__ == "__main__":
    raise SystemExit(main())
