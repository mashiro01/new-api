import json
from pathlib import Path
import sys
import tempfile
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parent))
import freeze_dataset_evidence


class FreezeDatasetEvidenceTest(unittest.TestCase):
    def fixture(self, root, revision="a" * 40, immutable=True, calibration=None):
        source = root / "dataset.jsonl"
        source.write_text(
            "".join(json.dumps({"task_id": value}) + "\n" for value in ("a", "b", "c")),
            encoding="utf-8",
        )
        return {
            "schema_version": 1,
            "holdout_id": "holdout-v1",
            "datasets": [{
                "benchmark_id": "bench",
                "dataset": "dataset",
                "config": "config",
                "split": "test",
                "source_path": str(source),
                "upstream_source_path": str(source),
                "upstream_format": "jsonl",
                "sample_id_field": "task_id",
                "upstream_uri": "hf://datasets/org/dataset",
                "upstream_revision": revision,
                "upstream_revision_immutable": immutable,
                "verifier_sample_ids": ["b", "c"],
                "calibration_sample_ids": calibration or [],
            }],
        }

    def test_freezes_content_order_and_non_overlapping_sample_ids(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            evidence = freeze_dataset_evidence.freeze(self.fixture(root), root / "frozen")

            self.assertTrue(evidence["ready"])
            record = evidence["datasets"][0]
            self.assertEqual("local_dataset", record["execution_binding"])
            self.assertEqual(["a", "b", "c"], record["ordered_sample_ids"])
            self.assertEqual(["b", "c"], record["verifier_sample_ids"])
            self.assertEqual([], record["calibration_overlap"])
            self.assertEqual(64, len(record["source"]["sha256"]))
            self.assertEqual(record["source"], record["upstream_source"])
            self.assertEqual(64, len(record["logical_content_sha256"]))
            self.assertTrue(Path(record["evalscope_source"]["path"]).is_file())
            self.assertEqual("default", record["evalscope_subset"])
            self.assertEqual(64, len(record["verifier_sample_ids_sha256"]))

    def test_blocks_mutable_upstream_revision(self):
        with tempfile.TemporaryDirectory() as directory:
            evidence = freeze_dataset_evidence.freeze(
                self.fixture(Path(directory), revision="master", immutable=False),
                Path(directory) / "frozen",
            )

            self.assertFalse(evidence["ready"])
            self.assertIn("upstream_revision_not_immutable", evidence["datasets"][0]["blockers"])

    def test_blocks_runtime_content_that_differs_from_upstream(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            spec = self.fixture(root)
            upstream = root / "upstream.jsonl"
            upstream.write_text(json.dumps({"task_id": "different"}) + "\n", encoding="utf-8")
            spec["datasets"][0]["upstream_source_path"] = str(upstream)

            evidence = freeze_dataset_evidence.freeze(spec, root / "frozen")

            self.assertFalse(evidence["ready"])
            self.assertIn("upstream_content_mismatch", evidence["datasets"][0]["blockers"])

    def test_blocks_calibration_overlap(self):
        with tempfile.TemporaryDirectory() as directory:
            evidence = freeze_dataset_evidence.freeze(
                self.fixture(Path(directory), calibration=["a", "b"]),
                Path(directory) / "frozen",
            )

            self.assertFalse(evidence["ready"])
            self.assertEqual(["b"], evidence["datasets"][0]["calibration_overlap"])

    def test_rejects_unknown_or_duplicate_verifier_ids(self):
        with tempfile.TemporaryDirectory() as directory:
            spec = self.fixture(Path(directory))
            spec["datasets"][0]["verifier_sample_ids"] = ["missing"]
            with self.assertRaisesRegex(ValueError, "absent from source"):
                freeze_dataset_evidence.freeze(spec, Path(directory) / "frozen")

            spec["datasets"][0]["verifier_sample_ids"] = ["a", "a"]
            with self.assertRaisesRegex(ValueError, "non-empty and unique"):
                freeze_dataset_evidence.freeze(spec, Path(directory) / "frozen")

    def test_can_materialize_source_order_after_calibration_exclusion(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            spec = self.fixture(root, calibration=["a"])
            del spec["datasets"][0]["verifier_sample_ids"]
            spec["datasets"][0]["exclude_calibration"] = True

            evidence = freeze_dataset_evidence.freeze(spec, root / "frozen")

            self.assertTrue(evidence["ready"])
            self.assertEqual(["b", "c"], evidence["datasets"][0]["verifier_sample_ids"])
            rows = Path(evidence["datasets"][0]["evalscope_source"]["path"]).read_text(
                encoding="utf-8"
            ).splitlines()
            self.assertEqual(["b", "c"], [json.loads(row)["task_id"] for row in rows])


if __name__ == "__main__":
    unittest.main()
