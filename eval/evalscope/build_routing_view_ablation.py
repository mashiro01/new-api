#!/usr/bin/env python3
"""Build routing-view ablation arms from completed-example prompts."""

from __future__ import annotations

import argparse
import hashlib
import json
from pathlib import Path
import re
import sys
from typing import Any


ARMS = (
    "active-target-only",
    "active-target-plus-latest-completed-example",
    "full-prompt",
)
PROJECTION_SCHEMA = "completed-example-routing-view-v1"
MARKER_PATTERN = re.compile(r"^[ \t]*\[(BEGIN|DONE)\][ \t]*(?:\r?\n|$)", re.MULTILINE)


def canonical_bytes(value: Any) -> bytes:
    return json.dumps(
        value,
        ensure_ascii=False,
        sort_keys=True,
        separators=(",", ":"),
    ).encode("utf-8")


def content_bytes(messages: list[dict[str, Any]]) -> int:
    return sum(len(message["content"].encode("utf-8")) for message in messages)


def read_cases(path: Path) -> list[dict[str, Any]]:
    cases = []
    with path.open(encoding="utf-8") as handle:
        for line_number, line in enumerate(handle, 1):
            if not line.strip():
                continue
            value = json.loads(line)
            if not isinstance(value, dict):
                raise ValueError(f"{path}:{line_number}: expected a JSON object")
            case_id = str(value.get("id") or "").strip()
            if not case_id:
                raise ValueError(f"{path}:{line_number}: case has no ID")
            cases.append(value)
    if not cases:
        raise ValueError(f"{path}: contains no cases")
    return cases


def split_completed_example_prompt(content: str, source: str) -> tuple[str, str, int]:
    markers = list(MARKER_PATTERN.finditer(content))
    if content.count("[BEGIN]") != sum(match.group(1) == "BEGIN" for match in markers):
        raise ValueError(f"{source}: [BEGIN] must be a standalone line marker")
    if content.count("[DONE]") != sum(match.group(1) == "DONE" for match in markers):
        raise ValueError(f"{source}: [DONE] must be a standalone line marker")
    if len(markers) < 3:
        raise ValueError(f"{source}: expected a completed example followed by an active block")

    expected = "BEGIN"
    completed = []
    open_begin = None
    for marker in markers:
        kind = marker.group(1)
        if kind != expected:
            raise ValueError(f"{source}: expected [{expected}] before [{kind}]")
        if kind == "BEGIN":
            open_begin = marker
            expected = "DONE"
        else:
            completed.append((open_begin, marker))
            expected = "BEGIN"

    if expected != "DONE" or not completed:
        raise ValueError(f"{source}: prompt must end with one active [BEGIN] block")
    active_begin = markers[-1]
    if content[active_begin.end() :].strip():
        raise ValueError(f"{source}: active [BEGIN] block already contains output")

    latest_start = completed[-2][1].end() if len(completed) > 1 else 0
    active_start = completed[-1][1].end()
    active_target = content[active_start:]
    latest_and_target = content[latest_start:]
    if not active_target.strip() or not latest_and_target.strip():
        raise ValueError(f"{source}: routing projection is empty")
    return active_target, latest_and_target, len(completed)


def build_case_arms(case: dict[str, Any]) -> dict[str, dict[str, Any]]:
    case_id = str(case.get("id") or "").strip()
    if not case_id:
        raise ValueError("case has no ID")
    if "routing_messages" in case or "routing_projection" in case:
        raise ValueError(f"{case_id}: case already contains routing projection fields")
    messages = case.get("messages")
    if not isinstance(messages, list) or not messages:
        raise ValueError(f"{case_id}: messages must be a non-empty array")

    marker_message_indices = []
    for index, message in enumerate(messages):
        if not isinstance(message, dict):
            raise ValueError(f"{case_id}: message {index} must be an object")
        if not isinstance(message.get("role"), str) or not isinstance(message.get("content"), str):
            raise ValueError(f"{case_id}: message {index} must have text role and content")
        content = message["content"]
        if "[BEGIN]" in content or "[DONE]" in content:
            marker_message_indices.append(index)
    if len(marker_message_indices) != 1:
        raise ValueError(f"{case_id}: expected markers in exactly one message")

    target_index = marker_message_indices[0]
    active_target, latest_and_target, completed_count = split_completed_example_prompt(
        messages[target_index]["content"],
        f"{case_id}: message {target_index}",
    )
    projected_content = {
        "active-target-only": active_target,
        "active-target-plus-latest-completed-example": latest_and_target,
        "full-prompt": messages[target_index]["content"],
    }
    source_case_sha256 = hashlib.sha256(canonical_bytes(case)).hexdigest()
    original_messages_sha256 = hashlib.sha256(canonical_bytes(messages)).hexdigest()
    original_bytes = content_bytes(messages)

    arms = {}
    for arm in ARMS:
        routing_messages = [dict(message) for message in messages]
        routing_messages[target_index]["content"] = projected_content[arm]
        routing_bytes = content_bytes(routing_messages)
        output = dict(case)
        output["routing_messages"] = routing_messages
        output["routing_projection"] = {
            "schema": PROJECTION_SCHEMA,
            "projection": arm,
            "parser": "standalone-begin-done-blocks-v1",
            "completed_example_count": completed_count,
            "target_message_index": target_index,
            "original_message_bytes": original_bytes,
            "routing_message_bytes": routing_bytes,
            "source_case_sha256": source_case_sha256,
            "original_messages_sha256": original_messages_sha256,
            "routing_messages_sha256": hashlib.sha256(canonical_bytes(routing_messages)).hexdigest(),
        }
        arms[arm] = output
    return arms


def build_arms(cases: list[dict[str, Any]]) -> dict[str, list[dict[str, Any]]]:
    arms = {arm: [] for arm in ARMS}
    seen = set()
    for case in cases:
        case_id = str(case.get("id") or "").strip()
        if case_id in seen:
            raise ValueError(f"duplicate case ID {case_id!r}")
        seen.add(case_id)
        for arm, output in build_case_arms(case).items():
            arms[arm].append(output)
    return arms


def write_arms(arms: dict[str, list[dict[str, Any]]], out_dir: Path) -> dict[str, dict[str, Any]]:
    out_dir.mkdir(parents=True, exist_ok=True)
    summary = {}
    for arm in ARMS:
        path = out_dir / f"{arm}.jsonl"
        encoded = b"".join(canonical_bytes(case) + b"\n" for case in arms[arm])
        path.write_bytes(encoded)
        summary[arm] = {
            "cases": len(arms[arm]),
            "path": str(path),
            "sha256": hashlib.sha256(encoded).hexdigest(),
        }
    return summary


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--input", type=Path, required=True)
    parser.add_argument("--out-dir", type=Path, required=True)
    arguments = parser.parse_args(argv or sys.argv[1:])
    try:
        summary = write_arms(build_arms(read_cases(arguments.input)), arguments.out_dir)
        print(json.dumps(summary, ensure_ascii=False, sort_keys=True))
        return 0
    except (OSError, ValueError, json.JSONDecodeError) as error:
        print(f"error: {error}", file=sys.stderr)
        return 2


if __name__ == "__main__":
    raise SystemExit(main())
