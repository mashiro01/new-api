import sys
from pathlib import Path
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parent))
from export_harbor_freeze_spec import build_export


class ExportHarborFreezeSpecTest(unittest.TestCase):
    def test_export_preserves_registry_order_and_content_digests(self):
        dataset_ref = "sha256:" + "a" * 64
        rows, spec = build_export(
            {
                "version": dataset_ref,
                "task_ids": [
                    {"org": "terminal-bench", "name": "first", "ref": "sha256:" + "b" * 64},
                    {"org": "terminal-bench", "name": "second", "ref": "sha256:" + "c" * 64},
                ],
            },
            "terminal-bench/terminal-bench-2-1",
            dataset_ref,
        )

        self.assertEqual(
            ["terminal-bench/first", "terminal-bench/second"],
            [row["sample_id"] for row in rows],
        )
        self.assertEqual(dataset_ref, spec["datasets"][0]["upstream_revision"])
        self.assertEqual("harbor_dataset", spec["datasets"][0]["execution_binding"])

    def test_export_rejects_mutable_or_mismatched_revision(self):
        with self.assertRaisesRegex(ValueError, "resolved to"):
            build_export(
                {"version": "sha256:" + "a" * 64, "task_ids": [{"org": "x", "name": "y", "ref": "sha256:" + "b" * 64}]},
                "x/dataset",
                "latest",
            )
