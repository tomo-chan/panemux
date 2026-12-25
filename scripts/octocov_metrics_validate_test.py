"""Offline tests for octocov custom-metric artifact validation."""
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

ROOT = Path(__file__).resolve().parent.parent
VALIDATOR = ROOT / "scripts/octocov_metrics_validate.py"


def valid_set(key="frontend_coverage_breakdown"):
    return {
        "key": key,
        "name": "Frontend coverage breakdown",
        "metrics": [
            {"key": "lines", "name": "Lines", "value": 98.8, "unit": "%"},
        ],
    }


class OctocovMetricsValidateTests(unittest.TestCase):
    def validate(self, root, filename, content):
        path = Path(root) / filename
        if isinstance(content, str):
            path.write_text(content)
        else:
            path.write_text(json.dumps(content))
        return subprocess.run(
            [sys.executable, str(VALIDATOR), str(path)],
            capture_output=True,
            text=True,
            check=False,
        )

    def test_valid_fixed_file_is_accepted(self):
        with tempfile.TemporaryDirectory(prefix="panemux-octocov-validate-test-") as tmp:
            result = self.validate(tmp, "frontend-coverage.json", valid_set())
            self.assertEqual(result.returncode, 0, result.stderr)

    def test_rejects_acceptables_duplicate_keys_wrong_set_key_and_malformed_json(self):
        with tempfile.TemporaryDirectory(prefix="panemux-octocov-validate-test-") as tmp:
            acceptable = valid_set()
            acceptable["acceptables"] = ["current.lines < 1"]
            result = self.validate(tmp, "frontend-coverage.json", acceptable)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("acceptables", result.stderr)

            duplicated = valid_set()
            duplicated["metrics"].append(dict(duplicated["metrics"][0]))
            result = self.validate(tmp, "frontend-coverage.json", duplicated)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("duplicate metric key", result.stderr)

            result = self.validate(
                tmp,
                "frontend-coverage.json",
                '{"key":"frontend_coverage_breakdown","key":"spoofed","name":"x","metrics":[{"key":"m","name":"m","value":1,"unit":" tests"}]}',
            )
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("duplicate object key", result.stderr)

            wrong_key = valid_set(key="go_unexecuted_blocks")
            result = self.validate(tmp, "frontend-coverage.json", wrong_key)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("expected key", result.stderr)

            result = self.validate(tmp, "frontend-coverage.json", '{"key":')
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("cannot parse JSON", result.stderr)

    def test_rejects_nonfinite_values_unexpected_shapes_and_display_injection(self):
        with tempfile.TemporaryDirectory(prefix="panemux-octocov-validate-test-") as tmp:
            result = self.validate(tmp, "frontend-coverage.json", [valid_set()])
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("object", result.stderr)

            result = self.validate(
                tmp,
                "frontend-coverage.json",
                '{"key":"frontend_coverage_breakdown","name":"x","metrics":[{"key":"m","name":"m","value":1e999,"unit":" tests"}]}',
            )
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("finite", result.stderr)

            result = self.validate(
                tmp,
                "frontend-coverage.json",
                '{"key":"frontend_coverage_breakdown","name":"x","metrics":[{"key":"m","name":"m","value":1' + '0' * 400 + ',"unit":" tests"}]}',
            )
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("finite", result.stderr)

            injected = valid_set()
            injected["metrics"][0]["name"] = "safe\n\u2028\n**injected**\n$INJECT"
            result = self.validate(tmp, "frontend-coverage.json", injected)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("display string", result.stderr)

            injected = valid_set()
            injected["metrics"][0]["name"] = "pipe [link](https://example.invalid) `code`"
            result = self.validate(tmp, "frontend-coverage.json", injected)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("display string", result.stderr)

            injected = valid_set()
            injected["metrics"][0]["name"] = "x" * 121
            result = self.validate(tmp, "frontend-coverage.json", injected)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("exceeds 120", result.stderr)

            injected = valid_set()
            injected["metrics"][0]["key"] = "m" * 161
            result = self.validate(tmp, "frontend-coverage.json", injected)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("metric key", result.stderr)

            injected = valid_set()
            injected["metrics"][0]["unit"] = "x" * 21
            result = self.validate(tmp, "frontend-coverage.json", injected)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("exceeds 20", result.stderr)

    def test_rejects_empty_oversized_and_unknown_metric_collections(self):
        with tempfile.TemporaryDirectory(prefix="panemux-octocov-validate-test-") as tmp:
            empty = valid_set()
            empty["metrics"] = []
            result = self.validate(tmp, "frontend-coverage.json", empty)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("metrics", result.stderr)

            oversized = valid_set()
            oversized["metrics"] = [
                {"key": f"m{i}", "name": f"m{i}", "value": i, "unit": " tests"}
                for i in range(257)
            ]
            result = self.validate(tmp, "frontend-coverage.json", oversized)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("at most", result.stderr)

            unknown = valid_set()
            unknown["metadata"] = []
            result = self.validate(tmp, "frontend-coverage.json", unknown)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("unexpected", result.stderr)


if __name__ == "__main__":
    unittest.main()
