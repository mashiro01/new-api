import json
from pathlib import Path
import sys
import tempfile
import unittest
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent))
import quality_report
import export_route_dataset
import export_vsr_routes


class QualityReportTest(unittest.TestCase):
    def write_review(self, root: Path, arm: str, benchmark: str, scores: dict[str, float]) -> Path:
        output = root / benchmark / arm
        reviews = output / "reviews" / f"{arm}_{benchmark}"
        reviews.mkdir(parents=True)
        path = reviews / f"{benchmark}_default.jsonl"
        rows = [
            {
                "index": sample_id,
                "messages": [
                    {"role": "user", "content": f"task {sample_id}"},
                    {"role": "assistant", "content": "candidate output", "source": "generate"},
                ],
                "sample_score": {
                    "sample_id": sample_id,
                    "sample_metadata": {"task_class": "coding"},
                    "score": {"value": {"acc": score}, "main_score_name": "acc"},
                },
            }
            for sample_id, score in scores.items()
        ]
        path.write_text("".join(json.dumps(row) + "\n" for row in rows), encoding="utf-8")
        return output

    def test_suite_artifact_compares_manifest_hash(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "suite.json"
            path.write_text('{"schema_version":1}\n', encoding="utf-8")
            digest = quality_report.artifact_sha256(path)

            matching = quality_report.suite_artifact(path, {"suite_sha256": digest})
            missing = quality_report.suite_artifact(path, {})

            self.assertEqual(digest, matching["sha256"])
            self.assertTrue(matching["matches_manifest"])
            self.assertIsNone(missing["manifest_declared_sha256"])
            self.assertIsNone(missing["matches_manifest"])

    def test_report_computes_acceptable_set_and_regret(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            arms = {
                "fixed-fast": {"one": 0.8, "two": 0.4},
                "fixed-strong": {"one": 0.9, "two": 1.0},
                "semantic-auto": {"one": 0.8, "two": 1.0},
            }
            runs = []
            for arm, scores in arms.items():
                output = self.write_review(root, arm, "coding", scores)
                runs.append({
                    "arm_id": arm,
                    "benchmark_id": "coding",
                    "kind": "quality",
                    "metric": "acc",
                    "status": "completed",
                    "output_dir": str(output),
                })
            suite = {"arms": [
                {"id": "fixed-fast", "candidate": "fast", "mode": "fixed"},
                {"id": "fixed-strong", "candidate": "strong", "mode": "fixed"},
                {"id": "semantic-auto", "mode": "semantic-auto"},
            ]}
            routes = {
                "coding/default/one": {"selected_model": "fast", "status": "accepted", "routing_latency_ms": 12},
                "coding/default/two": {"selected_model": "fast", "status": "accepted", "routing_latency_ms": 15},
            }

            report = quality_report.build_report(suite, {"profile": "smoke", "runs": runs}, routes, 0.1)

            self.assertEqual(2, report["overall"]["scored_routes"])
            self.assertEqual(0.5, report["overall"]["acceptable_set_hit_rate"])
            self.assertAlmostEqual(0.35, report["overall"]["routing_regret_mean"])
            self.assertEqual(12.0, report["overall"]["routing_latency_ms_p50"])
            self.assertEqual(15.0, report["overall"]["routing_latency_ms_p95"])
            self.assertEqual(["fast", "strong"], report["samples"][0]["acceptable_candidates"])
            self.assertEqual(0.6, report["samples"][1]["routing_regret"])
            self.assertEqual({"fast": 2}, report["overall"]["selected_candidate_counts"])

    def test_report_does_not_score_missing_or_unknown_routes(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            runs = []
            for arm in ("fixed", "auto"):
                output = self.write_review(root, arm, "coding", {"one": 1.0, "two": 1.0})
                runs.append({
                    "arm_id": arm,
                    "benchmark_id": "coding",
                    "kind": "quality",
                    "metric": "acc",
                    "status": "completed",
                    "output_dir": str(output),
                })
            suite = {"arms": [
                {"id": "fixed", "candidate": "known", "mode": "fixed"},
                {"id": "auto", "mode": "semantic-auto"},
            ]}
            routes = {"coding/default/one": {"selected_model": "other", "status": "accepted"}}

            report = quality_report.build_report(suite, {"runs": runs}, routes, 0)

            self.assertEqual(0, report["overall"]["scored_routes"])
            self.assertEqual({"missing_route": 1, "unknown_candidate": 1}, report["overall"]["unscored_reasons"])

    def test_cli_writes_report_then_fails_incomplete_quality_gate(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            runs = []
            for arm in ("fixed", "auto"):
                output = self.write_review(root, arm, "coding", {"one": 1.0})
                runs.append({
                    "arm_id": arm,
                    "benchmark_id": "coding",
                    "kind": "quality",
                    "metric": "acc",
                    "status": "completed",
                    "output_dir": str(output),
                })
            suite_path = root / "suite.json"
            suite_path.write_text(json.dumps({"arms": [
                {"id": "fixed", "candidate": "known", "mode": "fixed"},
                {"id": "auto", "mode": "semantic-auto"},
            ]}), encoding="utf-8")
            manifest_path = root / "manifest.json"
            manifest_path.write_text(json.dumps({"runs": runs}), encoding="utf-8")
            routes_path = root / "routes.jsonl"
            out_path = root / "report.json"

            routes_path.write_text(json.dumps({
                "id": "coding/default/one",
                "selected_model": "known",
                "status": "accepted",
            }) + "\n", encoding="utf-8")
            complete = quality_report.main([
                "--suite", str(suite_path), "--manifest", str(manifest_path),
                "--routes", str(routes_path), "--out", str(out_path),
            ])
            self.assertEqual(0, complete)
            self.assertEqual({}, json.loads(out_path.read_text(encoding="utf-8"))["overall"]["unscored_reasons"])

            routes_path.write_text("", encoding="utf-8")
            incomplete = quality_report.main([
                "--suite", str(suite_path), "--manifest", str(manifest_path),
                "--routes", str(routes_path), "--out", str(out_path),
            ])
            self.assertEqual(1, incomplete)
            self.assertEqual(
                {"missing_route": 1},
                json.loads(out_path.read_text(encoding="utf-8"))["overall"]["unscored_reasons"],
            )

            with mock.patch.object(quality_report, "build_report", return_value={
                "overall": {"samples": 0, "unscored_reasons": {}},
            }):
                empty = quality_report.main([
                    "--suite", str(suite_path), "--manifest", str(manifest_path),
                    "--routes", str(routes_path), "--out", str(out_path),
                ])
            self.assertEqual(1, empty)
            self.assertEqual(0, json.loads(out_path.read_text(encoding="utf-8"))["overall"]["samples"])

    def test_output_limit_violation_keeps_route_score_and_fails_generation_conformance(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            runs = []
            for arm in ("fixed", "auto"):
                output = self.write_review(root, arm, "coding", {"one": 1.0})
                runs.append({
                    "arm_id": arm,
                    "benchmark_id": "coding",
                    "kind": "quality",
                    "metric": "acc",
                    "status": "completed",
                    "output_dir": str(output),
                })
            suite = {"arms": [
                {"id": "fixed", "candidate": "known", "mode": "fixed"},
                {"id": "auto", "mode": "semantic-auto"},
            ]}
            routes = {"coding/default/one": {
                "selected_model": "known",
                "status": "output_limit_violation",
            }}

            report = quality_report.build_report(suite, {"runs": runs}, routes, 0)

            self.assertEqual(1, report["overall"]["scored_routes"])
            self.assertEqual(1.0, report["overall"]["acceptable_set_hit_rate"])
            self.assertEqual({"output_limit_violation": 1}, report["overall"]["route_status_counts"])
            self.assertEqual(0.0, report["overall"]["generation_conformance_rate"])

    def test_vsr_route_log_join_requires_one_decision_per_source_ordered_case(self):
        cases = [{"id": "sample/2"}, {"id": "sample/10"}]
        decisions = [
            {"selected_model": "fast", "decision": "auto", "routing_latency_ms": 4},
            {"selected_model": "strong", "decision": "auto", "routing_latency_ms": 7},
        ]

        routes = export_vsr_routes.build_routes(cases, decisions)

        self.assertEqual(["sample/2", "sample/10"], [route["id"] for route in routes])
        self.assertEqual(["fast", "strong"], [route["selected_model"] for route in routes])
        self.assertTrue(all(route["status"] == "routing_decision" for route in routes))
        with self.assertRaisesRegex(ValueError, "1 routing decisions for 2 cases"):
            export_vsr_routes.build_routes(cases, decisions[:1])

    def test_vsr_route_export_preserves_calibrated_and_raw_candidate_scores(self):
        routes = export_vsr_routes.build_routes(
            [{"id": "sample/1"}],
            [{
                "selected_model": "cheap",
                "decision": "auto",
                "routing_latency_ms": 4,
                "ranked_candidates": [
                    {"model": "cheap", "score": 0.4, "raw_score": 0.61},
                    {"model": "strong", "score": 0.6, "raw_score": 0.62},
                ],
            }],
        )

        self.assertEqual("cheap", routes[0]["ranked_candidates"][0]["model"])
        self.assertEqual(0.62, routes[0]["ranked_candidates"][1]["raw_score"])

    def test_report_summarizes_raw_top_two_margin(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            runs = []
            for arm in ("fixed-fast", "fixed-strong", "auto"):
                output = self.write_review(root, arm, "coding", {"one": 1.0})
                runs.append({
                    "arm_id": arm,
                    "benchmark_id": "coding",
                    "kind": "quality",
                    "metric": "acc",
                    "status": "completed",
                    "output_dir": str(output),
                })
            suite = {"arms": [
                {"id": "fixed-fast", "candidate": "fast", "mode": "fixed"},
                {"id": "fixed-strong", "candidate": "strong", "mode": "fixed"},
                {"id": "auto", "mode": "semantic-auto"},
            ]}
            routes = {"coding/default/one": {
                "selected_model": "fast",
                "status": "accepted",
                "ranked_candidates": [
                    {"model": "fast", "score": 0.6, "raw_score": 0.72},
                    {"model": "strong", "score": 0.4, "raw_score": 0.70},
                ],
            }}

            report = quality_report.build_report(suite, {"runs": runs}, routes, 0)

            self.assertAlmostEqual(0.02, report["samples"][0]["raw_top2_margin"])
            self.assertAlmostEqual(0.02, report["overall"]["raw_top2_margin_p50"])

    def test_completed_run_requires_review_evidence(self):
        with tempfile.TemporaryDirectory() as directory:
            manifest = {"runs": [{
                "arm_id": "fixed",
                "benchmark_id": "coding",
                "kind": "quality",
                "status": "completed",
                "output_dir": directory,
            }]}

            with self.assertRaisesRegex(ValueError, "no EvalScope review cache"):
                quality_report.load_evalscope_scores(manifest)

    def test_route_export_uses_measured_acceptable_set_and_excludes_generated_output(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            runs = []
            for arm, score in (("fixed-fast", 0.9), ("fixed-strong", 1.0), ("auto", 1.0)):
                output = self.write_review(root, arm, "coding", {"2": score, "10": score})
                runs.append({
                    "arm_id": arm,
                    "benchmark_id": "coding",
                    "kind": "quality",
                    "metric": "acc",
                    "status": "completed",
                    "output_dir": str(output),
                })
            suite = {"arms": [
                {"id": "fixed-fast", "candidate": "fast", "mode": "fixed"},
                {"id": "fixed-strong", "candidate": "strong", "mode": "fixed"},
                {"id": "auto", "mode": "semantic-auto"},
            ]}
            manifest_path = root / "manifest.json"
            manifest_path.write_text(json.dumps({"runs": runs}), encoding="utf-8")

            cases = export_route_dataset.build_cases(suite, {"runs": runs}, 0.1, manifest_path)

            self.assertEqual(["fast", "strong"], cases[0]["expected_models"])
            self.assertEqual(["coding/default/2", "coding/default/10"], [case["id"] for case in cases])
            self.assertEqual([{"role": "user", "content": "task 2"}], cases[0]["messages"])
            self.assertTrue(cases[0]["label_basis"].startswith("evalscope:"))


if __name__ == "__main__":
    unittest.main()
