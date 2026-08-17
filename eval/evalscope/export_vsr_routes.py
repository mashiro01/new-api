#!/usr/bin/env python3
"""Join isolated VSR routing-decision logs to a source-ordered route dataset."""

from __future__ import annotations

import argparse
import json
import math
from pathlib import Path
import sys
from typing import Iterable


def load_cases(path: Path) -> list[dict]:
    cases = []
    with path.open(encoding="utf-8") as handle:
        for line_number, line in enumerate(handle, 1):
            if not line.strip():
                continue
            value = json.loads(line)
            if not isinstance(value, dict) or not str(value.get("id") or "").strip():
                raise ValueError(f"{path}:{line_number}: route case has no ID")
            cases.append(value)
    return cases


def load_decisions(lines: Iterable[str]) -> list[dict]:
    decisions = []
    for line_number, line in enumerate(lines, 1):
        try:
            value = json.loads(line)
        except json.JSONDecodeError:
            continue
        if not isinstance(value, dict) or value.get("event") != "routing_decision":
            continue
        selected = str(value.get("selected_model") or "").strip()
        decision = str(value.get("decision") or "").strip()
        latency = value.get("routing_latency_ms")
        if not selected or not decision or not isinstance(latency, int) or latency < 0:
            raise ValueError(f"stdin:{line_number}: incomplete routing_decision event")
        decisions.append(value)
    return decisions


def build_routes(cases: list[dict], decisions: list[dict]) -> list[dict]:
    if len(cases) != len(decisions):
        raise ValueError(
            f"isolated log window has {len(decisions)} routing decisions for {len(cases)} cases"
        )
    routes = []
    for case, event in zip(cases, decisions, strict=True):
        ranked = event.get("ranked_candidates")
        if ranked is not None:
            if not isinstance(ranked, list) or not ranked:
                raise ValueError("routing_decision ranked_candidates must be a non-empty list")
            seen = set()
            normalized = []
            for candidate in ranked:
                if not isinstance(candidate, dict):
                    raise ValueError("routing_decision ranked candidate must be an object")
                model = str(candidate.get("model") or "").strip()
                score = candidate.get("score")
                raw_score = candidate.get("raw_score")
                if (
                    not model
                    or model in seen
                    or isinstance(score, bool)
                    or not isinstance(score, (int, float))
                    or not math.isfinite(score)
                ):
                    raise ValueError("routing_decision ranked candidate is invalid")
                if raw_score is not None and (
                    isinstance(raw_score, bool)
                    or not isinstance(raw_score, (int, float))
                    or not math.isfinite(raw_score)
                ):
                    raise ValueError("routing_decision ranked candidate raw_score is invalid")
                seen.add(model)
                item = {"model": model, "score": float(score)}
                if raw_score is not None:
                    item["raw_score"] = float(raw_score)
                normalized.append(item)
            if normalized[0]["model"] != event["selected_model"]:
                raise ValueError("routing_decision winner is not first in ranked_candidates")
            ranked = normalized
        routes.append({
            "id": case["id"],
            "selected_model": event["selected_model"],
            "decision": event["decision"],
            "algorithm": "router_dc",
            "routing_latency_ms": event["routing_latency_ms"],
            "status": "routing_decision",
            "request_id": event.get("request_id"),
            "ranked_candidates": ranked,
        })
    return routes


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--dataset", type=Path, required=True)
    parser.add_argument("--out", type=Path, required=True)
    arguments = parser.parse_args(argv or sys.argv[1:])
    try:
        routes = build_routes(load_cases(arguments.dataset), load_decisions(sys.stdin))
        arguments.out.parent.mkdir(parents=True, exist_ok=True)
        arguments.out.write_text(
            "".join(json.dumps(route, ensure_ascii=False) + "\n" for route in routes),
            encoding="utf-8",
        )
        print(json.dumps({"routes": len(routes), "out": str(arguments.out)}, sort_keys=True))
        return 0
    except (OSError, ValueError, json.JSONDecodeError) as error:
        print(f"error: {error}", file=sys.stderr)
        return 2


if __name__ == "__main__":
    raise SystemExit(main())
