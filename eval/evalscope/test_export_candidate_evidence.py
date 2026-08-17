import json
from pathlib import Path
import sys
import tempfile
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parent))
from export_candidate_evidence import validate_url, write_snapshot


class ExportCandidateEvidenceTest(unittest.TestCase):
    def test_writes_private_gate_artifacts(self):
        snapshot = {
            "schema_version": 2,
            "public_model": "newapi-auto",
            "evaluation_time": 100,
            "advertised_context_tokens": 262144,
            "advertised_max_output_tokens": 131072,
            "minimum_ready_candidates": 1,
            "advertised_thinking_modes": ["disabled"],
            "advertised_effort_levels": [],
            "default_thinking_mode": "disabled",
            "default_effort": "",
            "fixed_candidates": ["a"],
            "ready": True,
            "blockers": [],
            "profile_evidence": {
                "schema_version": 2,
                "public_model": "newapi-auto",
                "advertised_context_tokens": 262144,
                "advertised_max_output_tokens": 131072,
                "minimum_ready_candidates": 1,
                "advertised_thinking_modes": ["disabled"],
                "advertised_effort_levels": [],
                "default_thinking_mode": "disabled", "default_effort": "",
                "evaluation_time": 100, "fixed_candidates": ["a"],
                "profiles": [{"thinking_mode": "disabled", "resolved_effort": "", "candidates": [{"candidate": "a", "thinking_mode": "disabled", "resolved_effort": ""}], "ready_candidates": ["a"]}],
            },
            "capacity_evidence": {
                "schema_version": 2,
                "public_model": "newapi-auto",
                "advertised_context_tokens": 262144,
                "advertised_max_output_tokens": 131072,
                "minimum_ready_candidates": 1,
                "advertised_thinking_modes": ["disabled"],
                "advertised_effort_levels": [],
                "default_thinking_mode": "disabled", "default_effort": "",
                "evaluation_time": 100, "fixed_candidates": ["a"],
                "candidates": [{"candidate": "a"}],
            },
        }
        with tempfile.TemporaryDirectory() as directory:
            output = Path(directory)
            write_snapshot(output, snapshot)

            self.assertEqual(
                snapshot["profile_evidence"],
                json.loads((output / "profile-evidence.json").read_text(encoding="utf-8")),
            )
            for name in (
                "candidate-evidence-snapshot.json", "profile-evidence.json", "capacity-evidence.json"
            ):
                self.assertEqual(0o600, (output / name).stat().st_mode & 0o777)

    def test_rejects_non_tls_remote_url(self):
        with self.assertRaisesRegex(ValueError, "HTTPS"):
            validate_url("http://example.com/api/channel/auto-evidence")
        validate_url("http://127.0.0.1:3002/api/channel/auto-evidence")

    def test_rejects_split_evidence_for_a_different_contract(self):
        snapshot = {
            "schema_version": 2,
            "public_model": "newapi-auto",
            "evaluation_time": 100,
            "advertised_context_tokens": 262144,
            "advertised_max_output_tokens": 131072,
            "minimum_ready_candidates": 1,
            "advertised_thinking_modes": ["disabled"], "advertised_effort_levels": [],
            "default_thinking_mode": "disabled", "default_effort": "", "fixed_candidates": ["a"],
            "ready": False,
            "blockers": [],
            "profile_evidence": {
                "public_model": "newapi-auto",
                "advertised_context_tokens": 262144,
                "advertised_max_output_tokens": 8192,
                "minimum_ready_candidates": 1,
                "advertised_thinking_modes": ["disabled"], "advertised_effort_levels": [],
                "default_thinking_mode": "disabled", "default_effort": "",
                "evaluation_time": 100, "fixed_candidates": ["a"],
                "profiles": [{"thinking_mode": "disabled", "resolved_effort": "", "candidates": [], "ready_candidates": []}],
            },
            "capacity_evidence": {
                "public_model": "newapi-auto",
                "advertised_context_tokens": 262144,
                "advertised_max_output_tokens": 131072,
                "minimum_ready_candidates": 1,
                "advertised_thinking_modes": ["disabled"], "advertised_effort_levels": [],
                "default_thinking_mode": "disabled", "default_effort": "",
                "evaluation_time": 100, "fixed_candidates": ["a"], "candidates": [],
            },
        }
        with tempfile.TemporaryDirectory() as directory:
            with self.assertRaisesRegex(ValueError, "profile_evidence"):
                write_snapshot(Path(directory), snapshot)
