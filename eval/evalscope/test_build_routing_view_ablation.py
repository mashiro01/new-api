import json
from pathlib import Path
import sys
import tempfile
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parent))
import build_routing_view_ablation as ablation


def example_prompt() -> str:
    return (
        "Example one\n[BEGIN]\nanswer one\n[DONE]\n"
        "Example two\r\n[BEGIN]\r\nanswer two\r\n[DONE]\r\n"
        "Solve the active target\n[BEGIN]\n"
    )


class RoutingViewAblationTest(unittest.TestCase):
    def test_builds_three_arms_and_preserves_canonical_messages(self):
        case = {
            "id": "suite/sample/1",
            "messages": [
                {"role": "system", "content": "Follow the contract"},
                {"role": "user", "content": example_prompt()},
            ],
            "expected_models": ["fast"],
        }

        arms = ablation.build_case_arms(case)

        self.assertEqual(set(ablation.ARMS), set(arms))
        for arm, output in arms.items():
            self.assertEqual(case["messages"], output["messages"])
            self.assertEqual("suite/sample/1", output["id"])
            self.assertEqual(["fast"], output["expected_models"])
            self.assertEqual(arm, output["routing_projection"]["projection"])
            self.assertEqual(2, output["routing_projection"]["completed_example_count"])
            self.assertEqual(1, output["routing_projection"]["target_message_index"])

        target = arms["active-target-only"]["routing_messages"][1]["content"]
        latest = arms["active-target-plus-latest-completed-example"]["routing_messages"][1]["content"]
        full = arms["full-prompt"]["routing_messages"]
        self.assertEqual("Solve the active target\n[BEGIN]\n", target)
        self.assertNotIn("Example one", latest)
        self.assertIn("Example two", latest)
        self.assertIn("answer two", latest)
        self.assertIn("Solve the active target", latest)
        self.assertEqual(case["messages"], full)

        target_provenance = arms["active-target-only"]["routing_projection"]
        full_provenance = arms["full-prompt"]["routing_projection"]
        self.assertLess(
            target_provenance["routing_message_bytes"],
            full_provenance["routing_message_bytes"],
        )
        self.assertEqual(
            target_provenance["original_messages_sha256"],
            full_provenance["routing_messages_sha256"],
        )

    def test_rejects_ambiguous_or_incomplete_block_structures(self):
        invalid = {
            "inline marker": "example [BEGIN]\nanswer\n[DONE]\ntarget\n[BEGIN]\n",
            "done first": "[DONE]\nexample\n[BEGIN]\n",
            "nested begin": "[BEGIN]\n[BEGIN]\n[DONE]\ntarget\n[BEGIN]\n",
            "no active block": "example\n[BEGIN]\nanswer\n[DONE]\n",
            "active output exists": "example\n[BEGIN]\nanswer\n[DONE]\ntarget\n[BEGIN]\npartial",
            "no completed example": "target\n[BEGIN]\n",
        }
        for name, content in invalid.items():
            with self.subTest(name=name), self.assertRaises(ValueError):
                ablation.build_case_arms({
                    "id": name,
                    "messages": [{"role": "user", "content": content}],
                })

    def test_rejects_markers_spread_across_messages_and_existing_projection(self):
        split = {
            "id": "split",
            "messages": [
                {"role": "user", "content": "example\n[BEGIN]\nanswer\n[DONE]\n"},
                {"role": "user", "content": "target\n[BEGIN]\n"},
            ],
        }
        with self.assertRaisesRegex(ValueError, "exactly one message"):
            ablation.build_case_arms(split)

        split["messages"] = [{"role": "user", "content": example_prompt()}]
        split["routing_messages"] = []
        with self.assertRaisesRegex(ValueError, "already contains"):
            ablation.build_case_arms(split)

    def test_cli_writes_one_source_ordered_file_per_arm(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            source = root / "cases.jsonl"
            cases = [
                {"id": str(index), "messages": [{"role": "user", "content": example_prompt()}]}
                for index in range(2)
            ]
            source.write_text(
                "".join(json.dumps(case) + "\n" for case in cases),
                encoding="utf-8",
            )

            status = ablation.main(["--input", str(source), "--out-dir", str(root / "arms")])

            self.assertEqual(0, status)
            for arm in ablation.ARMS:
                path = root / "arms" / f"{arm}.jsonl"
                records = [json.loads(line) for line in path.read_text(encoding="utf-8").splitlines()]
                self.assertEqual(["0", "1"], [record["id"] for record in records])
                self.assertTrue(all(record["routing_projection"]["projection"] == arm for record in records))


if __name__ == "__main__":
    unittest.main()
