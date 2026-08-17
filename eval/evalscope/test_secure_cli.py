import hashlib
import json
from pathlib import Path
import sys
import tempfile
import types
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parent))
import secure_cli


class SecureCliTest(unittest.TestCase):
    def test_bfcl_binding_filters_to_exact_frozen_rows(self):
        rows = [
            {
                "sample_id": "simple_python_1",
                "category": "simple_python",
                "record": {"id": "simple_python_1", "question": "frozen"},
                "ground_truth": {"id": "simple_python_1", "ground_truth": ["answer"]},
            }
        ]
        payload = "".join(json.dumps(row, sort_keys=True) + "\n" for row in rows).encode()
        original = lambda categories: (
            {"simple_python": [
                {"id": "simple_python_0", "question": "calibration"},
                rows[0]["record"],
                {"id": "simple_python_2", "question": "not frozen"},
            ]},
            {"simple_python": [
                {"id": "simple_python_0", "ground_truth": ["old"]},
                rows[0]["ground_truth"],
                {"id": "simple_python_2", "ground_truth": ["extra"]},
            ]},
        )
        utils = types.ModuleType("evalscope.benchmarks.bfcl.v4.utils")
        utils.load_bfcl_data = original
        adapter = types.ModuleType("evalscope.benchmarks.bfcl.v4.bfcl_v4_adapter")
        v4 = types.ModuleType("evalscope.benchmarks.bfcl.v4")
        v4.utils = utils
        v4.bfcl_v4_adapter = adapter
        modules = {
            "evalscope": types.ModuleType("evalscope"),
            "evalscope.benchmarks": types.ModuleType("evalscope.benchmarks"),
            "evalscope.benchmarks.bfcl": types.ModuleType("evalscope.benchmarks.bfcl"),
            "evalscope.benchmarks.bfcl.v4": v4,
            "evalscope.benchmarks.bfcl.v4.utils": utils,
            "evalscope.benchmarks.bfcl.v4.bfcl_v4_adapter": adapter,
        }
        with tempfile.TemporaryDirectory() as directory, patch.dict(sys.modules, modules):
            source = Path(directory) / "bfcl.jsonl"
            source.write_bytes(payload)
            secure_cli.bind_bfcl_samples(source, hashlib.sha256(payload).hexdigest())
            tests, truth = adapter.load_bfcl_data(["simple_python"])

        self.assertEqual([rows[0]["record"]], tests["simple_python"])
        self.assertEqual([rows[0]["ground_truth"]], truth["simple_python"])

    def test_bfcl_binding_rejects_tampered_source(self):
        with tempfile.TemporaryDirectory() as directory:
            source = Path(directory) / "bfcl.jsonl"
            source.write_text("{}\n", encoding="utf-8")
            with self.assertRaisesRegex(SystemExit, "SHA-256 mismatch"):
                secure_cli.bind_bfcl_samples(source, "0" * 64)

    def test_bfcl_binding_rejects_package_content_drift(self):
        row = {
            "sample_id": "simple_python_1",
            "category": "simple_python",
            "record": {"id": "simple_python_1", "question": "frozen"},
            "ground_truth": {"id": "simple_python_1", "ground_truth": ["answer"]},
        }
        payload = (json.dumps(row, sort_keys=True) + "\n").encode()
        utils = types.ModuleType("evalscope.benchmarks.bfcl.v4.utils")
        utils.load_bfcl_data = lambda categories: (
            {"simple_python": [{"id": "simple_python_1", "question": "changed"}]},
            {"simple_python": [row["ground_truth"]]},
        )
        adapter = types.ModuleType("evalscope.benchmarks.bfcl.v4.bfcl_v4_adapter")
        v4 = types.ModuleType("evalscope.benchmarks.bfcl.v4")
        v4.utils = utils
        v4.bfcl_v4_adapter = adapter
        modules = {
            "evalscope": types.ModuleType("evalscope"),
            "evalscope.benchmarks": types.ModuleType("evalscope.benchmarks"),
            "evalscope.benchmarks.bfcl": types.ModuleType("evalscope.benchmarks.bfcl"),
            "evalscope.benchmarks.bfcl.v4": v4,
            "evalscope.benchmarks.bfcl.v4.utils": utils,
            "evalscope.benchmarks.bfcl.v4.bfcl_v4_adapter": adapter,
        }
        with tempfile.TemporaryDirectory() as directory, patch.dict(sys.modules, modules):
            source = Path(directory) / "bfcl.jsonl"
            source.write_bytes(payload)
            secure_cli.bind_bfcl_samples(source, hashlib.sha256(payload).hexdigest())
            with self.assertRaisesRegex(ValueError, "package question differs"):
                adapter.load_bfcl_data(["simple_python"])
