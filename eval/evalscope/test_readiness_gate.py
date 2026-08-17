import hashlib
import json
from pathlib import Path
import sys
import tempfile
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parent))
from freeze_dataset_evidence import stable_hash
import readiness_gate


class ReadinessGateTest(unittest.TestCase):
    def write_json(self, path, value):
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(json.dumps(value) + "\n", encoding="utf-8")
        return path

    def sha(self, path):
        return hashlib.sha256(path.read_bytes()).hexdigest()

    def artifact(self, path):
        return {"path": str(path), "sha256": self.sha(path)}

    def fixture(self, root):
        suite = self.write_json(root / "suite.json", {
            "arms": [
                {"id": "fixed", "mode": "fixed", "model": "fixed-a", "candidate": "candidate-a"},
                {"id": "semantic-auto", "mode": "semantic-auto", "model": "newapi-auto"},
            ]
        })
        record = {
            "sample_score": {
                "sample_id": "1",
                "score": {"main_score_name": "acc", "value": {"acc": 1}},
            },
            "messages": [{"role": "user", "content": "solve"}],
        }
        fixed_review = self.write_json(root / "fixed" / "reviews" / "bench_review.jsonl", record)
        auto_review = self.write_json(root / "auto" / "reviews" / "bench_review.jsonl", record)
        manifest = self.write_json(root / "manifest.json", {
            "profile": "smoke",
            "suite_sha256": self.sha(suite),
            "runs": [
                {"arm_id": "fixed", "benchmark_id": "bench", "kind": "quality", "status": "completed", "metric": "acc", "output_dir": str(root / "fixed")},
                {"arm_id": "semantic-auto", "benchmark_id": "bench", "kind": "quality", "status": "completed", "metric": "acc", "output_dir": str(root / "auto")},
            ],
        })
        routes = root / "routes.jsonl"
        routes.write_text(json.dumps({
            "id": "bench/review/1", "selected_model": "candidate-a",
            "status": "routing_decision", "routing_latency_ms": 1,
        }) + "\n", encoding="utf-8")
        dataset_source = root / "dataset.jsonl"
        dataset_source.write_text(json.dumps({"sample_id": "1"}) + "\n", encoding="utf-8")
        frozen_dataset_dir = root / "frozen" / "bench"
        frozen_dataset_dir.mkdir(parents=True)
        frozen_dataset_source = frozen_dataset_dir / "test.jsonl"
        frozen_dataset_source.write_text(
            json.dumps({"sample_id": "1"}) + "\n", encoding="utf-8"
        )
        dataset_evidence = self.write_json(root / "dataset-evidence.json", {
            "schema_version": 1,
            "holdout_id": "holdout-v2",
            "ready": True,
            "status": "ready",
            "datasets": [{
                "benchmark_id": "bench",
                "execution_binding": "local_dataset",
                "execution_args": {},
                "dataset": "bench",
                "config": "default",
                "split": "test",
                "upstream_uri": "hf://datasets/example/bench",
                "upstream_revision": "a" * 40,
                "upstream_revision_immutable": True,
                "format": "jsonl",
                "source": self.artifact(dataset_source),
                "upstream_format": "jsonl",
                "upstream_source": self.artifact(dataset_source),
                "logical_content_sha256": readiness_gate.logical_content_hash([
                    {"sample_id": "1"}
                ]),
                "evalscope_dataset_id": str(frozen_dataset_dir),
                "evalscope_subset": "default",
                "evalscope_source": self.artifact(frozen_dataset_source),
                "verifier_content_sha256": readiness_gate.logical_content_hash([
                    {"sample_id": "1"}
                ]),
                "sample_id_field": "sample_id",
                "sample_count": 1,
                "ordered_sample_ids": ["1"],
                "ordered_sample_ids_sha256": stable_hash(["1"]),
                "verifier_sample_ids": ["1"],
                "verifier_sample_ids_sha256": stable_hash(["1"]),
                "calibration_sample_ids": [],
                "calibration_overlap": [],
                "eligible": True,
                "blockers": [],
            }],
        })
        profiles = self.write_json(root / "profiles.json", {
            "schema_version": 2,
            "public_model": "newapi-auto",
            "advertised_context_tokens": 200000,
            "advertised_max_output_tokens": 100000,
            "minimum_ready_candidates": 1,
            "advertised_thinking_modes": ["disabled"],
            "advertised_effort_levels": [],
            "default_thinking_mode": "disabled",
            "default_effort": "",
            "evaluation_time": 1000,
            "fixed_candidates": ["candidate-a"],
            "profiles": [{
                "thinking_mode": "disabled", "resolved_effort": "",
                "ready_candidates": ["candidate-a"],
                "candidates": [{
                    "candidate": "candidate-a", "profile_id": 1, "profile_revision": 1,
                    "thinking_mode": "disabled", "resolved_effort": "",
                    "status": "eligible", "identity_hash": "a" * 64, "revision_hash": "b" * 64,
                    "declared_max_output_tokens": 100000,
                    "checked_at": 900, "expires_at": 1100,
                }],
            }],
        })
        capacity = self.write_json(root / "capacity.json", {
            "schema_version": 2,
            "public_model": "newapi-auto",
            "advertised_context_tokens": 200000,
            "advertised_max_output_tokens": 100000,
            "minimum_ready_candidates": 1,
            "advertised_thinking_modes": ["disabled"],
            "advertised_effort_levels": [],
            "default_thinking_mode": "disabled",
            "default_effort": "",
            "evaluation_time": 1000,
            "fixed_candidates": ["candidate-a"],
            "candidates": [{
                "candidate": "candidate-a",
                "capacity_identity_hash": "c" * 64,
                "capacity_revision_hash": "d" * 64,
                "claimed_context_tokens": 200000,
                "verified_context_tokens": 200000,
                "verification_level": "claimed_window",
                "checked_at": 900,
                "expires_at": 1100,
            }],
        })
        production = root / "production.yaml"
        production.write_text("router_dc:\n  operational_tie_break_margin: 0\n", encoding="utf-8")
        suite_value = json.loads(suite.read_text(encoding="utf-8"))
        suite_value["benchmarks"] = [{"id": "bench", "profiles": {"smoke": 1}}]
        self.write_json(suite, suite_value)
        manifest_value = json.loads(manifest.read_text(encoding="utf-8"))
        manifest_value["suite_sha256"] = self.sha(suite)
        manifest_value["dataset_evidence_sha256"] = self.sha(dataset_evidence)
        for run in manifest_value["runs"]:
            run["command"] = [
                "evalscope", "eval", "--datasets", "bench", "--limit", "1",
                "--dataset-args", json.dumps({
                    "bench": {
                        "dataset_id": str(frozen_dataset_dir),
                        "subset_list": ["default"],
                    }
                }, separators=(",", ":")),
            ]
        self.write_json(manifest, manifest_value)
        gate = {
            "schema_version": 2,
            "evaluation_time": 1000,
            "data_classification": {
                "role": "immutable_verifier_holdout", "holdout_id": "holdout-v2",
                "frozen_at": "2026-08-16T00:00:00Z", "immutable": True,
                "used_for_calibration": False,
            },
            "advertised_contract": {
                "public_model": "newapi-auto", "context_window_tokens": 200000,
                "max_output_tokens": 100000,
                "minimum_ready_candidates": 1,
                "thinking_modes": ["disabled"], "effort_levels": [],
                "default_thinking_mode": "disabled", "default_effort": "",
            },
            "artifacts": {
                "suite": self.artifact(suite), "manifest": self.artifact(manifest),
                "routes": self.artifact(routes),
                "reviews": [self.artifact(fixed_review), self.artifact(auto_review)],
                "dataset_evidence": self.artifact(dataset_evidence),
                "profile_evidence": self.artifact(profiles),
                "capacity_evidence": self.artifact(capacity),
                "production_config": self.artifact(production),
            },
            "calibration_artifact_sha256": [],
        }
        gate_path = self.write_json(root / "readiness.json", gate)
        return gate_path, gate

    def test_accepts_complete_immutable_holdout_without_generation(self):
        with tempfile.TemporaryDirectory() as directory:
            gate_path, _ = self.fixture(Path(directory))

            result = readiness_gate.evaluate(gate_path)

            self.assertTrue(result["ready"])
            self.assertEqual(0.0, result["checks"]["production_operational_margin"])
            self.assertFalse(result["checks"]["generation_invoked"])
            self.assertEqual(1, result["checks"]["dataset_evidence_records"])
            self.assertEqual(1, result["checks"]["advertised_profiles"])
            self.assertEqual(1, result["checks"]["fixed_candidates"])
            self.assertIn("--allow-generation", result["live_command"])
            self.assertIn("--public-model newapi-auto", result["live_command"])
            self.assertIn("--suite", result["live_command"])

    def test_rejects_calibration_artifact_reuse(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            gate_path, gate = self.fixture(root)
            gate["calibration_artifact_sha256"] = [gate["artifacts"]["routes"]["sha256"]]
            self.write_json(gate_path, gate)

            with self.assertRaisesRegex(ValueError, "reuses calibration artifacts"):
                readiness_gate.evaluate(gate_path)

    def test_rejects_calibration_sample_reuse(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            gate_path, gate = self.fixture(root)
            evidence_path = Path(gate["artifacts"]["dataset_evidence"]["path"])
            evidence = json.loads(evidence_path.read_text(encoding="utf-8"))
            evidence["datasets"][0]["calibration_sample_ids"] = ["1"]
            evidence["datasets"][0]["calibration_overlap"] = ["1"]
            self.write_json(evidence_path, evidence)
            gate["artifacts"]["dataset_evidence"] = self.artifact(evidence_path)
            manifest_path = Path(gate["artifacts"]["manifest"]["path"])
            manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
            manifest["dataset_evidence_sha256"] = self.sha(evidence_path)
            self.write_json(manifest_path, manifest)
            gate["artifacts"]["manifest"] = self.artifact(manifest_path)
            self.write_json(gate_path, gate)

            with self.assertRaisesRegex(ValueError, "reuses calibration sample IDs"):
                readiness_gate.evaluate(gate_path)

    def test_rejects_stale_profile_evidence(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            gate_path, gate = self.fixture(root)
            profile_path = Path(gate["artifacts"]["profile_evidence"]["path"])
            profile = json.loads(profile_path.read_text(encoding="utf-8"))
            profile["profiles"][0]["candidates"][0]["expires_at"] = 1000
            self.write_json(profile_path, profile)
            gate["artifacts"]["profile_evidence"] = self.artifact(profile_path)
            self.write_json(gate_path, gate)

            with self.assertRaisesRegex(ValueError, "stale or future-dated"):
                readiness_gate.evaluate(gate_path)

    def test_rejects_candidate_record_moved_to_a_different_public_profile(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            gate_path, gate = self.fixture(root)
            profile_path = Path(gate["artifacts"]["profile_evidence"]["path"])
            profile = json.loads(profile_path.read_text(encoding="utf-8"))
            profile["profiles"][0]["candidates"][0]["thinking_mode"] = "enabled"
            self.write_json(profile_path, profile)
            gate["artifacts"]["profile_evidence"] = self.artifact(profile_path)
            self.write_json(gate_path, gate)

            with self.assertRaisesRegex(ValueError, "identity differs from its public profile"):
                readiness_gate.evaluate(gate_path)

    def test_rejects_candidate_below_advertised_max_output(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            gate_path, gate = self.fixture(root)
            profile_path = Path(gate["artifacts"]["profile_evidence"]["path"])
            profile = json.loads(profile_path.read_text(encoding="utf-8"))
            profile["profiles"][0]["candidates"][0]["declared_max_output_tokens"] = 8192
            self.write_json(profile_path, profile)
            gate["artifacts"]["profile_evidence"] = self.artifact(profile_path)
            self.write_json(gate_path, gate)

            with self.assertRaisesRegex(ValueError, "declared ready candidates differ"):
                readiness_gate.evaluate(gate_path)

    def test_output_contract_uses_minimum_ready_candidate_count(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "profiles.json"
            self.write_json(path, {
                "schema_version": 2,
                "public_model": "newapi-auto",
                "advertised_context_tokens": 262144,
                "advertised_max_output_tokens": 131072,
                "minimum_ready_candidates": 1,
                "advertised_thinking_modes": ["disabled"],
                "advertised_effort_levels": [],
                "default_thinking_mode": "disabled",
                "default_effort": "",
                "evaluation_time": 1000,
                "fixed_candidates": ["claude", "deepseek"],
                "profiles": [{
                    "thinking_mode": "disabled", "resolved_effort": "",
                    "ready_candidates": ["deepseek"],
                    "candidates": [
                    {
                        "candidate": "claude",
                        "thinking_mode": "disabled", "resolved_effort": "",
                        "profile_id": 1,
                        "profile_revision": 1,
                        "status": "eligible",
                        "identity_hash": "a" * 64,
                        "revision_hash": "b" * 64,
                        "declared_max_output_tokens": 128000,
                        "checked_at": 900,
                        "expires_at": 1100,
                    },
                    {
                        "candidate": "deepseek",
                        "thinking_mode": "disabled", "resolved_effort": "",
                        "profile_id": 2,
                        "profile_revision": 1,
                        "status": "eligible",
                        "identity_hash": "c" * 64,
                        "revision_hash": "d" * 64,
                        "declared_max_output_tokens": 384000,
                        "checked_at": 900,
                        "expires_at": 1100,
                    },
                    ],
                }],
            })

            profiles = readiness_gate.validate_profile_evidence(
                path,
                {"claude", "deepseek"},
                1000,
                "newapi-auto",
                262144,
                131072,
                1,
                ["disabled"], [], "disabled", "",
            )

            self.assertEqual({"deepseek"}, profiles[("disabled", "")]["declared_ready"])

    def test_rejects_nonzero_production_margin(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            gate_path, gate = self.fixture(root)
            config_path = Path(gate["artifacts"]["production_config"]["path"])
            config_path.write_text("operational_tie_break_margin: 0.001\n", encoding="utf-8")
            gate["artifacts"]["production_config"] = self.artifact(config_path)
            self.write_json(gate_path, gate)

            with self.assertRaisesRegex(ValueError, "must remain 0"):
                readiness_gate.evaluate(gate_path)

    def test_rejects_lower_bound_capacity_for_advertised_window(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            gate_path, gate = self.fixture(root)
            capacity_path = Path(gate["artifacts"]["capacity_evidence"]["path"])
            capacity = json.loads(capacity_path.read_text(encoding="utf-8"))
            capacity["candidates"][0]["verification_level"] = "lower_bound"
            capacity["candidates"][0]["verified_context_tokens"] = 100000
            self.write_json(capacity_path, capacity)
            gate["artifacts"]["capacity_evidence"] = self.artifact(capacity_path)
            self.write_json(gate_path, gate)

            with self.assertRaisesRegex(ValueError, "lacks claimed_window verification"):
                readiness_gate.evaluate(gate_path)

    def test_rejects_stale_capacity_evidence(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            gate_path, gate = self.fixture(root)
            capacity_path = Path(gate["artifacts"]["capacity_evidence"]["path"])
            capacity = json.loads(capacity_path.read_text(encoding="utf-8"))
            capacity["candidates"][0]["expires_at"] = 1000
            self.write_json(capacity_path, capacity)
            gate["artifacts"]["capacity_evidence"] = self.artifact(capacity_path)
            self.write_json(gate_path, gate)

            with self.assertRaisesRegex(ValueError, "capacity evidence is stale"):
                readiness_gate.evaluate(gate_path)

    def test_rejects_partial_verification_labeled_claimed_window(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            gate_path, gate = self.fixture(root)
            capacity_path = Path(gate["artifacts"]["capacity_evidence"]["path"])
            capacity = json.loads(capacity_path.read_text(encoding="utf-8"))
            capacity["candidates"][0]["claimed_context_tokens"] = 250000
            self.write_json(capacity_path, capacity)
            gate["artifacts"]["capacity_evidence"] = self.artifact(capacity_path)
            self.write_json(gate_path, gate)

            with self.assertRaisesRegex(ValueError, "verify the complete claimed window"):
                readiness_gate.evaluate(gate_path)

    def test_accepts_claimed_window_tokenizer_overshoot(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            gate_path, gate = self.fixture(root)
            capacity_path = Path(gate["artifacts"]["capacity_evidence"]["path"])
            capacity = json.loads(capacity_path.read_text(encoding="utf-8"))
            capacity["candidates"][0]["verified_context_tokens"] = 200003
            self.write_json(capacity_path, capacity)
            gate["artifacts"]["capacity_evidence"] = self.artifact(capacity_path)
            self.write_json(gate_path, gate)

            self.assertTrue(readiness_gate.evaluate(gate_path)["ready"])

    def test_rejects_missing_advertised_effort_profile(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            gate_path, gate = self.fixture(root)
            gate["advertised_contract"].update({
                "thinking_modes": ["enabled", "disabled"],
                "effort_levels": ["low", "high"],
                "default_thinking_mode": "enabled",
                "default_effort": "high",
            })
            for artifact_name in ("profile_evidence", "capacity_evidence"):
                path = Path(gate["artifacts"][artifact_name]["path"])
                evidence = json.loads(path.read_text(encoding="utf-8"))
                evidence.update({
                    "advertised_thinking_modes": ["enabled", "disabled"],
                    "advertised_effort_levels": ["low", "high"],
                    "default_thinking_mode": "enabled",
                    "default_effort": "high",
                })
                self.write_json(path, evidence)
                gate["artifacts"][artifact_name] = self.artifact(path)
            self.write_json(gate_path, gate)

            with self.assertRaisesRegex(ValueError, "public profile set differs"):
                readiness_gate.evaluate(gate_path)

    def test_rejects_declared_ready_set_not_equal_to_full_evidence_intersection(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            gate_path, gate = self.fixture(root)
            capacity_path = Path(gate["artifacts"]["capacity_evidence"]["path"])
            capacity = json.loads(capacity_path.read_text(encoding="utf-8"))
            capacity["candidates"] = []
            self.write_json(capacity_path, capacity)
            gate["artifacts"]["capacity_evidence"] = self.artifact(capacity_path)
            self.write_json(gate_path, gate)

            with self.assertRaisesRegex(ValueError, "declared ready candidates differ"):
                readiness_gate.evaluate(gate_path)

    def test_rejects_duplicate_fixed_candidate_arms(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            gate_path, gate = self.fixture(root)
            suite_path = Path(gate["artifacts"]["suite"]["path"])
            suite = json.loads(suite_path.read_text(encoding="utf-8"))
            suite["arms"].insert(1, {
                "id": "fixed-copy", "mode": "fixed", "model": "fixed-copy",
                "candidate": "candidate-a",
            })
            self.write_json(suite_path, suite)
            manifest_path = Path(gate["artifacts"]["manifest"]["path"])
            manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
            manifest["suite_sha256"] = self.sha(suite_path)
            self.write_json(manifest_path, manifest)
            gate["artifacts"]["suite"] = self.artifact(suite_path)
            gate["artifacts"]["manifest"] = self.artifact(manifest_path)
            self.write_json(gate_path, gate)

            with self.assertRaisesRegex(ValueError, "complete fixed candidate set"):
                readiness_gate.evaluate(gate_path)


if __name__ == "__main__":
    unittest.main()
