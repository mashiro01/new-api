import copy
import json
import os
from pathlib import Path
import sys
import tempfile
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parent))
import runner


class RunnerTest(unittest.TestCase):
    def setUp(self):
        self.suite = runner.load_suite(runner.DEFAULT_SUITE)

    def test_suite_has_exact_comparison_arms(self):
        self.assertEqual("3.12", self.suite["python_version"])
        self.assertEqual(4, sum(arm["mode"] == "fixed" for arm in self.suite["arms"]))
        self.assertEqual(1, sum(arm["mode"] == "semantic-auto" for arm in self.suite["arms"]))
        self.assertEqual(
            {"opus48", "sonnet5", "opus46", "deepseekv4-flash"},
            {arm["candidate"] for arm in self.suite["arms"] if arm["mode"] == "fixed"},
        )
        self.assertEqual(
            {
                "coding-auto-eval-opus48",
                "coding-auto-eval-sonnet5",
                "coding-auto-eval-opus46",
                "coding-auto-eval-deepseekv4-flash",
            },
            {arm["model"] for arm in self.suite["arms"] if arm["mode"] == "fixed"},
        )
        semantic_auto = next(arm for arm in self.suite["arms"] if arm["mode"] == "semantic-auto")
        self.assertEqual("coding-auto-eval", semantic_auto["model"])
        for benchmark in self.suite["benchmarks"]:
            if benchmark.get("sandbox"):
                self.assertIn("evalscope[sandbox]==1.8.0", benchmark["packages"])
        bfcl = next(benchmark for benchmark in self.suite["benchmarks"] if benchmark["id"] == "bfcl_v4")
        self.assertIs(True, bfcl["dataset_args"]["extra_params"]["is_fc_model"])
        self.assertEqual("openai_base", bfcl["api_url_style"])
        self.assertIn("soundfile==0.13.1", bfcl["packages"])

    def test_validator_allows_candidate_pool_to_grow_or_shrink(self):
        smaller = copy.deepcopy(self.suite)
        smaller["arms"] = [smaller["arms"][0], smaller["arms"][-1]]
        runner.validate_suite(smaller)
        larger = copy.deepcopy(self.suite)
        larger["arms"].insert(-1, {"id": "fixed-future", "model": "future-model", "candidate": "future", "mode": "fixed"})
        runner.validate_suite(larger)

    def test_validator_rejects_candidate_alias_ambiguity(self):
        broken = copy.deepcopy(self.suite)
        broken["arms"][1]["candidate"] = broken["arms"][0]["candidate"]
        with self.assertRaisesRegex(ValueError, "unique RouterDC candidates"):
            runner.validate_suite(broken)

    def test_cache_pair_is_an_exact_replay(self):
        broken = copy.deepcopy(self.suite)
        broken["performance"][-1]["args"][-1] = "41"
        with self.assertRaisesRegex(ValueError, "must match exactly"):
            runner.validate_suite(broken)

    def test_scoring_runs_disable_harness_retries_and_keep_failures(self):
        plan = runner.build_plan(
            self.suite,
            "smoke",
            {"fixed": "https://fixed.invalid/v1/chat/completions", "semantic-auto": "https://auto.invalid/v1/chat/completions"},
            "tokenizer",
            Path("/tmp/eval"),
            {"semantic-auto"},
            {"live_code_bench"},
        )

        command = plan[0]["command"]
        generation = command[command.index("--generation-config") + 1]
        model_args = command[command.index("--model-args") + 1]
        self.assertIn('"retries":1', generation)
        self.assertEqual('{"max_retries":0}', model_args)
        self.assertIn("--ignore-errors", command)

        broken = copy.deepcopy(self.suite)
        broken["benchmarks"][0]["generation_config"] = {"retries": 2}
        with self.assertRaisesRegex(ValueError, "attempts must be 1"):
            runner.validate_suite(broken)

    def test_sample_limit_rewrites_scoring_plan(self):
        plan = runner.build_plan(
            self.suite,
            "smoke",
            {"fixed": "https://fixed.invalid/v1/chat/completions", "semantic-auto": "https://auto.invalid/v1/chat/completions"},
            "tokenizer",
            Path("/tmp/eval"),
            {"semantic-auto"},
            {"humaneval"},
        )

        runner.apply_sample_limit(plan, 1)

        self.assertEqual("1", plan[0]["command"][plan[0]["command"].index("--limit") + 1])

    def test_dataset_evidence_binds_scoring_command_to_frozen_local_rows(self):
        record = {
            "benchmark_id": "humaneval",
            "execution_binding": "local_dataset",
            "evalscope_dataset_id": "/tmp/frozen/humaneval",
            "evalscope_subset": "default",
            "verifier_sample_ids_sha256": "a" * 64,
        }
        plan = runner.build_plan(
            self.suite,
            "smoke",
            {"fixed": "https://fixed.invalid/v1/chat/completions", "semantic-auto": "https://auto.invalid/v1/chat/completions"},
            "tokenizer",
            Path("/tmp/eval"),
            {"semantic-auto"},
            {"humaneval"},
            {"humaneval": record},
        )

        command = plan[0]["command"]
        dataset_args = json.loads(command[command.index("--dataset-args") + 1])
        self.assertEqual("/tmp/frozen/humaneval", dataset_args["humaneval"]["dataset_id"])
        self.assertEqual(["default"], dataset_args["humaneval"]["subset_list"])
        self.assertEqual("a" * 64, plan[0]["dataset_sample_ids_sha256"])

    def test_native_dataset_evidence_pins_harbor_ref_without_overriding_adapter_args(self):
        benchmark = next(
            item for item in self.suite["benchmarks"] if item["id"] == "terminal_bench_2_1"
        )
        record = {
            "execution_binding": "harbor_dataset",
            "upstream_revision": "sha256:" + "b" * 64,
            "verifier_sample_ids_sha256": "c" * 64,
        }

        command = runner.build_eval_command(
            self.suite, self.suite["arms"][-1], benchmark, "smoke",
            "https://auto.invalid/v1/chat/completions", Path("/tmp/eval"), record,
        )

        self.assertEqual(
            record["upstream_revision"],
            command[command.index("--auto-harbor-dataset-ref") + 1],
        )
        dataset_args = json.loads(command[command.index("--dataset-args") + 1])
        self.assertNotIn("dataset_id", dataset_args["terminal_bench_v2_1"])

    def test_native_bfcl_evidence_pins_exact_verifier_rows(self):
        benchmark = next(
            item for item in self.suite["benchmarks"] if item["id"] == "bfcl_v4"
        )
        record = {
            "execution_binding": "bfcl_package",
            "evalscope_source": {"path": "/tmp/bfcl.jsonl", "sha256": "d" * 64},
            "verifier_sample_ids_sha256": "e" * 64,
        }

        command = runner.build_eval_command(
            self.suite, self.suite["arms"][-1], benchmark, "smoke",
            "https://auto.invalid/v1/chat/completions", Path("/tmp/eval"), record,
        )

        self.assertEqual(
            "/tmp/bfcl.jsonl",
            command[command.index("--auto-bfcl-verifier-source") + 1],
        )
        self.assertEqual(
            "d" * 64,
            command[command.index("--auto-bfcl-verifier-sha256") + 1],
        )

    def test_plan_applies_same_benchmark_to_every_arm_without_secret(self):
        plan = runner.build_plan(
            self.suite,
            "smoke",
            {
                "fixed": "https://fixed.invalid/v1/chat/completions",
                "semantic-auto": "https://auto.invalid/v1/chat/completions",
            },
            "tokenizer",
            Path("/tmp/eval"),
            set(),
            {"bfcl_v4"},
        )
        self.assertEqual(5, len(plan))
        self.assertEqual({"bfcl_v4"}, {item["benchmark_id"] for item in plan})
        self.assertTrue(all(item["command"][:5] == ["uv", "run", "--python", "3.12", "--with"] for item in plan))
        self.assertFalse(any("secret" in argument.lower() or "api-key" in argument.lower() for item in plan for argument in item["command"]))
        fixed_urls = {item["command"][item["command"].index("--api-url") + 1] for item in plan if item["mode"] == "fixed"}
        auto_urls = {item["command"][item["command"].index("--api-url") + 1] for item in plan if item["mode"] == "semantic-auto"}
        self.assertEqual({"https://fixed.invalid/v1"}, fixed_urls)
        self.assertEqual({"https://auto.invalid/v1"}, auto_urls)

    def test_openai_base_url_style_rejects_non_chat_endpoint(self):
        bfcl = next(benchmark for benchmark in self.suite["benchmarks"] if benchmark["id"] == "bfcl_v4")
        with self.assertRaisesRegex(ValueError, "OpenAI endpoint must end"):
            runner.build_eval_command(
                self.suite,
                self.suite["arms"][-1],
                bfcl,
                "smoke",
                "https://auto.invalid/v1/responses",
                Path("/tmp/eval"),
            )

    def test_plan_needs_no_credentials_and_writes_private_manifest(self):
        with tempfile.TemporaryDirectory() as directory, patch.dict(os.environ, {}, clear=True):
            result = runner.main(["plan", "--output", directory, "--benchmark", "humaneval"])
            manifest = Path(directory) / "manifest-smoke.json"
            results = Path(directory) / "results-smoke.json"
            self.assertEqual(0, result)
            self.assertTrue(manifest.exists())
            self.assertTrue(results.exists())
            self.assertEqual(0o600, manifest.stat().st_mode & 0o777)
            self.assertEqual(0o600, results.stat().st_mode & 0o777)
            results.write_text('{"preserved":true}\n', encoding="utf-8")
            runner.write_result_template(results, runner.DEFAULT_SUITE, "smoke", [])
            self.assertEqual('{"preserved":true}\n', results.read_text(encoding="utf-8"))

    def test_live_run_requires_credentials_before_spawning(self):
        with tempfile.TemporaryDirectory() as directory, patch.dict(os.environ, {}, clear=True):
            self.assertEqual(2, runner.main(["run", "--output", directory, "--benchmark", "humaneval"]))

    def test_live_run_injects_secret_only_into_child_environment(self):
        secret = "dedicated-eval-secret"
        environment = {
            "AUTO_EVAL_FIXED_API_URL": "http://127.0.0.1:3000/v1/chat/completions",
            "AUTO_EVAL_AUTO_API_URL": "http://127.0.0.1:3000/v1/chat/completions",
            "AUTO_EVAL_FIXED_API_KEY": secret,
            "AUTO_EVAL_AUTO_API_KEY": secret,
        }
        with (
            tempfile.TemporaryDirectory() as directory,
            patch.dict(os.environ, environment, clear=True),
            patch("runner.subprocess.run") as run,
        ):
            result = runner.main([
                "run",
                "--allow-generation",
                "--public-model",
                "coding-auto-eval",
                "--output",
                directory,
                "--arm",
                "semantic-auto",
                "--benchmark",
                "humaneval",
                "--limit",
                "1",
            ])

            self.assertEqual(0, result)
            command = run.call_args.args[0]
            child_environment = run.call_args.kwargs["env"]
            self.assertNotIn(secret, command)
            self.assertNotIn("--api-key", command)
            self.assertEqual(secret, child_environment["AUTO_EVAL_API_KEY"])
            manifest = (Path(directory) / "manifest-smoke.json").read_text(encoding="utf-8")
            self.assertNotIn(secret, manifest)

    def test_live_run_rejects_credentials_without_explicit_generation_switch(self):
        environment = {
            "AUTO_EVAL_FIXED_API_URL": "http://127.0.0.1:3000/v1/chat/completions",
            "AUTO_EVAL_AUTO_API_URL": "http://127.0.0.1:3000/v1/chat/completions",
            "AUTO_EVAL_FIXED_API_KEY": "fixed",
            "AUTO_EVAL_AUTO_API_KEY": "auto",
        }
        with (
            tempfile.TemporaryDirectory() as directory,
            patch.dict(os.environ, environment, clear=True),
            patch("runner.subprocess.run") as run,
        ):
            result = runner.main(["run", "--output", directory, "--benchmark", "humaneval"])

            self.assertEqual(2, result)
            run.assert_not_called()

    def test_live_run_rejects_missing_explicit_public_model(self):
        environment = {
            "AUTO_EVAL_FIXED_API_URL": "http://127.0.0.1:3000/v1/chat/completions",
            "AUTO_EVAL_AUTO_API_URL": "http://127.0.0.1:3000/v1/chat/completions",
            "AUTO_EVAL_FIXED_API_KEY": "fixed",
            "AUTO_EVAL_AUTO_API_KEY": "auto",
        }
        with (
            tempfile.TemporaryDirectory() as directory,
            patch.dict(os.environ, environment, clear=True),
            patch("runner.subprocess.run") as run,
        ):
            result = runner.main([
                "run", "--allow-generation", "--output", directory,
                "--benchmark", "humaneval",
            ])

            self.assertEqual(2, result)
            run.assert_not_called()


if __name__ == "__main__":
    unittest.main()
