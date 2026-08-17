import json
from pathlib import Path
import sys
import tempfile
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parent))
import prepare_newapi_auto
import runner


class PrepareNewAPIAutoTest(unittest.TestCase):
    def test_frozen_suite_targets_newapi_auto_and_reuses_baseline_structure(self):
        identity, suite_path = prepare_newapi_auto.validate_identity(
            prepare_newapi_auto.DEFAULT_IDENTITY
        )
        suite = runner.load_suite(suite_path)
        baseline = runner.load_suite(runner.DEFAULT_SUITE)

        self.assertEqual("newapi-auto", identity["public_model"])
        self.assertEqual(
            ["newapi-auto"],
            [arm["model"] for arm in suite["arms"] if arm["mode"] == "semantic-auto"],
        )
        self.assertEqual(
            [(item["id"], item["kind"]) for item in baseline["benchmarks"]],
            [(item["id"], item["kind"]) for item in suite["benchmarks"]],
        )
        self.assertTrue(identity["reuse_policy"]["task_structure_only"])
        self.assertFalse(identity["reuse_policy"]["baseline_reviews_allowed"])
        self.assertFalse(identity["reuse_policy"]["baseline_routes_allowed"])

    def test_prepare_writes_auditable_blocked_plan_without_credentials(self):
        with tempfile.TemporaryDirectory() as directory:
            output = Path(directory)

            result = prepare_newapi_auto.prepare(
                prepare_newapi_auto.DEFAULT_IDENTITY, output, "smoke"
            )

            self.assertFalse(result["ready"])
            self.assertEqual("blocked", result["status"])
            self.assertFalse(result["generation_invoked"])
            self.assertEqual("newapi-auto", result["public_model"])
            codes = {item["code"] for item in result["blockers"]}
            self.assertIn("profile_certification_evidence_missing", codes)
            self.assertIn("context_capacity_evidence_missing", codes)
            self.assertIn("immutable_dataset_revision_evidence_missing", codes)
            self.assertIn("--public-model newapi-auto", result["live_command_after_readiness"])
            manifest = json.loads(
                Path(result["execution_manifest"]["path"]).read_text(encoding="utf-8")
            )
            self.assertFalse(manifest["generation_authorized"])
            self.assertEqual("newapi-auto", manifest["public_model"])
            self.assertTrue(all(run["status"] == "planned" for run in manifest["runs"]))
            serialized = json.dumps({"result": result, "manifest": manifest})
            self.assertNotIn("api_key", serialized.lower())
            self.assertNotIn("secret", serialized.lower())
            self.assertTrue(all(".invalid" in " ".join(run["command"]) for run in manifest["runs"]))

    def test_cli_returns_distinct_blocked_exit_code(self):
        with tempfile.TemporaryDirectory() as directory:
            result = prepare_newapi_auto.main(["--output", directory, "--profile", "smoke"])

            self.assertEqual(3, result)
            self.assertTrue((Path(directory) / "readiness-blocked-smoke.json").is_file())


if __name__ == "__main__":
    unittest.main()
