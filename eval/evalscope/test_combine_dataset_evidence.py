import sys
from pathlib import Path
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parent))
from combine_dataset_evidence import combine


class CombineDatasetEvidenceTest(unittest.TestCase):
    def test_combines_independent_ready_records(self):
        result = combine(
            [
                {"schema_version": 1, "ready": True, "datasets": [{"benchmark_id": "a"}]},
                {"schema_version": 1, "ready": True, "datasets": [{"benchmark_id": "b"}]},
            ],
            "holdout",
        )
        self.assertEqual(["a", "b"], [item["benchmark_id"] for item in result["datasets"]])
        self.assertEqual("holdout", result["holdout_id"])

    def test_rejects_duplicate_benchmarks(self):
        with self.assertRaisesRegex(ValueError, "unique"):
            combine(
                [{"schema_version": 1, "ready": True, "datasets": [{"benchmark_id": "a"}, {"benchmark_id": "a"}]}],
                "holdout",
            )
