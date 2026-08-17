"""Launch EvalScope without exposing the API key in the process command line."""

import json
import hashlib
import os
import sys


def consume_private_option(name: str) -> str:
    if name not in sys.argv:
        return ""
    index = sys.argv.index(name)
    if index + 1 >= len(sys.argv):
        raise SystemExit(f"{name} requires a value")
    value = sys.argv[index + 1]
    del sys.argv[index:index + 2]
    return value


def disable_bfcl_openai_retries() -> None:
    """Keep BFCL's private OpenAI client from retrying failed samples."""
    from bfcl_eval.model_handler.api_inference.openai_completion import OpenAICompletionsHandler

    original_build_client_kwargs = OpenAICompletionsHandler._build_client_kwargs

    def build_client_kwargs(handler: OpenAICompletionsHandler) -> dict:
        kwargs = original_build_client_kwargs(handler)
        kwargs["max_retries"] = 0
        return kwargs

    OpenAICompletionsHandler._build_client_kwargs = build_client_kwargs


def pin_harbor_dataset(dataset_ref: str) -> None:
    from harbor.models.job.config import DatasetConfig

    original_init = DatasetConfig.__init__

    def init(config: DatasetConfig, **data) -> None:
        name = str(data.get("name") or "")
        if name.startswith("terminal-bench/"):
            data["ref"] = dataset_ref
        original_init(config, **data)

    DatasetConfig.__init__ = init


def bind_bfcl_samples(path: str, expected_sha256: str) -> None:
    with open(path, "rb") as source:
        payload = source.read()
    actual_sha256 = hashlib.sha256(payload).hexdigest()
    if not expected_sha256 or actual_sha256 != expected_sha256:
        raise SystemExit(
            f"BFCL verifier source SHA-256 mismatch: expected {expected_sha256}, got {actual_sha256}"
        )
    rows = [json.loads(line) for line in payload.decode("utf-8").splitlines() if line]
    if not rows:
        raise SystemExit("BFCL verifier source is empty")
    expected_by_category = {}
    observed_ids = set()
    for row in rows:
        sample_id = str(row.get("sample_id") or "")
        category = str(row.get("category") or "")
        if not sample_id or not category or sample_id in observed_ids:
            raise SystemExit("BFCL verifier source has invalid or duplicate sample IDs")
        if row.get("record", {}).get("id") != sample_id:
            raise SystemExit(f"BFCL verifier row identity mismatch for {sample_id}")
        ground_truth = row.get("ground_truth")
        if ground_truth is not None and ground_truth.get("id") != sample_id:
            raise SystemExit(f"BFCL verifier ground-truth identity mismatch for {sample_id}")
        observed_ids.add(sample_id)
        expected_by_category.setdefault(category, []).append(row)
    from evalscope.benchmarks.bfcl.v4 import utils

    original_load = utils.load_bfcl_data

    def load_bfcl_data(categories: list[str]):
        test_entries, ground_truth = original_load(categories)
        frozen_tests = {}
        frozen_truth = {}
        for category in categories:
            expected = expected_by_category.get(category)
            if not expected:
                raise ValueError(f"BFCL verifier source has no rows for category {category!r}")
            actual_tests = {str(entry.get("id")): entry for entry in test_entries.get(category, [])}
            actual_truth = {str(entry.get("id")): entry for entry in ground_truth.get(category, [])}
            frozen_tests[category] = []
            frozen_truth[category] = []
            for row in expected:
                sample_id = row["sample_id"]
                if actual_tests.get(sample_id) != row["record"]:
                    raise ValueError(f"BFCL package question differs for {sample_id}")
                expected_truth = row["ground_truth"]
                if actual_truth.get(sample_id) != expected_truth:
                    raise ValueError(f"BFCL package ground truth differs for {sample_id}")
                frozen_tests[category].append(actual_tests[sample_id])
                if expected_truth is not None:
                    frozen_truth[category].append(actual_truth[sample_id])
        return frozen_tests, frozen_truth

    utils.load_bfcl_data = load_bfcl_data
    from evalscope.benchmarks.bfcl.v4 import bfcl_v4_adapter

    bfcl_v4_adapter.load_bfcl_data = load_bfcl_data


def main() -> None:
    api_key = os.environ.pop("AUTO_EVAL_API_KEY", "").strip()
    if not api_key:
        raise SystemExit("AUTO_EVAL_API_KEY is required")

    command = sys.argv[1] if len(sys.argv) > 1 else ""
    if command == "eval":
        harbor_ref = consume_private_option("--auto-harbor-dataset-ref")
        bfcl_verifier_source = consume_private_option("--auto-bfcl-verifier-source")
        bfcl_verifier_sha256 = consume_private_option("--auto-bfcl-verifier-sha256")
        # EvalScope 1.8.0 gives TaskConfig.api_key the truthy default "EMPTY",
        # which overrides EVALSCOPE_API_KEY. Mutating sys.argv after Python has
        # started keeps the real key out of the OS process command line, while
        # TaskConfig.to_dict removes api_key from logs and persisted configs.
        sys.argv.extend(("--api-key", api_key))
        if "bfcl_v4" in sys.argv:
            disable_bfcl_openai_retries()
            if not bfcl_verifier_source or not bfcl_verifier_sha256:
                raise SystemExit("BFCL evaluation requires an exact frozen verifier source")
            bind_bfcl_samples(bfcl_verifier_source, bfcl_verifier_sha256)
        if "terminal_bench_v2_1" in sys.argv and harbor_ref:
            pin_harbor_dataset(harbor_ref)
    elif command == "perf":
        from evalscope.perf.arguments import Arguments

        original_to_dict = Arguments.to_dict

        def redacted_to_dict(arguments: Arguments) -> dict:
            config = original_to_dict(arguments)
            config["api_key"] = None
            headers = dict(config.get("headers") or {})
            if "Authorization" in headers:
                headers["Authorization"] = "[REDACTED]"
            config["headers"] = headers
            return config

        def redacted_str(arguments: Arguments) -> str:
            return json.dumps(redacted_to_dict(arguments), indent=4, default=str, ensure_ascii=False)

        # Perf only supports an argument-based token. Inject it after Python
        # starts, then redact both logging and persisted benchmark arguments.
        Arguments.to_dict = redacted_to_dict
        Arguments.__str__ = redacted_str
        sys.argv.extend(("--api-key", api_key))
    else:
        raise SystemExit("secure_cli.py supports only EvalScope eval and perf")
    from evalscope.cli.cli import run_cmd

    try:
        run_cmd()
    finally:
        if command == "eval":
            # EvalScope 1.8.0 registers sandbox cleanup with atexit, after
            # Python's worker executors have already started shutting down.
            # Stop the process-level service while its executor is still live.
            from evalscope.api.sandbox import get_sandbox_service

            get_sandbox_service().shutdown_all()


if __name__ == "__main__":
    main()
