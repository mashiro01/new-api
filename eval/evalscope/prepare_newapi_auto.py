#!/usr/bin/env python3
"""Prepare a zero-network newapi-auto EvalScope plan and blocked audit record."""

from __future__ import annotations

import argparse
import json
from pathlib import Path
import sys
from typing import Any

import runner
from quality_report import artifact_sha256, read_json

HERE = Path(__file__).resolve().parent
DEFAULT_IDENTITY = HERE / "newapi-auto-holdout.json"


def validate_identity(identity_path: Path) -> tuple[dict[str, Any], Path]:
    identity = read_json(identity_path)
    if (
        identity.get("schema_version") != 1
        or identity.get("role") != "immutable_verifier_holdout"
        or identity.get("immutable") is not True
        or identity.get("used_for_calibration") is not False
        or identity.get("lifecycle") != "reserved_blocked"
        or identity.get("public_model") != "newapi-auto"
    ):
        raise ValueError("newapi-auto holdout identity is incomplete or not safely reserved")
    reuse = identity.get("reuse_policy") or {}
    if (
        reuse.get("task_structure_only") is not True
        or reuse.get("baseline_reviews_allowed") is not False
        or reuse.get("baseline_routes_allowed") is not False
        or reuse.get("baseline_scores_allowed") is not False
    ):
        raise ValueError("holdout identity must prohibit baseline evidence reuse")
    suite_spec = identity.get("suite") or {}
    suite_path = Path(str(suite_spec.get("path") or ""))
    if not suite_path.is_absolute():
        suite_path = HERE.parent.parent / suite_path if str(suite_path).startswith("eval/") else Path.cwd() / suite_path
    if not suite_path.is_file() or artifact_sha256(suite_path) != suite_spec.get("sha256"):
        raise ValueError("newapi-auto suite does not match its frozen identity")
    source_spec = identity.get("task_structure_source") or {}
    source_path = Path(str(source_spec.get("path") or ""))
    if not source_path.is_absolute():
        source_path = HERE.parent.parent / source_path if str(source_path).startswith("eval/") else Path.cwd() / source_path
    if not source_path.is_file() or artifact_sha256(source_path) != source_spec.get("sha256"):
        raise ValueError("baseline task-structure source does not match its frozen hash")
    suite = runner.load_suite(suite_path)
    fixed_candidates = [
        str(arm.get("candidate") or "").strip()
        for arm in suite["arms"] if arm["mode"] == "fixed"
    ]
    if (not fixed_candidates or any(not candidate for candidate in fixed_candidates)
            or len(fixed_candidates) != len(set(fixed_candidates))):
        raise ValueError("newapi-auto suite has an invalid fixed candidate set")
    semantic_models = [arm["model"] for arm in suite["arms"] if arm["mode"] == "semantic-auto"]
    if semantic_models != [identity["public_model"]]:
        raise ValueError("newapi-auto suite semantic model differs from holdout identity")
    return identity, suite_path


def prepare(
    identity_path: Path,
    output: Path,
    profile: str,
    dataset_evidence_path: Path | None = None,
) -> dict[str, Any]:
    identity, suite_path = validate_identity(identity_path)
    suite = runner.load_suite(suite_path)
    fixed_candidates = [arm["candidate"].strip() for arm in suite["arms"] if arm["mode"] == "fixed"]
    api_urls = {
        "fixed": "https://fixed-gateway.invalid/v1/chat/completions",
        "semantic-auto": "https://newapi-auto.invalid/v1/chat/completions",
    }
    dataset_records = None
    if dataset_evidence_path is not None:
        dataset_evidence = read_json(dataset_evidence_path)
        if (
            dataset_evidence.get("schema_version") != 1
            or dataset_evidence.get("ready") is not True
            or dataset_evidence.get("holdout_id") != identity["holdout_id"]
        ):
            raise ValueError("dataset evidence is not ready for this holdout")
        records = dataset_evidence.get("datasets")
        if not isinstance(records, list):
            raise ValueError("dataset evidence has no dataset records")
        dataset_records = {record["benchmark_id"]: record for record in records}
    plan = runner.build_plan(
        suite, profile, api_urls, "TOKENIZER_REQUIRED_AFTER_READINESS",
        output, set(), set(), dataset_records,
    )
    manifest_path = output / f"manifest-{profile}.json"
    runner.write_manifest(
        manifest_path, suite_path, suite, profile, plan, dataset_evidence_path
    )
    manifest = read_json(manifest_path)
    manifest.update({
        "experiment_id": f"{identity['holdout_id']}-{profile}",
        "holdout_id": identity["holdout_id"],
        "data_role": identity["role"],
        "public_model": identity["public_model"],
        "holdout_identity_sha256": artifact_sha256(identity_path),
        "generation_authorized": False,
        "fixed_candidates": fixed_candidates,
    })
    manifest_path.write_text(json.dumps(manifest, indent=2, sort_keys=True) + "\n", encoding="utf-8")

    blockers = [
        {"code": "fresh_evalscope_reviews_missing", "required": "execute every fixed arm and newapi-auto on the newly frozen samples"},
        {"code": "fresh_routes_missing", "required": "capture newapi-auto routing decisions for the same frozen requests"},
        {"code": "profile_certification_evidence_missing", "required": "export the exact fixed candidate set and enough fresh eligible evidence for every advertised thinking/effort profile"},
        {"code": "context_capacity_evidence_missing", "required": "export enough fresh claimed_window evidence for each advertised profile to satisfy minimum_ready_candidates after output-capacity intersection"},
    ]
    if dataset_evidence_path is None:
        blockers.insert(0, {
            "code": "immutable_dataset_revision_evidence_missing",
            "required": "freeze exact upstream dataset revisions/sample IDs before first verifier execution",
        })
    blocked = {
        "schema_version": 1,
        "ready": False,
        "status": "blocked",
        "holdout_id": identity["holdout_id"],
        "public_model": identity["public_model"],
        "profile": profile,
        "generation_invoked": False,
        "suite": {"path": str(suite_path), "sha256": artifact_sha256(suite_path)},
        "execution_manifest": {
            "path": str(manifest_path), "sha256": artifact_sha256(manifest_path),
            "planned_runs": len(plan),
        },
        "blockers": blockers,
        "live_command_after_readiness": (
            f"eval/evalscope/run.sh run --profile {profile} --suite {suite_path} "
            + (
                f"--dataset-evidence {dataset_evidence_path} "
                if dataset_evidence_path is not None else ""
            )
            + f"--public-model {identity['public_model']} --allow-generation"
        ),
    }
    blocked_path = output / f"readiness-blocked-{profile}.json"
    blocked_path.parent.mkdir(parents=True, exist_ok=True)
    blocked_path.write_text(json.dumps(blocked, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    return {**blocked, "blocked_output": str(blocked_path)}


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--identity", type=Path, default=DEFAULT_IDENTITY)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--profile", choices=sorted(runner.PROFILES), default="smoke")
    parser.add_argument("--dataset-evidence", type=Path)
    arguments = parser.parse_args(argv or sys.argv[1:])
    try:
        result = prepare(
            arguments.identity, arguments.output, arguments.profile, arguments.dataset_evidence
        )
        print(json.dumps(result, sort_keys=True))
        return 3
    except (OSError, ValueError, json.JSONDecodeError) as error:
        print(f"error: {error}", file=sys.stderr)
        return 2


if __name__ == "__main__":
    raise SystemExit(main())
