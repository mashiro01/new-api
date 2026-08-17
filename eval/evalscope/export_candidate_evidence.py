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
    if snapshot.keys() < required or snapshot.get("schema_version") != 1:
        raise ValueError("candidate evidence snapshot is incomplete")
    contract = {
        "public_model": snapshot.get("public_model"),
        "advertised_context_tokens": snapshot.get("advertised_context_tokens"),
        "advertised_max_output_tokens": snapshot.get("advertised_max_output_tokens"),
        "minimum_ready_candidates": snapshot.get("minimum_ready_candidates"),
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
    ):
        raise ValueError("candidate evidence snapshot has an invalid advertised contract")
    for label in ("profile_evidence", "capacity_evidence"):
        evidence = snapshot.get(label)
        if not isinstance(evidence, dict) or any(
            evidence.get(key) != value for key, value in contract.items()
        ):
            raise ValueError(f"{label} does not match the snapshot contract")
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
