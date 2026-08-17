#!/usr/bin/env python3
"""Attest a TEI instance and prove its exact 32K input boundary."""

from __future__ import annotations

import argparse
import json
import os
import sys
import time
import urllib.error
import urllib.request
from pathlib import Path
from typing import Any


EXPECTED_MODEL_ID = "/models/mmbert-embed-32k-2d-matryoshka"
EXPECTED_SERVED_MODEL = "router-mmbert-22l-768d"
EXPECTED_DIMENSION = 768
EXPECTED_MAX_INPUT_TOKENS = 32768
EXPECTED_MAX_BATCH_TOKENS = 262176
EXPECTED_MAX_BATCH_REQUESTS = 16
EXPECTED_MAX_CONCURRENT_REQUESTS = 4


def http_request(
    base_url: str,
    path: str,
    payload: dict[str, Any] | None,
    timeout_seconds: int,
) -> tuple[int, dict[str, str], bytes]:
    data = None if payload is None else json.dumps(payload).encode("utf-8")
    request = urllib.request.Request(
        base_url.rstrip("/") + path,
        data=data,
        headers={"Content-Type": "application/json"} if data is not None else {},
        method="POST" if data is not None else "GET",
    )
    try:
        with urllib.request.urlopen(request, timeout=timeout_seconds) as response:
            return response.status, dict(response.headers.items()), response.read()
    except urllib.error.HTTPError as error:
        return error.code, dict(error.headers.items()), error.read()


def json_body(body: bytes, label: str) -> Any:
    try:
        return json.loads(body)
    except json.JSONDecodeError as error:
        raise AssertionError(f"{label} did not return JSON: {body[:512]!r}") from error


def assert_info(
    info: dict[str, Any],
    expected_model_id: str,
    expected_served_model: str,
    expected_model_dtype: str,
    expected_max_input_tokens: int,
    expected_max_batch_tokens: int,
    expected_max_batch_requests: int,
    expected_max_client_batch_size: int,
    expected_max_concurrent_requests: int,
    expected_auto_truncate: bool,
) -> None:
    expected = {
        "model_id": expected_model_id,
        "served_model_name": expected_served_model,
        "model_dtype": expected_model_dtype,
        "max_input_length": expected_max_input_tokens,
        "max_batch_tokens": expected_max_batch_tokens,
        "max_batch_requests": expected_max_batch_requests,
        "max_client_batch_size": expected_max_client_batch_size,
        "max_concurrent_requests": expected_max_concurrent_requests,
        "auto_truncate": expected_auto_truncate,
    }
    mismatches = {
        key: {"expected": value, "actual": info.get(key)}
        for key, value in expected.items()
        if info.get(key) != value
    }

    model_type = info.get("model_type")
    pooling = None
    if isinstance(model_type, dict):
        embedding = model_type.get("embedding")
        if isinstance(embedding, dict):
            pooling = embedding.get("pooling")
    if pooling != "mean":
        mismatches["model_type.embedding.pooling"] = {
            "expected": "mean",
            "actual": pooling,
        }

    if mismatches:
        raise AssertionError("TEI /info attestation failed: " + json.dumps(mismatches, sort_keys=True))


def token_count(base_url: str, text: str, timeout_seconds: int) -> int:
    status, _, body = http_request(
        base_url,
        "/tokenize",
        {"inputs": text, "add_special_tokens": True},
        timeout_seconds,
    )
    if status != 200:
        raise AssertionError(f"/tokenize returned HTTP {status}: {body[:512]!r}")
    tokens = json_body(body, "/tokenize")
    if not isinstance(tokens, list) or len(tokens) != 1 or not isinstance(tokens[0], list):
        raise AssertionError(f"unexpected /tokenize response shape: {str(tokens)[:512]}")
    return len(tokens[0])


def exact_token_text(base_url: str, target: int, timeout_seconds: int) -> str:
    # These separators are intentionally simple. The checker asks TEI itself to
    # count, so it never assumes a tokenizer implementation or special-token count.
    for unit in ("x\n", "a ", "hello\n", "0 "):
        low, high = 0, target + 8
        while low <= high:
            count = (low + high) // 2
            text = unit * count
            actual = token_count(base_url, text, timeout_seconds)
            if actual == target:
                return text
            if actual < target:
                low = count + 1
            else:
                high = count - 1
    raise AssertionError(f"could not construct an input that TEI tokenizes to exactly {target} tokens")


def evidence_response(
    target_tokens: int,
    verified_tokens: int,
    status: int,
    headers: dict[str, str],
    body: bytes,
) -> dict[str, Any]:
    return {
        "target_tokens": target_tokens,
        "verified_tokens": verified_tokens,
        "http_status": status,
        "headers": headers,
        "body_prefix": body[:4096].decode("utf-8", errors="replace"),
    }


def write_json(path: Path, value: Any) -> None:
    path.write_text(json.dumps(value, indent=2, sort_keys=True) + "\n", encoding="utf-8")


def verify_two_input_batch(
    base_url: str,
    evidence_dir: Path,
    timeout_seconds: int,
    served_model: str,
) -> None:
    status, headers, body = http_request(
        base_url,
        "/v1/embeddings",
        {
            "model": served_model,
            "input": ["small batch input one", "small batch input two"],
            "dimensions": EXPECTED_DIMENSION,
        },
        timeout_seconds,
    )
    write_json(
        evidence_dir / "batch-two-inputs.json",
        evidence_response(0, 0, status, headers, body),
    )
    if status != 200:
        raise AssertionError(f"two-input batch must succeed, got HTTP {status}: {body[:512]!r}")

    response = json_body(body, "two-input /v1/embeddings")
    data = response.get("data") if isinstance(response, dict) else None
    if not isinstance(data, list) or len(data) != 2:
        raise AssertionError(f"two-input batch returned {type(data).__name__}, want two embeddings")
    for index, item in enumerate(data):
        vector = item.get("embedding") if isinstance(item, dict) else None
        if not isinstance(vector, list) or len(vector) != EXPECTED_DIMENSION:
            raise AssertionError(f"batch embedding {index} is not {EXPECTED_DIMENSION}d")


def verify_request_tokens(
    base_url: str,
    evidence_dir: Path,
    timeout_seconds: int,
    target_tokens: int,
    repeat: int,
    served_model: str,
) -> list[dict[str, Any]]:
    text = exact_token_text(base_url, target_tokens, timeout_seconds)
    verified_tokens = token_count(base_url, text, timeout_seconds)
    results = []
    for run in range(1, repeat + 1):
        started = time.monotonic()
        status, headers, body = http_request(
            base_url,
            "/v1/embeddings",
            {
                "model": served_model,
                "input": text,
                "dimensions": EXPECTED_DIMENSION,
            },
            timeout_seconds,
        )
        elapsed_seconds = time.monotonic() - started
        response = json_body(body, f"{target_tokens}-token /v1/embeddings")
        data = response.get("data") if isinstance(response, dict) else None
        vector = data[0].get("embedding") if isinstance(data, list) and len(data) == 1 else None
        result = {
            "target_tokens": target_tokens,
            "verified_tokens": verified_tokens,
            "run": run,
            "http_status": status,
            "elapsed_seconds": elapsed_seconds,
            "embedding_dimension": len(vector) if isinstance(vector, list) else None,
            "timing_headers": {
                key.lower(): value
                for key, value in headers.items()
                if key.lower().startswith("x-")
            },
        }
        write_json(evidence_dir / f"request-{target_tokens}-run-{run}.json", result)
        if status != 200:
            raise AssertionError(
                f"{target_tokens}-token request returned HTTP {status}: {body[:512]!r}"
            )
        if not isinstance(vector, list) or len(vector) != EXPECTED_DIMENSION:
            raise AssertionError(
                f"{target_tokens}-token response must contain one {EXPECTED_DIMENSION}d vector"
            )
        compute_tokens = result["timing_headers"].get("x-compute-tokens")
        if compute_tokens != str(target_tokens):
            raise AssertionError(
                f"x-compute-tokens is {compute_tokens!r}, want {target_tokens}"
            )
        results.append(result)
    return results


def verify_boundary(
    base_url: str,
    evidence_dir: Path,
    timeout_seconds: int,
    served_model: str,
) -> None:
    accepted_text = exact_token_text(base_url, EXPECTED_MAX_INPUT_TOKENS, timeout_seconds)
    rejected_text = exact_token_text(base_url, EXPECTED_MAX_INPUT_TOKENS + 1, timeout_seconds)

    # Reject the oversized request first. This evidence survives even if dense
    # 32K CPU attention later exhausts memory or misses the deadline.
    rejected_status, rejected_headers, rejected_body = http_request(
        base_url,
        "/v1/embeddings",
        {
            "model": served_model,
            "input": rejected_text,
            "dimensions": EXPECTED_DIMENSION,
        },
        timeout_seconds,
    )
    rejected_evidence = evidence_response(
        EXPECTED_MAX_INPUT_TOKENS + 1,
        token_count(base_url, rejected_text, timeout_seconds),
        rejected_status,
        rejected_headers,
        rejected_body,
    )
    write_json(evidence_dir / "boundary-32769.json", rejected_evidence)
    if not 400 <= rejected_status < 500:
        raise AssertionError(
            f"32769-token request must fail with 4xx, got HTTP {rejected_status}: {rejected_body[:512]!r}"
        )

    started = time.monotonic()
    try:
        accepted_status, accepted_headers, accepted_body = http_request(
            base_url,
            "/v1/embeddings",
            {
                "model": served_model,
                "input": accepted_text,
                "dimensions": EXPECTED_DIMENSION,
            },
            timeout_seconds,
        )
    except Exception as error:
        write_json(
            evidence_dir / "boundary-32768.json",
            {
                "target_tokens": EXPECTED_MAX_INPUT_TOKENS,
                "verified_tokens": token_count(base_url, accepted_text, timeout_seconds),
                "elapsed_seconds": time.monotonic() - started,
                "exception": repr(error),
            },
        )
        raise

    accepted_evidence = evidence_response(
        EXPECTED_MAX_INPUT_TOKENS,
        token_count(base_url, accepted_text, timeout_seconds),
        accepted_status,
        accepted_headers,
        accepted_body,
    )
    accepted_evidence["elapsed_seconds"] = time.monotonic() - started
    write_json(evidence_dir / "boundary-32768.json", accepted_evidence)
    if accepted_status != 200:
        raise AssertionError(
            f"32768-token request must succeed, got HTTP {accepted_status}: {accepted_body[:512]!r}"
        )

    response = json_body(accepted_body, "/v1/embeddings")
    data = response.get("data") if isinstance(response, dict) else None
    vector = data[0].get("embedding") if isinstance(data, list) and len(data) == 1 else None
    if not isinstance(vector, list) or len(vector) != EXPECTED_DIMENSION:
        raise AssertionError(
            f"32768-token response must contain one {EXPECTED_DIMENSION}d vector, got {type(vector).__name__}"
        )


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--base-url", default=os.environ.get("TEI_BASE_URL", "http://127.0.0.1:18080"))
    parser.add_argument(
        "--evidence-dir",
        default=os.environ.get("TEI_EVIDENCE_DIR", "/tmp/routerdc-tei-evidence"),
    )
    parser.add_argument(
        "--timeout-seconds",
        type=int,
        default=int(os.environ.get("TEI_BOUNDARY_TIMEOUT_SECONDS", "1800")),
    )
    parser.add_argument("--skip-boundary", action="store_true")
    parser.add_argument("--request-tokens", type=int)
    parser.add_argument("--request-repeat", type=int, default=1)
    parser.add_argument("--expected-model-id", default=EXPECTED_MODEL_ID)
    parser.add_argument("--expected-served-model", default=EXPECTED_SERVED_MODEL)
    parser.add_argument("--expected-model-dtype", default="float32")
    parser.add_argument("--expected-max-input-tokens", type=int, default=EXPECTED_MAX_INPUT_TOKENS)
    parser.add_argument("--expected-max-batch-tokens", type=int, default=EXPECTED_MAX_BATCH_TOKENS)
    parser.add_argument("--expected-max-batch-requests", type=int, default=EXPECTED_MAX_BATCH_REQUESTS)
    parser.add_argument(
        "--expected-max-client-batch-size",
        type=int,
        default=EXPECTED_MAX_BATCH_REQUESTS,
    )
    parser.add_argument(
        "--expected-max-concurrent-requests",
        type=int,
        default=EXPECTED_MAX_CONCURRENT_REQUESTS,
    )
    parser.add_argument("--expected-auto-truncate", action="store_true")
    arguments = parser.parse_args()
    if arguments.request_repeat < 1:
        parser.error("--request-repeat must be at least 1")

    evidence_dir = Path(arguments.evidence_dir)
    evidence_dir.mkdir(parents=True, exist_ok=True)

    health_status, health_headers, health_body = http_request(
        arguments.base_url, "/health", None, 10
    )
    write_json(
        evidence_dir / "health.json",
        evidence_response(0, 0, health_status, health_headers, health_body),
    )
    if health_status != 200:
        raise AssertionError(f"TEI /health returned HTTP {health_status}: {health_body[:512]!r}")

    info_status, _, info_body = http_request(arguments.base_url, "/info", None, 10)
    info = json_body(info_body, "/info")
    write_json(evidence_dir / "info.json", info)
    if info_status != 200 or not isinstance(info, dict):
        raise AssertionError(f"TEI /info returned HTTP {info_status}: {info_body[:512]!r}")
    assert_info(
        info,
        arguments.expected_model_id,
        arguments.expected_served_model,
        arguments.expected_model_dtype,
        arguments.expected_max_input_tokens,
        arguments.expected_max_batch_tokens,
        arguments.expected_max_batch_requests,
        arguments.expected_max_client_batch_size,
        arguments.expected_max_concurrent_requests,
        arguments.expected_auto_truncate,
    )

    if arguments.request_tokens is not None:
        results = verify_request_tokens(
            arguments.base_url,
            evidence_dir,
            arguments.timeout_seconds,
            arguments.request_tokens,
            arguments.request_repeat,
            arguments.expected_served_model,
        )
        print(json.dumps({"status": "passed", "evidence_dir": str(evidence_dir), "results": results}))
        return 0

    verify_two_input_batch(
        arguments.base_url,
        evidence_dir,
        min(arguments.timeout_seconds, 60),
        arguments.expected_served_model,
    )

    if not arguments.skip_boundary:
        verify_boundary(
            arguments.base_url,
            evidence_dir,
            arguments.timeout_seconds,
            arguments.expected_served_model,
        )

    print(json.dumps({"status": "passed", "evidence_dir": str(evidence_dir)}, sort_keys=True))
    return 0


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except Exception as error:
        print(f"TEI verification failed: {error}", file=sys.stderr)
        raise
