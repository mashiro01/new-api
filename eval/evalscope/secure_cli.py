"""Launch EvalScope without exposing the API key in the process command line."""

import json
import os
import sys

from evalscope.cli.cli import run_cmd


def disable_bfcl_openai_retries() -> None:
    """Keep BFCL's private OpenAI client from retrying failed samples."""
    from bfcl_eval.model_handler.api_inference.openai_completion import OpenAICompletionsHandler

    original_build_client_kwargs = OpenAICompletionsHandler._build_client_kwargs

    def build_client_kwargs(handler: OpenAICompletionsHandler) -> dict:
        kwargs = original_build_client_kwargs(handler)
        kwargs["max_retries"] = 0
        return kwargs

    OpenAICompletionsHandler._build_client_kwargs = build_client_kwargs


def main() -> None:
    api_key = os.environ.pop("AUTO_EVAL_API_KEY", "").strip()
    if not api_key:
        raise SystemExit("AUTO_EVAL_API_KEY is required")

    command = sys.argv[1] if len(sys.argv) > 1 else ""
    if command == "eval":
        # EvalScope 1.8.0 gives TaskConfig.api_key the truthy default "EMPTY",
        # which overrides EVALSCOPE_API_KEY. Mutating sys.argv after Python has
        # started keeps the real key out of the OS process command line, while
        # TaskConfig.to_dict removes api_key from logs and persisted configs.
        sys.argv.extend(("--api-key", api_key))
        if "bfcl_v4" in sys.argv:
            disable_bfcl_openai_retries()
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
