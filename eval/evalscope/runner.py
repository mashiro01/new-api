#!/usr/bin/env python3
"""Build and run a reproducible EvalScope matrix without exposing credentials."""

from __future__ import annotations

import argparse
import hashlib
import json
import os
from pathlib import Path
import shlex
import subprocess
import sys
from typing import Any
from urllib.parse import urlparse

HERE = Path(__file__).resolve().parent
DEFAULT_SUITE = HERE / "suite.json"
DEFAULT_OUTPUT = Path("/tmp/new-api-evalscope")
PROFILES = {"smoke", "formal"}


def stable_json(value: Any) -> str:
    return json.dumps(value, ensure_ascii=False, sort_keys=True, separators=(",", ":"))


def load_suite(path: Path) -> dict[str, Any]:
    with path.open(encoding="utf-8") as handle:
        suite = json.load(handle)
    validate_suite(suite)
    return suite


def validate_suite(suite: dict[str, Any]) -> None:
    if suite.get("schema_version") != 1:
        raise ValueError("schema_version must be 1")
    if suite.get("evalscope_version") != "1.8.0":
        raise ValueError("evalscope_version must be pinned to 1.8.0")
    if suite.get("python_version") != "3.12":
        raise ValueError("python_version must be pinned to 3.12")
    arms = suite.get("arms") or []
    if len(arms) < 2 or len({arm.get("id") for arm in arms}) != len(arms):
        raise ValueError("arms must contain at least two unique IDs")
    modes = [arm.get("mode") for arm in arms]
    if set(modes) - {"fixed", "semantic-auto"}:
        raise ValueError("arm mode must be fixed or semantic-auto")
    if modes.count("semantic-auto") != 1 or modes.count("fixed") < 1:
        raise ValueError("arms must contain one semantic-auto and at least one fixed model")
    if any(not arm.get("model") for arm in arms):
        raise ValueError("every arm must name a public model alias")
    fixed_candidates = [arm.get("candidate") for arm in arms if arm.get("mode") == "fixed"]
    if any(not candidate for candidate in fixed_candidates) or len(set(fixed_candidates)) != len(fixed_candidates):
        raise ValueError("fixed arms must name unique RouterDC candidates")
    if any(arm.get("candidate") for arm in arms if arm.get("mode") == "semantic-auto"):
        raise ValueError("the semantic-auto arm must not name a fixed candidate")

    benchmarks = suite.get("benchmarks") or []
    if len({item.get("id") for item in benchmarks}) != len(benchmarks):
        raise ValueError("benchmark IDs must be unique")
    for item in benchmarks:
        if item.get("kind") not in {"quality", "tool_protocol", "agent"}:
            raise ValueError(f"unsupported benchmark kind: {item.get('kind')}")
        if item.get("api_url_style", "endpoint") not in {"endpoint", "openai_base"}:
            raise ValueError(f"{item.get('id')}: unsupported api_url_style")
        # EvalScope 1.8.0 treats retries as total attempts. A value of 0
        # skips the HTTP call entirely, so 1 means one attempt and zero retries.
        if merged_generation(suite, item).get("retries") != 1:
            raise ValueError(f"{item.get('id')}: EvalScope attempts must be 1 (zero retries)")
        profiles = item.get("profiles") or {}
        if set(profiles) != PROFILES or any(not isinstance(value, int) or value < 0 for value in profiles.values()):
            raise ValueError(f"{item.get('id')}: profiles must define non-negative smoke and formal limits")

    pairs: dict[str, dict[str, dict[str, Any]]] = {}
    for item in suite.get("performance") or []:
        if not set(item.get("profiles") or []).issubset(PROFILES):
            raise ValueError(f"{item.get('id')}: invalid profile")
        if item.get("kind") != "cache":
            continue
        phase = item.get("cache_phase")
        if phase not in {"cold", "warm"}:
            raise ValueError(f"{item.get('id')}: cache_phase must be cold or warm")
        pairs.setdefault(str(item.get("cache_pair")), {})[phase] = item
    for pair_id, phases in pairs.items():
        if set(phases) != {"cold", "warm"}:
            raise ValueError(f"{pair_id}: cache pair requires cold and warm phases")
        cold, warm = phases["cold"], phases["warm"]
        for key in ("dataset", "args", "profiles"):
            if cold.get(key) != warm.get(key):
                raise ValueError(f"{pair_id}: cold and warm {key} must match exactly")


def validate_url(url: str) -> None:
    parsed = urlparse(url)
    if parsed.path.rstrip("/") != "/v1/chat/completions":
        raise ValueError("evaluation API URLs must end in /v1/chat/completions")
    loopback = parsed.hostname in {"127.0.0.1", "localhost", "::1"}
    if parsed.scheme != "https" and not (parsed.scheme == "http" and loopback):
        raise ValueError("evaluation API URLs must use HTTPS or loopback HTTP")


def merged_generation(suite: dict[str, Any], benchmark: dict[str, Any]) -> dict[str, Any]:
    return {**suite["defaults"]["generation_config"], **benchmark.get("generation_config", {})}


def uv_prefix(version: str, python_version: str, packages: list[str]) -> list[str]:
    command = ["uv", "run", "--python", python_version, "--with", f"evalscope=={version}"]
    for package in packages:
        command.extend(("--with", package))
    return command + ["python", str(HERE / "secure_cli.py")]


def build_eval_command(
    suite: dict[str, Any], arm: dict[str, Any], benchmark: dict[str, Any], profile: str,
    api_url: str, output: Path, dataset_record: dict[str, Any] | None = None,
) -> list[str]:
    if benchmark.get("api_url_style") == "openai_base":
        suffix = "/chat/completions"
        if not api_url.endswith(suffix):
            raise ValueError(f"{benchmark.get('id')}: OpenAI endpoint must end in {suffix}")
        api_url = api_url[: -len(suffix)]
    command = uv_prefix(suite["evalscope_version"], suite["python_version"], benchmark.get("packages", []))
    command.extend([
        "eval", "--model", arm["model"], "--model-id", f"{arm['id']}_{benchmark['id']}",
        "--model-args", stable_json({"max_retries": 0}),
        "--api-url", api_url, "--eval-type", suite["defaults"]["eval_type"],
        "--datasets", benchmark["dataset"], "--eval-batch-size", str(suite["defaults"]["eval_batch_size"]),
        "--generation-config", stable_json(merged_generation(suite, benchmark)),
        "--work-dir", str(output / benchmark["id"] / arm["id"]), "--no-timestamp", "--seed", str(suite["seed"]),
        "--ignore-errors",
    ])
    limit = benchmark["profiles"][profile]
    if limit:
        command.extend(("--limit", str(limit)))
    dataset_args = dict(benchmark.get("dataset_args") or {})
    if dataset_record and dataset_record.get("execution_binding") == "local_dataset":
        dataset_args.update({
            "dataset_id": dataset_record["evalscope_dataset_id"],
            "subset_list": [dataset_record["evalscope_subset"]],
        })
    if dataset_args:
        command.extend(("--dataset-args", stable_json({benchmark["dataset"]: dataset_args})))
    if dataset_record and dataset_record.get("execution_binding") == "harbor_dataset":
        command.extend(("--auto-harbor-dataset-ref", dataset_record["upstream_revision"]))
    if dataset_record and dataset_record.get("execution_binding") == "bfcl_package":
        verifier = dataset_record.get("evalscope_source") or {}
        command.extend((
            "--auto-bfcl-verifier-source", str(verifier.get("path") or ""),
            "--auto-bfcl-verifier-sha256", str(verifier.get("sha256") or ""),
        ))
    if benchmark.get("sandbox"):
        command.extend(("--sandbox", stable_json(benchmark["sandbox"])))
    if suite["defaults"].get("collect_perf"):
        command.append("--collect-perf")
    return command


def build_perf_command(suite: dict[str, Any], arm: dict[str, Any], benchmark: dict[str, Any], api_url: str, tokenizer: str, output: Path) -> list[str]:
    return uv_prefix(suite["evalscope_version"], suite["python_version"], []) + [
        "perf", "--name", benchmark["id"], "--model", arm["model"], "--api", "openai",
        "--url", api_url, "--tokenizer-path", tokenizer, "--dataset", benchmark["dataset"],
        "--stream", "--temperature", "0", "--seed", str(suite["seed"]), "--warmup-num", "0",
        "--outputs-dir", str(output / benchmark["id"] / arm["id"]), *benchmark["args"],
    ]


def build_plan(
    suite: dict[str, Any], profile: str, api_urls: dict[str, str], tokenizer: str,
    output: Path, arm_ids: set[str], benchmark_ids: set[str],
    dataset_records: dict[str, dict[str, Any]] | None = None,
) -> list[dict[str, Any]]:
    arms = [arm for arm in suite["arms"] if not arm_ids or arm["id"] in arm_ids]
    known_arms = {arm["id"] for arm in suite["arms"]}
    if arm_ids - known_arms:
        raise ValueError(f"unknown arms: {', '.join(sorted(arm_ids - known_arms))}")
    all_benchmarks = suite["benchmarks"] + suite["performance"]
    known_benchmarks = {item["id"] for item in all_benchmarks}
    if benchmark_ids - known_benchmarks:
        raise ValueError(f"unknown benchmarks: {', '.join(sorted(benchmark_ids - known_benchmarks))}")
    selected = [item for item in all_benchmarks if profile in (item.get("profiles") if isinstance(item.get("profiles"), list) else item.get("profiles", {})) and (not benchmark_ids or item["id"] in benchmark_ids)]
    plan = []
    for arm in arms:
        api_url = api_urls[arm["mode"]]
        for benchmark in selected:
            dataset_record = (dataset_records or {}).get(benchmark["id"])
            command = (build_perf_command(suite, arm, benchmark, api_url, tokenizer, output) if benchmark["kind"] in {"performance", "cache"} else build_eval_command(suite, arm, benchmark, profile, api_url, output, dataset_record))
            plan.append({
                "arm_id": arm["id"], "model": arm["model"], "mode": arm["mode"],
                "benchmark_id": benchmark["id"], "kind": benchmark["kind"],
                "metric": benchmark.get("metric"), "cache_pair": benchmark.get("cache_pair"),
                "cache_phase": benchmark.get("cache_phase"), "command": command,
                "dataset_sample_ids_sha256": (
                    dataset_record.get("verifier_sample_ids_sha256") if dataset_record else None
                ),
                "status": "planned", "output_dir": command[command.index("--work-dir") + 1] if "--work-dir" in command else command[command.index("--outputs-dir") + 1],
            })
    return plan


def write_manifest(
    path: Path, suite_path: Path, suite: dict[str, Any], profile: str,
    plan: list[dict[str, Any]], dataset_evidence_path: Path | None = None,
) -> None:
    config_bytes = suite_path.read_bytes()
    payload = {
        "schema_version": 1, "profile": profile, "evalscope_version": suite["evalscope_version"], "python_version": suite["python_version"],
        "suite_sha256": hashlib.sha256(config_bytes).hexdigest(), "result_schema": str(HERE / "result.schema.json"),
        "cache_semantics": "cold is the first pass; warm is its immediate exact replay; no upstream cache flush is implied",
        "dataset_evidence_sha256": (
            hashlib.sha256(dataset_evidence_path.read_bytes()).hexdigest()
            if dataset_evidence_path else None
        ),
        "runs": plan,
    }
    path.parent.mkdir(parents=True, exist_ok=True)
    temporary = path.with_suffix(path.suffix + ".tmp")
    temporary.write_text(json.dumps(payload, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
    os.chmod(temporary, 0o600)
    temporary.replace(path)


def write_result_template(path: Path, suite_path: Path, profile: str, plan: list[dict[str, Any]]) -> None:
    if path.exists():
        return
    suite_hash = hashlib.sha256(suite_path.read_bytes()).hexdigest()
    payload = {
        "schema_version": 1,
        "experiment_id": f"evalscope-{profile}-{suite_hash[:12]}",
        "suite_sha256": suite_hash,
        "runs": [
            {
                "arm_id": item["arm_id"], "model": item["model"],
                "benchmark_id": item["benchmark_id"], "kind": item["kind"],
                "status": item["status"], "cache_pair": item["cache_pair"],
                "cache_phase": item["cache_phase"], "scores": {}, "latency": {},
                "usage_cost": {}, "artifacts": [],
            }
            for item in plan
        ],
    }
    path.parent.mkdir(parents=True, exist_ok=True)
    temporary = path.with_suffix(path.suffix + ".tmp")
    temporary.write_text(json.dumps(payload, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
    os.chmod(temporary, 0o600)
    temporary.replace(path)


def apply_sample_limit(plan: list[dict[str, Any]], limit: int | None) -> None:
    if limit is None:
        return
    if limit < 1:
        raise ValueError("--limit must be positive")
    if any(item["kind"] in {"performance", "cache"} for item in plan):
        raise ValueError("--limit applies only to quality, tool-protocol, and agent benchmarks")
    for item in plan:
        command = item["command"]
        if "--limit" in command:
            command[command.index("--limit") + 1] = str(limit)
        else:
            command.extend(("--limit", str(limit)))


def parse_args(argv: list[str]) -> argparse.Namespace:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("command", choices=("validate", "plan", "run"))
    parser.add_argument("--suite", type=Path, default=DEFAULT_SUITE)
    parser.add_argument("--profile", choices=sorted(PROFILES), default="smoke")
    parser.add_argument("--output", type=Path, default=DEFAULT_OUTPUT)
    parser.add_argument("--arm", action="append", default=[])
    parser.add_argument("--benchmark", action="append", default=[])
    parser.add_argument("--limit", type=int)
    parser.add_argument("--dataset-evidence", type=Path)
    parser.add_argument(
        "--public-model",
        help="expected public model of the suite's semantic-auto arm",
    )
    parser.add_argument(
        "--allow-generation",
        action="store_true",
        help="explicitly authorize provider generation for the run command",
    )
    return parser.parse_args(argv)


def main(argv: list[str] | None = None) -> int:
    args = parse_args(argv or sys.argv[1:])
    try:
        suite = load_suite(args.suite)
        if args.command == "validate":
            print(f"valid: {args.suite} (EvalScope {suite['evalscope_version']})")
            return 0
        api_urls = {
            "fixed": os.getenv("AUTO_EVAL_FIXED_API_URL", "https://fixed-gateway.invalid/v1/chat/completions"),
            "semantic-auto": os.getenv("AUTO_EVAL_AUTO_API_URL", "https://auto-gateway.invalid/v1/chat/completions"),
        }
        tokenizer = os.getenv("AUTO_EVAL_TOKENIZER_PATH", "TOKENIZER_PATH_REQUIRED_FOR_LIVE_PERF")
        if args.command == "run":
            if not args.allow_generation:
                raise ValueError("live run requires explicit --allow-generation")
            semantic_models = [
                arm["model"] for arm in suite["arms"] if arm["mode"] == "semantic-auto"
            ]
            if not args.public_model or semantic_models != [args.public_model]:
                raise ValueError(
                    "live run requires --public-model matching the suite semantic-auto arm"
                )
            for api_url in api_urls.values():
                validate_url(api_url)
            if not os.getenv("AUTO_EVAL_FIXED_API_KEY", "").strip():
                raise ValueError("AUTO_EVAL_FIXED_API_KEY is required for a live run")
            if not os.getenv("AUTO_EVAL_AUTO_API_KEY", "").strip():
                raise ValueError("AUTO_EVAL_AUTO_API_KEY is required for a live run")
        dataset_records = None
        if args.dataset_evidence:
            evidence = json.loads(args.dataset_evidence.read_text(encoding="utf-8"))
            if evidence.get("schema_version") != 1 or evidence.get("ready") is not True:
                raise ValueError("dataset evidence must be schema v1 and ready")
            records = evidence.get("datasets")
            if not isinstance(records, list):
                raise ValueError("dataset evidence has no dataset records")
            dataset_records = {record["benchmark_id"]: record for record in records}
            if len(dataset_records) != len(records):
                raise ValueError("dataset evidence benchmark IDs must be unique")
        if args.command == "run" and [
            arm["model"] for arm in suite["arms"] if arm["mode"] == "semantic-auto"
        ] == ["newapi-auto"] and not dataset_records:
            raise ValueError("newapi-auto live run requires ready --dataset-evidence")
        plan = build_plan(
            suite, args.profile, api_urls, tokenizer, args.output, set(args.arm),
            set(args.benchmark), dataset_records,
        )
        apply_sample_limit(plan, args.limit)
        if args.command == "run" and any(item["kind"] in {"performance", "cache"} for item in plan) and not os.getenv("AUTO_EVAL_TOKENIZER_PATH", "").strip():
            raise ValueError("AUTO_EVAL_TOKENIZER_PATH is required for performance runs")
        manifest = args.output / f"manifest-{args.profile}.json"
        result_template = args.output / f"results-{args.profile}.json"
        write_manifest(manifest, args.suite, suite, args.profile, plan, args.dataset_evidence)
        write_result_template(result_template, args.suite, args.profile, plan)
        if args.command == "plan":
            for item in plan:
                print(shlex.join(item["command"]))
            print(f"manifest: {manifest}")
            return 0
        for item in plan:
            item["status"] = "running"
            write_manifest(manifest, args.suite, suite, args.profile, plan, args.dataset_evidence)
            try:
                child_environment = os.environ.copy()
                key_variable = "AUTO_EVAL_AUTO_API_KEY" if item["mode"] == "semantic-auto" else "AUTO_EVAL_FIXED_API_KEY"
                child_environment["AUTO_EVAL_API_KEY"] = child_environment[key_variable]
                subprocess.run(item["command"], check=True, env=child_environment)
            except subprocess.CalledProcessError:
                item["status"] = "failed"
                write_manifest(manifest, args.suite, suite, args.profile, plan, args.dataset_evidence)
                raise
            item["status"] = "completed"
            write_manifest(manifest, args.suite, suite, args.profile, plan, args.dataset_evidence)
        return 0
    except (OSError, ValueError, json.JSONDecodeError, subprocess.CalledProcessError) as error:
        print(f"error: {error}", file=sys.stderr)
        return 2


if __name__ == "__main__":
    raise SystemExit(main())
