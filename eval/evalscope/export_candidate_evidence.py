#!/usr/bin/env python3
"""Export exact Auto candidate profile and capacity evidence from new-api."""

from __future__ import annotations

import argparse
import json
import os
from pathlib import Path
import sys
import tempfile
from typing import Any
from urllib.parse import urlencode, urlparse
from urllib.request import Request, urlopen


def validate_url(url: str) -> None:
    parsed = urlparse(url)
    loopback = parsed.hostname in {"127.0.0.1", "localhost", "::1"}
    if parsed.scheme != "https" and not (parsed.scheme == "http" and loopback):
        raise ValueError("evidence API URL must use HTTPS or loopback HTTP")


def write_private_json(path: Path, value: Any) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    encoded = json.dumps(value, indent=2, ensure_ascii=False, sort_keys=True) + "\n"
    temporary_path = None
    try:
        with tempfile.NamedTemporaryFile(
            mode="w", encoding="utf-8", dir=path.parent, prefix=f".{path.name}.", delete=False
        ) as temporary:
            temporary_path = Path(temporary.name)
            os.fchmod(temporary.fileno(), 0o600)
            temporary.write(encoded)
            temporary.flush()
            os.fsync(temporary.fileno())
        temporary_path.replace(path)
    finally:
        if temporary_path is not None:
            temporary_path.unlink(missing_ok=True)


def write_snapshot(output: Path, snapshot: dict[str, Any]) -> None:
    required = {
        "schema_version", "public_model", "evaluation_time", "ready", "blockers",
        "profile_evidence", "capacity_evidence",
    }
    if snapshot.keys() < required or snapshot.get("schema_version") != 2:
        raise ValueError("candidate evidence snapshot is incomplete")
    contract = {
        "public_model": snapshot.get("public_model"),
        "advertised_context_tokens": snapshot.get("advertised_context_tokens"),
        "advertised_max_output_tokens": snapshot.get("advertised_max_output_tokens"),
        "minimum_ready_candidates": snapshot.get("minimum_ready_candidates"),
        "advertised_thinking_modes": snapshot.get("advertised_thinking_modes"),
        "advertised_effort_levels": snapshot.get("advertised_effort_levels"),
        "default_thinking_mode": snapshot.get("default_thinking_mode"),
        "default_effort": snapshot.get("default_effort"),
        "evaluation_time": snapshot.get("evaluation_time"),
        "fixed_candidates": snapshot.get("fixed_candidates"),
    }
    if (
        not isinstance(contract["public_model"], str)
        or not contract["public_model"].strip()
        or not isinstance(contract["advertised_context_tokens"], int)
        or isinstance(contract["advertised_context_tokens"], bool)
        or not isinstance(contract["advertised_max_output_tokens"], int)
        or isinstance(contract["advertised_max_output_tokens"], bool)
        or contract["advertised_context_tokens"] <= 0
        or contract["advertised_max_output_tokens"] <= 0
        or contract["advertised_max_output_tokens"] > contract["advertised_context_tokens"]
        or not isinstance(contract["minimum_ready_candidates"], int)
        or isinstance(contract["minimum_ready_candidates"], bool)
        or contract["minimum_ready_candidates"] <= 0
        or not isinstance(contract["advertised_thinking_modes"], list)
        or not contract["advertised_thinking_modes"]
        or any(not isinstance(value, str) for value in contract["advertised_thinking_modes"])
        or len(contract["advertised_thinking_modes"]) != len(set(contract["advertised_thinking_modes"]))
        or any(value not in {"enabled", "disabled"} for value in contract["advertised_thinking_modes"])
        or not isinstance(contract["advertised_effort_levels"], list)
        or any(not isinstance(value, str) for value in contract["advertised_effort_levels"])
        or len(contract["advertised_effort_levels"]) != len(set(contract["advertised_effort_levels"]))
        or any(value not in {"low", "medium", "high", "xhigh", "max"} for value in contract["advertised_effort_levels"])
        or contract["default_thinking_mode"] not in contract["advertised_thinking_modes"]
        or not isinstance(contract["default_effort"], str)
        or not isinstance(contract["evaluation_time"], int)
        or isinstance(contract["evaluation_time"], bool)
        or contract["evaluation_time"] <= 0
        or not isinstance(contract["fixed_candidates"], list)
        or not contract["fixed_candidates"]
        or any(not isinstance(value, str) or not value.strip() for value in contract["fixed_candidates"])
        or len(contract["fixed_candidates"]) != len(set(contract["fixed_candidates"]))
    ):
        raise ValueError("candidate evidence snapshot has an invalid advertised contract")
    if "enabled" in contract["advertised_thinking_modes"]:
        if (not contract["advertised_effort_levels"]
                or contract["default_effort"] not in contract["advertised_effort_levels"]):
            raise ValueError("candidate evidence snapshot has invalid enabled-thinking defaults")
    elif contract["advertised_effort_levels"] or contract["default_effort"] != "":
        raise ValueError("candidate evidence snapshot advertises effort without enabled thinking")
    for label in ("profile_evidence", "capacity_evidence"):
        evidence = snapshot.get(label)
        if not isinstance(evidence, dict) or any(
            evidence.get(key) != value for key, value in contract.items()
        ):
            raise ValueError(f"{label} does not match the snapshot contract")
    profiles = snapshot["profile_evidence"].get("profiles")
    expected_profiles = ({("disabled", "")} if "disabled" in contract["advertised_thinking_modes"] else set()) | (
        {("enabled", effort) for effort in contract["advertised_effort_levels"]}
        if "enabled" in contract["advertised_thinking_modes"] else set()
    )
    if not isinstance(profiles, list):
        raise ValueError("profile_evidence has no public profile matrix")
    if any(not isinstance(profile, dict) for profile in profiles):
        raise ValueError("profile_evidence contains a non-object profile")
    actual_profiles = [(profile.get("thinking_mode"), profile.get("resolved_effort")) for profile in profiles]
    if len(actual_profiles) != len(set(actual_profiles)) or set(actual_profiles) != expected_profiles:
        raise ValueError("profile_evidence public profile matrix differs from the advertised contract")
    if any(not isinstance(profile.get("candidates"), list)
           or not isinstance(profile.get("ready_candidates"), list) for profile in profiles):
        raise ValueError("profile_evidence contains incomplete profile records")
    for profile in profiles:
        key = (profile["thinking_mode"], profile["resolved_effort"])
        if any(not isinstance(record, dict)
               or (record.get("thinking_mode"), record.get("resolved_effort")) != key
               for record in profile["candidates"]):
            raise ValueError("profile_evidence candidate identity differs from its public profile")
    if not isinstance(snapshot["capacity_evidence"].get("candidates"), list):
        raise ValueError("capacity_evidence has no candidate records")
    write_private_json(output / "candidate-evidence-snapshot.json", snapshot)
    write_private_json(output / "profile-evidence.json", snapshot["profile_evidence"])
    write_private_json(output / "capacity-evidence.json", snapshot["capacity_evidence"])


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--api-url", required=True)
    parser.add_argument("--public-model", required=True)
    parser.add_argument("--output", type=Path, required=True)
    arguments = parser.parse_args(argv or sys.argv[1:])
    try:
        validate_url(arguments.api_url)
        token = os.environ.get("AUTO_EVAL_ADMIN_TOKEN", "").strip()
        if not token:
            raise ValueError("AUTO_EVAL_ADMIN_TOKEN is required")
        separator = "&" if "?" in arguments.api_url else "?"
        url = arguments.api_url + separator + urlencode({"model": arguments.public_model})
        request = Request(url, headers={"Authorization": f"Bearer {token}"})
        with urlopen(request, timeout=30) as response:
            payload = json.load(response)
        if payload.get("success") is not True or not isinstance(payload.get("data"), dict):
            raise ValueError("candidate evidence API returned an unsuccessful response")
        snapshot = payload["data"]
        write_snapshot(arguments.output, snapshot)
        print(json.dumps({
            "output": str(arguments.output),
            "ready": snapshot["ready"],
            "blockers": snapshot["blockers"],
            "evaluation_time": snapshot["evaluation_time"],
        }, sort_keys=True))
        return 0 if snapshot["ready"] is True else 3
    except (OSError, ValueError, KeyError, json.JSONDecodeError) as error:
        print(f"error: {error}", file=sys.stderr)
        return 2


if __name__ == "__main__":
    raise SystemExit(main())
