#!/usr/bin/env python3
"""Fail-closed preflight for an immutable EvalScope verifier holdout."""

from __future__ import annotations

import argparse
import json
import re
import shlex
from pathlib import Path
import sys
from typing import Any

from freeze_dataset_evidence import load_records, logical_content_hash, stable_hash
from quality_report import (
    artifact_sha256,
    build_report,
    load_routes,
    read_json,
    review_artifacts,
)

SHA256 = re.compile(r"^[0-9a-f]{64}$")
MARGIN = re.compile(r"^\s*operational_tie_break_margin\s*:\s*([^\s#]+)")
THINKING_MODES = {"enabled", "disabled"}
EFFORT_LEVELS = {"low", "medium", "high", "xhigh", "max"}


def validate_contract(contract: dict[str, Any]) -> tuple[str, int, int, int, list[str], list[str], str, str]:
    public_model = str(contract.get("public_model") or "").strip()
    context_tokens = contract.get("context_window_tokens")
    max_output_tokens = contract.get("max_output_tokens")
    minimum_ready = contract.get("minimum_ready_candidates")
    thinking_modes = contract.get("thinking_modes")
    effort_levels = contract.get("effort_levels")
    default_thinking = contract.get("default_thinking_mode")
    default_effort = contract.get("default_effort")
    if (
        not public_model
        or not isinstance(context_tokens, int) or isinstance(context_tokens, bool) or context_tokens <= 0
        or not isinstance(max_output_tokens, int) or isinstance(max_output_tokens, bool)
        or max_output_tokens <= 0 or max_output_tokens > context_tokens
        or not isinstance(minimum_ready, int) or isinstance(minimum_ready, bool) or minimum_ready <= 0
        or not isinstance(thinking_modes, list) or not thinking_modes
        or any(not isinstance(mode, str) for mode in thinking_modes)
        or len(thinking_modes) != len(set(thinking_modes))
        or any(mode not in THINKING_MODES for mode in thinking_modes)
        or not isinstance(effort_levels, list)
        or any(not isinstance(effort, str) for effort in effort_levels)
        or len(effort_levels) != len(set(effort_levels))
        or any(effort not in EFFORT_LEVELS for effort in effort_levels)
        or default_thinking not in thinking_modes
    ):
        raise ValueError("advertised_contract requires a complete valid virtual-model contract")
    if "enabled" in thinking_modes:
        if not effort_levels or default_effort not in effort_levels:
            raise ValueError("advertised enabled thinking requires effort levels and a valid default")
    elif effort_levels or default_effort != "":
        raise ValueError("advertised effort levels require enabled thinking")
    return (public_model, context_tokens, max_output_tokens, minimum_ready,
            thinking_modes, effort_levels, default_thinking, default_effort)


def artifact_path(spec: dict[str, Any], label: str) -> Path:
    path = Path(str(spec.get("path") or ""))
    expected = str(spec.get("sha256") or "").strip().lower()
    if not path.is_file() or not SHA256.fullmatch(expected):
        raise ValueError(f"{label} must name an existing file and exact SHA-256")
    actual = artifact_sha256(path)
    if actual != expected:
        raise ValueError(f"{label} SHA-256 mismatch: expected {expected}, got {actual}")
    return path


def production_margin(path: Path) -> float:
    values = []
    for line in path.read_text(encoding="utf-8").splitlines():
        match = MARGIN.match(line)
        if not match:
            continue
        try:
            values.append(float(match.group(1)))
        except ValueError as error:
            raise ValueError("production config has a non-numeric operational tie-break margin") from error
    if any(value != 0 for value in values):
        raise ValueError("production operational tie-break margin must remain 0")
    return 0.0


def validate_profile_evidence(
    path: Path,
    candidates: set[str],
    evaluation_time: int,
    public_model: str,
    required_context_tokens: int,
    required_max_output_tokens: int,
    minimum_ready_candidates: int,
    thinking_modes: list[str],
    effort_levels: list[str],
    default_thinking_mode: str,
    default_effort: str,
) -> dict[tuple[str, str], dict[str, Any]]:
    evidence = read_json(path)
    if (
        evidence.get("schema_version") != 2
        or evidence.get("public_model") != public_model
        or evidence.get("advertised_context_tokens") != required_context_tokens
        or evidence.get("advertised_max_output_tokens") != required_max_output_tokens
        or evidence.get("minimum_ready_candidates") != minimum_ready_candidates
        or evidence.get("advertised_thinking_modes") != thinking_modes
        or evidence.get("advertised_effort_levels") != effort_levels
        or evidence.get("default_thinking_mode") != default_thinking_mode
        or evidence.get("default_effort") != default_effort
        or evidence.get("evaluation_time") != evaluation_time
    ):
        raise ValueError("profile evidence does not match the advertised contract")
    frozen = evidence.get("fixed_candidates")
    if (not isinstance(frozen, list) or any(not isinstance(value, str) for value in frozen)
            or len(frozen) != len(set(frozen)) or set(frozen) != candidates):
        raise ValueError("profile evidence fixed candidate set differs from frozen suite")
    expected_profiles = ({("disabled", "")} if "disabled" in thinking_modes else set()) | (
        {("enabled", effort) for effort in effort_levels} if "enabled" in thinking_modes else set()
    )
    profiles = evidence.get("profiles")
    if not isinstance(profiles, list):
        raise ValueError("profile evidence must contain profile records")
    observed_profiles = set()
    result = {}
    for profile in profiles:
        if not isinstance(profile, dict):
            raise ValueError("profile evidence contains a non-object profile")
        key = (profile.get("thinking_mode"), profile.get("resolved_effort"))
        if key in observed_profiles:
            raise ValueError("profile evidence contains duplicate public profiles")
        observed_profiles.add(key)
        records = profile.get("candidates")
        if not isinstance(records, list):
            raise ValueError("profile evidence profile must contain candidate records")
        observed = set()
        for record in records:
            if not isinstance(record, dict):
                raise ValueError("profile evidence contains a non-object candidate")
            candidate = str(record.get("candidate") or "").strip()
            if not candidate or candidate in observed or candidate not in candidates:
                raise ValueError("profile evidence candidates must be unique members of the frozen suite")
            observed.add(candidate)
            if (record.get("thinking_mode"), record.get("resolved_effort")) != key:
                raise ValueError(f"candidate {candidate!r} profile identity differs from its public profile")
            if record.get("status") != "eligible":
                raise ValueError(f"candidate {candidate!r} does not have eligible profile evidence")
            if not isinstance(record.get("profile_id"), int) or isinstance(record.get("profile_id"), bool) or record["profile_id"] <= 0:
                raise ValueError(f"candidate {candidate!r} has invalid profile_id")
            if not isinstance(record.get("profile_revision"), int) or isinstance(record.get("profile_revision"), bool) or record["profile_revision"] <= 0:
                raise ValueError(f"candidate {candidate!r} has invalid profile_revision")
            if not SHA256.fullmatch(str(record.get("identity_hash") or "")):
                raise ValueError(f"candidate {candidate!r} has invalid identity_hash")
            if not SHA256.fullmatch(str(record.get("revision_hash") or "")):
                raise ValueError(f"candidate {candidate!r} has invalid revision_hash")
            declared_max_output = record.get("declared_max_output_tokens")
            if not isinstance(declared_max_output, int) or isinstance(declared_max_output, bool) or declared_max_output <= 0:
                raise ValueError(f"candidate {candidate!r} has invalid declared max output")
            checked_at = record.get("checked_at")
            expires_at = record.get("expires_at")
            if (not isinstance(checked_at, int) or isinstance(checked_at, bool)
                    or not isinstance(expires_at, int) or isinstance(expires_at, bool)
                    or checked_at <= 0 or checked_at > evaluation_time or expires_at <= evaluation_time):
                raise ValueError(f"candidate {candidate!r} profile evidence is stale or future-dated")
        eligible_output = {candidate: next(
            record["declared_max_output_tokens"] for record in records if record["candidate"] == candidate
        ) for candidate in observed}
        ready_candidates = profile.get("ready_candidates")
        if (not isinstance(ready_candidates, list)
                or any(not isinstance(candidate, str) for candidate in ready_candidates)
                or len(ready_candidates) != len(set(ready_candidates))
                or any(candidate not in candidates for candidate in ready_candidates)):
            raise ValueError("profile evidence has an invalid ready candidate set")
        result[key] = {"output": eligible_output, "declared_ready": set(ready_candidates)}
    if observed_profiles != expected_profiles:
        raise ValueError("profile evidence public profile set differs from advertised contract")
    return result


def validate_capacity_evidence(
    path: Path,
    candidates: set[str],
    evaluation_time: int,
    required_context_tokens: int,
    public_model: str,
    required_max_output_tokens: int,
    minimum_ready_candidates: int,
    thinking_modes: list[str],
    effort_levels: list[str],
    default_thinking_mode: str,
    default_effort: str,
) -> set[str]:
    evidence = read_json(path)
    if (
        evidence.get("schema_version") != 2
        or evidence.get("public_model") != public_model
        or evidence.get("advertised_context_tokens") != required_context_tokens
        or evidence.get("advertised_max_output_tokens") != required_max_output_tokens
        or evidence.get("minimum_ready_candidates") != minimum_ready_candidates
        or evidence.get("advertised_thinking_modes") != thinking_modes
        or evidence.get("advertised_effort_levels") != effort_levels
        or evidence.get("default_thinking_mode") != default_thinking_mode
        or evidence.get("default_effort") != default_effort
        or evidence.get("evaluation_time") != evaluation_time
    ):
        raise ValueError("capacity evidence does not match the advertised contract")
    frozen = evidence.get("fixed_candidates")
    if (not isinstance(frozen, list) or any(not isinstance(value, str) for value in frozen)
            or len(frozen) != len(set(frozen)) or set(frozen) != candidates):
        raise ValueError("capacity evidence fixed candidate set differs from frozen suite")
    records = evidence.get("candidates")
    if not isinstance(records, list):
        raise ValueError("capacity evidence must contain candidate records")
    observed = set()
    for record in records:
        if not isinstance(record, dict):
            raise ValueError("capacity evidence contains a non-object candidate")
        candidate = str(record.get("candidate") or "").strip()
        if not candidate or candidate in observed or candidate not in candidates:
            raise ValueError("capacity evidence candidates must be unique members of the frozen suite")
        observed.add(candidate)
        if not SHA256.fullmatch(str(record.get("capacity_identity_hash") or "")):
            raise ValueError(f"candidate {candidate!r} has invalid capacity_identity_hash")
        if not SHA256.fullmatch(str(record.get("capacity_revision_hash") or "")):
            raise ValueError(f"candidate {candidate!r} has invalid capacity_revision_hash")
        claimed = record.get("claimed_context_tokens")
        verified = record.get("verified_context_tokens")
        level = record.get("verification_level")
        if (
            not isinstance(claimed, int)
            or isinstance(claimed, bool)
            or claimed <= 0
            or not isinstance(verified, int)
            or isinstance(verified, bool)
            or verified <= 0
        ):
            raise ValueError(f"candidate {candidate!r} has invalid claimed/verified context tokens")
        if level not in {"lower_bound", "claimed_window"}:
            raise ValueError(f"candidate {candidate!r} has invalid capacity verification_level")
        if level == "claimed_window" and verified < claimed:
            raise ValueError(
                f"candidate {candidate!r} claimed_window must verify the complete claimed window"
            )
        checked_at = record.get("checked_at")
        expires_at = record.get("expires_at")
        if (
            not isinstance(checked_at, int) or isinstance(checked_at, bool)
            or not isinstance(expires_at, int) or isinstance(expires_at, bool)
            or checked_at <= 0
            or checked_at > evaluation_time
            or expires_at <= evaluation_time
        ):
            raise ValueError(f"candidate {candidate!r} capacity evidence is stale or future-dated")
        if (
            level != "claimed_window"
            or claimed < required_context_tokens
            or verified < required_context_tokens
        ):
            raise ValueError(
                f"candidate {candidate!r} lacks claimed_window verification for advertised contract"
            )
    return observed


def validate_dataset_evidence(
    path: Path,
    holdout_id: str,
    suite: dict[str, Any],
    manifest: dict[str, Any],
) -> int:
    evidence = read_json(path)
    if (
        evidence.get("schema_version") != 1
        or evidence.get("holdout_id") != holdout_id
        or evidence.get("ready") is not True
        or evidence.get("status") != "ready"
    ):
        raise ValueError("dataset evidence is not ready for this immutable holdout")
    records = evidence.get("datasets")
    if not isinstance(records, list) or not records:
        raise ValueError("dataset evidence must contain dataset records")

    profile = str(manifest.get("profile") or "")
    expected_limits = {}
    executed_benchmarks = {
        str(run.get("benchmark_id") or "")
        for run in manifest.get("runs") or []
        if run.get("kind") in {"quality", "tool_protocol", "agent"}
    }
    for benchmark in suite.get("benchmarks") or []:
        benchmark_id = str(benchmark.get("id") or "")
        if benchmark_id not in executed_benchmarks:
            continue
        limit = (benchmark.get("profiles") or {}).get(profile)
        if not isinstance(limit, int) or isinstance(limit, bool) or limit < 0:
            raise ValueError(f"{benchmark_id!r} has no valid frozen limit for profile {profile!r}")
        expected_limits[benchmark_id] = limit
    if set(expected_limits) != executed_benchmarks:
        raise ValueError("execution manifest benchmark set differs from frozen suite")

    observed = set()
    for record in records:
        benchmark_id = str(record.get("benchmark_id") or "")
        if not benchmark_id or benchmark_id in observed:
            raise ValueError("dataset evidence benchmark IDs must be unique and non-empty")
        observed.add(benchmark_id)
        if (
            record.get("upstream_revision_immutable") is not True
            or not str(record.get("upstream_revision") or "").strip()
            or record.get("eligible") is not True
            or record.get("blockers") != []
        ):
            raise ValueError(f"{benchmark_id!r} lacks immutable eligible dataset evidence")
        source = artifact_path(record.get("source") or {}, f"dataset source {benchmark_id!r}")
        upstream_source = artifact_path(
            record.get("upstream_source") or {}, f"upstream dataset source {benchmark_id!r}"
        )
        content_hash = record.get("logical_content_sha256")
        if (
            logical_content_hash(load_records(source, str(record.get("format") or "auto")))
            != content_hash
            or logical_content_hash(
                load_records(upstream_source, str(record.get("upstream_format") or "auto"))
            ) != content_hash
        ):
            raise ValueError(f"{benchmark_id!r} runtime and immutable upstream content differ")
        evalscope_source = artifact_path(
            record.get("evalscope_source") or {}, f"frozen EvalScope source {benchmark_id!r}"
        )
        verifier_records = load_records(evalscope_source, "jsonl")
        if logical_content_hash(verifier_records) != record.get("verifier_content_sha256"):
            raise ValueError(f"{benchmark_id!r} frozen EvalScope content hash is invalid")
        ordered_ids = record.get("ordered_sample_ids")
        verifier_ids = record.get("verifier_sample_ids")
        calibration_ids = record.get("calibration_sample_ids")
        overlap = record.get("calibration_overlap")
        if (
            not isinstance(ordered_ids, list)
            or not ordered_ids
            or len(ordered_ids) != len(set(ordered_ids))
            or record.get("sample_count") != len(ordered_ids)
            or record.get("ordered_sample_ids_sha256") != stable_hash(ordered_ids)
        ):
            raise ValueError(f"{benchmark_id!r} has invalid ordered sample identity evidence")
        if (
            not isinstance(verifier_ids, list)
            or not verifier_ids
            or len(verifier_ids) != len(set(verifier_ids))
            or not set(verifier_ids).issubset(ordered_ids)
            or record.get("verifier_sample_ids_sha256") != stable_hash(verifier_ids)
        ):
            raise ValueError(f"{benchmark_id!r} has invalid verifier sample identity evidence")
        frozen_ids = [str(item.get(record.get("sample_id_field"))) for item in verifier_records]
        if frozen_ids != verifier_ids:
            raise ValueError(f"{benchmark_id!r} frozen EvalScope rows differ from verifier IDs")
        limit = expected_limits.get(benchmark_id, 0)
        if limit > 0 and len(verifier_ids) < limit:
            raise ValueError(
                f"{benchmark_id!r} has fewer frozen verifier samples than the suite profile limit"
            )
        if (
            not isinstance(calibration_ids, list)
            or not isinstance(overlap, list)
            or overlap
            or set(verifier_ids) & set(calibration_ids)
        ):
            raise ValueError(f"{benchmark_id!r} reuses calibration sample IDs")
        binding = record.get("execution_binding")
        if binding not in {"local_dataset", "bfcl_package", "harbor_dataset"}:
            raise ValueError(f"{benchmark_id!r} has unsupported execution binding")
        benchmark_runs = [
            run for run in manifest.get("runs") or [] if run.get("benchmark_id") == benchmark_id
        ]
        for run in benchmark_runs:
            command = run.get("command") or []
            if limit > 0:
                if "--limit" not in command or command[command.index("--limit") + 1] != str(limit):
                    raise ValueError(f"{benchmark_id!r} execution limit differs from frozen suite")
            elif "--limit" in command:
                raise ValueError(f"{benchmark_id!r} unlimited profile unexpectedly has a limit")
            if binding == "local_dataset":
                if "--dataset-args" not in command:
                    raise ValueError(f"{benchmark_id!r} execution has no frozen local dataset")
                actual_args = json.loads(command[command.index("--dataset-args") + 1]).get(
                    record.get("dataset")
                ) or {}
                expected_args = {
                    "dataset_id": record.get("evalscope_dataset_id"),
                    "subset_list": [record.get("evalscope_subset")],
                }
                if any(actual_args.get(key) != value for key, value in expected_args.items()):
                    raise ValueError(f"{benchmark_id!r} execution uses a different frozen dataset")
            elif binding == "harbor_dataset":
                if (
                    "--auto-harbor-dataset-ref" not in command
                    or command[command.index("--auto-harbor-dataset-ref") + 1]
                    != record.get("upstream_revision")
                ):
                    raise ValueError(f"{benchmark_id!r} execution does not pin the Harbor dataset ref")
            else:
                execution_args = record.get("execution_args") or {}
                package_spec = str(execution_args.get("package_spec") or "")
                if package_spec and package_spec not in command:
                    raise ValueError(f"{benchmark_id!r} execution does not pin the BFCL package")
                for index, package_artifact in enumerate(execution_args.get("package_artifacts") or []):
                    artifact_path(package_artifact, f"{benchmark_id!r} package artifact[{index}]")
                verifier = record.get("evalscope_source") or {}
                if (
                    "--auto-bfcl-verifier-source" not in command
                    or command[command.index("--auto-bfcl-verifier-source") + 1]
                    != str(verifier.get("path") or "")
                    or "--auto-bfcl-verifier-sha256" not in command
                    or command[command.index("--auto-bfcl-verifier-sha256") + 1]
                    != str(verifier.get("sha256") or "")
                ):
                    raise ValueError(f"{benchmark_id!r} execution does not pin exact BFCL verifier rows")
    if observed != set(expected_limits):
        raise ValueError(
            "dataset evidence benchmark set differs from execution manifest: "
            f"missing={sorted(set(expected_limits) - observed)}, "
            f"extra={sorted(observed - set(expected_limits))}"
        )
    return len(records)


def evaluate(gate_path: Path) -> dict[str, Any]:
    gate = read_json(gate_path)
    if gate.get("schema_version") != 2:
        raise ValueError("readiness manifest schema_version must be 2")
    classification = gate.get("data_classification") or {}
    if (
        classification.get("role") != "immutable_verifier_holdout"
        or classification.get("immutable") is not True
        or classification.get("used_for_calibration") is not False
        or not str(classification.get("holdout_id") or "").strip()
        or not str(classification.get("frozen_at") or "").strip()
    ):
        raise ValueError(
            "data_classification must attest an immutable verifier holdout never used for calibration"
        )
    evaluation_time = gate.get("evaluation_time")
    if not isinstance(evaluation_time, int) or evaluation_time <= 0:
        raise ValueError("evaluation_time must be a positive frozen Unix timestamp")
    contract_values = validate_contract(gate.get("advertised_contract") or {})
    (public_model, required_context_tokens, required_max_output_tokens,
     minimum_ready_candidates, thinking_modes, effort_levels,
     default_thinking_mode, default_effort) = contract_values

    artifacts = gate.get("artifacts") or {}
    suite_path = artifact_path(artifacts.get("suite") or {}, "suite")
    manifest_path = artifact_path(artifacts.get("manifest") or {}, "manifest")
    routes_path = artifact_path(artifacts.get("routes") or {}, "routes")
    dataset_path = artifact_path(artifacts.get("dataset_evidence") or {}, "dataset evidence")
    profile_path = artifact_path(artifacts.get("profile_evidence") or {}, "profile evidence")
    capacity_path = artifact_path(artifacts.get("capacity_evidence") or {}, "capacity evidence")
    production_config_path = artifact_path(
        artifacts.get("production_config") or {}, "production config"
    )
    suite = read_json(suite_path)
    manifest = read_json(manifest_path)
    if manifest.get("suite_sha256") != artifact_sha256(suite_path):
        raise ValueError("execution manifest suite_sha256 does not match the frozen suite")
    if manifest.get("dataset_evidence_sha256") != artifact_sha256(dataset_path):
        raise ValueError("execution manifest is not bound to frozen dataset evidence")
    dataset_count = validate_dataset_evidence(
        dataset_path, classification["holdout_id"], suite, manifest
    )

    expected_reviews = artifacts.get("reviews")
    if not isinstance(expected_reviews, list) or not expected_reviews:
        raise ValueError("readiness manifest must freeze at least one EvalScope review artifact")
    frozen_reviews = {}
    for index, spec in enumerate(expected_reviews):
        path = artifact_path(spec, f"review[{index}]")
        key = str(path)
        if key in frozen_reviews:
            raise ValueError(f"duplicate frozen review path: {key}")
        frozen_reviews[key] = artifact_sha256(path)
    discovered_reviews = {
        item["path"]: item["sha256"] for item in review_artifacts(manifest)
    }
    if frozen_reviews != discovered_reviews:
        raise ValueError("frozen review set does not exactly match completed manifest runs")

    frozen_hashes = {
        artifact_sha256(path)
        for path in (
            suite_path, manifest_path, routes_path, dataset_path, profile_path, capacity_path
        )
    } | set(frozen_reviews.values())
    calibration_hashes = gate.get("calibration_artifact_sha256")
    if not isinstance(calibration_hashes, list) or any(
        not isinstance(value, str) or not SHA256.fullmatch(value) for value in calibration_hashes
    ):
        raise ValueError("calibration_artifact_sha256 must be a list of SHA-256 digests")
    overlap = frozen_hashes & set(calibration_hashes)
    if overlap:
        raise ValueError(f"immutable holdout reuses calibration artifacts: {sorted(overlap)}")

    fixed_arms = [arm for arm in suite.get("arms") or [] if arm.get("mode") == "fixed"]
    fixed_candidate_list = [str(arm.get("candidate") or "").strip() for arm in fixed_arms]
    fixed_ids = [str(arm.get("id") or "").strip() for arm in fixed_arms]
    fixed_models = [str(arm.get("model") or "").strip() for arm in fixed_arms]
    if (not fixed_candidate_list or any(not value for value in fixed_candidate_list + fixed_ids + fixed_models)
            or len(fixed_candidate_list) != len(set(fixed_candidate_list))
            or len(fixed_ids) != len(set(fixed_ids))
            or len(fixed_models) != len(set(fixed_models))):
        raise ValueError("suite has no complete fixed candidate set")
    fixed_candidates = set(fixed_candidate_list)
    if minimum_ready_candidates > len(fixed_candidates):
        raise ValueError("minimum_ready_candidates exceeds the frozen fixed candidate set")
    semantic_models = [
        str(arm.get("model") or "").strip()
        for arm in suite.get("arms") or []
        if arm.get("mode") == "semantic-auto"
    ]
    if semantic_models != [public_model]:
        raise ValueError("advertised public_model must exactly match the suite semantic-auto model")
    profile_matrix = validate_profile_evidence(
        profile_path,
        fixed_candidates,
        evaluation_time,
        public_model,
        required_context_tokens,
        required_max_output_tokens,
        minimum_ready_candidates,
        thinking_modes, effort_levels, default_thinking_mode, default_effort,
    )
    capacity_candidates = validate_capacity_evidence(
        capacity_path,
        fixed_candidates,
        evaluation_time,
        required_context_tokens,
        public_model,
        required_max_output_tokens,
        minimum_ready_candidates,
        thinking_modes, effort_levels, default_thinking_mode, default_effort,
    )
    ready_counts = {}
    for key, profile in profile_matrix.items():
        recomputed = {
            candidate for candidate, max_output in profile["output"].items()
            if max_output >= required_max_output_tokens and candidate in capacity_candidates
        }
        if recomputed != profile["declared_ready"]:
            raise ValueError(f"profile {key!r} declared ready candidates differ from evidence intersection")
        if len(recomputed) < minimum_ready_candidates:
            raise ValueError(f"profile {key!r} cannot satisfy minimum_ready_candidates")
        ready_counts[f"{key[0]}:{key[1]}"] = len(recomputed)
    report = build_report(suite, manifest, load_routes(routes_path), 0.0)
    if report["overall"]["samples"] <= 0 or report["overall"]["unscored_reasons"]:
        raise ValueError("frozen routes do not form a complete zero-tolerance verifier matrix")
    margin = production_margin(production_config_path)
    profile = str(manifest.get("profile") or "smoke")
    return {
        "schema_version": 2,
        "ready": True,
        "holdout_id": classification["holdout_id"],
        "evaluation_time": evaluation_time,
        "gate_manifest_sha256": artifact_sha256(gate_path),
        "checks": {
            "data_role": "immutable_verifier_holdout",
            "suite_manifest_hash_match": True,
            "review_artifacts": len(frozen_reviews),
            "scored_routes": report["overall"]["scored_routes"],
            "fixed_candidates": len(fixed_candidates),
            "advertised_profiles": len(profile_matrix),
            "ready_candidates_by_profile": ready_counts,
            "advertised_context_window_tokens": required_context_tokens,
            "advertised_max_output_tokens": required_max_output_tokens,
            "minimum_ready_candidates": minimum_ready_candidates,
            "production_operational_margin": margin,
            "generation_invoked": False,
            "dataset_evidence_records": dataset_count,
        },
        "live_command": shlex.join([
            "eval/evalscope/run.sh", "run", "--profile", profile,
            "--suite", str(suite_path), "--dataset-evidence", str(dataset_path),
            "--public-model", public_model,
            "--allow-generation",
        ]),
    }


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--gate-manifest", type=Path, required=True)
    parser.add_argument("--out", type=Path, required=True)
    arguments = parser.parse_args(argv or sys.argv[1:])
    try:
        result = evaluate(arguments.gate_manifest)
        arguments.out.parent.mkdir(parents=True, exist_ok=True)
        arguments.out.write_text(json.dumps(result, indent=2, sort_keys=True) + "\n", encoding="utf-8")
        print(json.dumps(result, sort_keys=True))
        return 0
    except (OSError, ValueError, json.JSONDecodeError) as error:
        print(f"error: {error}", file=sys.stderr)
        return 2


if __name__ == "__main__":
    raise SystemExit(main())
