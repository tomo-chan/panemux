"""Offline tests for scripts/octocov_metrics.py."""
import base64
import importlib.util
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

SPEC = importlib.util.spec_from_file_location("octocov_metrics", Path(__file__).with_name("octocov_metrics.py"))
octocov_metrics = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(octocov_metrics)
import octocov_custom_metrics

ROOT = Path(__file__).resolve().parent.parent


def b64(text):
    return base64.b64encode(text.encode()).decode()


def axe_attachment(label, rows):
    if rows:
        body = "\n".join(f"{impact}\t{rule}\t{nodes} node(s)\t{rule} help" for impact, rule, nodes in rows)
    else:
        body = "no violations"
    return {"name": f"axe-{label}.txt", "contentType": "text/plain", "body": b64(body)}


class OctocovMetricsTests(unittest.TestCase):
    def write_many_frontend_suites(self, path, count):
        suites = []
        for index in range(count):
            duration = (index + 1) / 1000
            suites.append(
                f'<testsuite name="src/suite-{index:03d}.test.ts" tests="1" failures="0" errors="0" skipped="0" time="{duration:.3f}"/>'
            )
        path.write_text('<?xml version="1.0" encoding="UTF-8"?><testsuites>' + "".join(suites) + '</testsuites>')

    def write_fixtures(self, root):
        (root / "frontend/coverage").mkdir(parents=True)
        (root / "test-results").mkdir()
        frontend_coverage = root / "frontend/coverage/coverage-summary.json"
        frontend_coverage.write_text(json.dumps({
            "total": {
                "lines": {"total": 100, "covered": 91, "skipped": 0, "pct": 91.25},
                "branches": {"total": 50, "covered": 41, "skipped": 0, "pct": 82.0},
                "functions": {"total": 40, "covered": 35, "skipped": 0, "pct": 87.5},
                "statements": {"total": 110, "covered": 99, "skipped": 0, "pct": 90.0},
            }
        }))

        go_coverage = root / "coverage.out"
        go_coverage.write_text(
            "mode: atomic\n"
            "panemux/internal/app/foo.go:10.1,12.1 2 0\n"
            "panemux/internal/app/foo.go:10.1,12.1 2 1\n"
            "panemux/internal/app/foo.go:20.1,21.1 1 0\n"
        )

        go_junit = root / "test-results/go-junit.xml"
        go_junit.write_text(
            '<?xml version="1.0" encoding="UTF-8"?>\n'
            '<testsuites>'
            '<testsuite name="panemux/internal/app" tests="3" failures="1" errors="0" skipped="1" time="1.25">'
            '<testcase name="TestA" time="0.5"/>'
            '</testsuite>'
            '<testsuite name="panemux/internal/board" tests="2" failures="0" errors="0" skipped="0" time="0.5"/>'
            '</testsuites>'
        )
        frontend_junit = root / "test-results/vitest.xml"
        frontend_junit.write_text(
            '<?xml version="1.0" encoding="UTF-8"?>\n'
            '<testsuites>'
            '<testsuite name="src/hooks/useFoo.test.ts" tests="2" failures="0" errors="0" skipped="0">'
            '<testcase name="loads" time="0.1"/>'
            '<testcase name="updates" time="0.2"/>'
            '</testsuite>'
            '</testsuites>'
        )

        playwright_json = root / "test-results/e2e-playwright.json"
        attachments = [
            axe_attachment("dashboard", [("critical", "aria-required-children", 1), ("serious", "color-contrast", 2), ("moderate", "region", 7)]),
            axe_attachment("pane-settings", [("critical", "select-name", 1), ("serious", "color-contrast", 10)]),
            axe_attachment("task-dashboard", []),
            axe_attachment("host-connect-menu", [("serious", "color-contrast", 3)]),
        ]
        specs = []
        for i, attachment in enumerate(attachments):
            specs.append({
                "title": f"scan {i}",
                "tests": [{"results": [{"status": "passed", "attachments": [attachment]}]}],
            })
        playwright_json.write_text(json.dumps({"suites": [{"title": "a11y.spec.ts", "specs": specs}]}))
        return {
            "frontend_coverage": frontend_coverage,
            "go_coverage": go_coverage,
            "go_junit": go_junit,
            "frontend_junit": frontend_junit,
            "playwright_json": playwright_json,
        }

    def build(self, paths):
        return octocov_metrics.build_metrics(
            frontend_coverage=paths["frontend_coverage"],
            go_coverage=paths["go_coverage"],
            go_junit=paths["go_junit"],
            frontend_junit=paths["frontend_junit"],
            playwright_json=paths["playwright_json"],
        )

    def collect(self, paths):
        return octocov_metrics.collect_metrics(
            frontend_coverage=paths["frontend_coverage"],
            go_coverage=paths["go_coverage"],
            go_junit=paths["go_junit"],
            frontend_junit=paths["frontend_junit"],
            playwright_json=paths["playwright_json"],
        )

    def test_builds_and_writes_the_four_custom_metric_sets(self):
        with tempfile.TemporaryDirectory(prefix="panemux-octocov-metrics-test-") as tmp:
            paths = self.write_fixtures(Path(tmp))
            out_dir = Path(tmp) / "out"
            written = octocov_metrics.write_metrics(self.build(paths), out_dir)
            self.assertEqual(
                sorted(path.name for path in written),
                ["a11y-violations.json", "frontend-coverage.json", "go-coverage-blocks.json", "test-suites.json"],
            )

            frontend = json.loads((out_dir / "frontend-coverage.json").read_text())
            self.assertEqual(frontend["key"], "frontend_coverage_breakdown")
            self.assertNotIn("acceptables", frontend)
            self.assertEqual(
                [(m["key"], m["value"], m["unit"]) for m in frontend["metrics"]],
                [("lines", 91.25, "%"), ("branches", 82.0, "%"), ("functions", 87.5, "%"), ("statements", 90.0, "%")],
            )

            blocks = json.loads((out_dir / "go-coverage-blocks.json").read_text())
            values = {m["key"]: m["value"] for m in blocks["metrics"]}
            self.assertEqual(values, {
                "unexecuted_blocks": 1,
                "total_blocks": 2,
                "unexecuted_statements": 1,
                "total_statements": 3,
            })

            a11y = json.loads((out_dir / "a11y-violations.json").read_text())
            values = {m["key"]: m["value"] for m in a11y["metrics"]}
            self.assertEqual(values, {
                "total_nodes": 24,
                "dashboard_nodes": 10,
                "pane_settings_nodes": 11,
                "task_dashboard_nodes": 0,
                "host_connect_menu_nodes": 3,
            })

            for written_path in written:
                octocov_custom_metrics.validate_metrics_file(written_path)

            suites = json.loads((out_dir / "test-suites.json").read_text())
            values = {m["key"]: m["value"] for m in suites["metrics"]}
            self.assertEqual(values["go_tests_total"], 5)
            self.assertEqual(values["go_tests_passed"], 3)
            self.assertEqual(values["go_tests_failed"], 1)
            self.assertEqual(values["go_tests_skipped"], 1)
            self.assertEqual(values["frontend_tests_total"], 2)
            self.assertEqual(values["frontend_tests_passed"], 2)
            self.assertEqual(values["go_suite_panemux_internal_app_seconds"], 1.25)
            self.assertEqual(values["go_suite_panemux_internal_board_seconds"], 0.5)
            self.assertEqual(values["frontend_suite_src_hooks_usefoo_test_ts_seconds"], 0.3)
            self.assertEqual(len(values), 11)

    def test_strict_builder_rejects_missing_and_malformed_inputs(self):
        with tempfile.TemporaryDirectory(prefix="panemux-octocov-metrics-test-") as tmp:
            root = Path(tmp)
            paths = self.write_fixtures(root)
            missing = dict(paths, frontend_coverage=root / "missing.json")
            with self.assertRaises(octocov_metrics.MetricsError):
                self.build(missing)

            paths["frontend_coverage"].write_text('{"total":{"lines":{"pct":"high"}}}')
            with self.assertRaises(octocov_metrics.MetricsError):
                self.build(paths)

            paths["frontend_coverage"].write_text('{"total":{"lines":{"pct":1e999},"branches":{"pct":1},"functions":{"pct":1},"statements":{"pct":1}}}')
            with self.assertRaises(octocov_metrics.MetricsError):
                self.build(paths)

    def test_collect_metrics_omits_unavailable_sets_and_reports_why(self):
        with tempfile.TemporaryDirectory(prefix="panemux-octocov-metrics-test-") as tmp:
            root = Path(tmp)
            paths = self.write_fixtures(root)
            missing = dict(paths, frontend_coverage=root / "missing.json")
            metrics, warnings = self.collect(missing)
            self.assertNotIn("frontend_coverage_breakdown", metrics)
            self.assertIn("go_unexecuted_blocks", metrics)
            self.assertIn("a11y_violation_nodes", metrics)
            self.assertIn("test_counts_and_suite_times", metrics)
            self.assertTrue(any("frontend coverage summary" in warning for warning in warnings))

            paths["playwright_json"].write_text('{"suites": []}')
            metrics, warnings = self.collect(paths)
            self.assertIn("frontend_coverage_breakdown", metrics)
            self.assertNotIn("a11y_violation_nodes", metrics)
            self.assertTrue(any("playwright JSON" in warning for warning in warnings))

            paths["playwright_json"].write_text('{"suites": [{"specs": ["not-a-spec"]}]}')
            metrics, warnings = self.collect(paths)
            self.assertNotIn("a11y_violation_nodes", metrics)
            self.assertTrue(any("a11y" in warning or "playwright JSON" in warning for warning in warnings))

    def test_a11y_requires_every_scan_and_uses_the_latest_retry_attachment(self):
        with tempfile.TemporaryDirectory(prefix="panemux-octocov-metrics-test-") as tmp:
            root = Path(tmp)
            paths = self.write_fixtures(root)
            data = json.loads(paths["playwright_json"].read_text())
            data["suites"][0]["specs"][0]["tests"][0]["results"].insert(0, {
                "status": "failed",
                "attachments": [axe_attachment("dashboard", [("serious", "color-contrast", 99)])],
            })
            paths["playwright_json"].write_text(json.dumps(data))
            a11y = self.build(paths)["a11y_violation_nodes"]
            values = {m["key"]: m["value"] for m in a11y["metrics"]}
            self.assertEqual(values["dashboard_nodes"], 10)

            data["suites"][0]["specs"] = data["suites"][0]["specs"][:3]
            paths["playwright_json"].write_text(json.dumps(data))
            with self.assertRaises(octocov_metrics.MetricsError):
                self.build(paths)

    def test_suite_display_names_are_single_line_and_markdown_safe(self):
        self.assertNotRegex(
            octocov_custom_metrics.sanitize_display_text("safe\n\u2028\n**injected** [link](x)|_`"),
            r"[\\|\[\]<>\`*_#!()\x00-\x1f\u2028\u2029]",
        )
        long_name = "suite-" + "x" * 300
        key = octocov_custom_metrics.suite_metric_key("frontend", long_name)
        self.assertLessEqual(len(key), 120)
        self.assertRegex(key, r"[a-z0-9_]+\Z")
        collision_key = octocov_custom_metrics.suite_metric_key("frontend", long_name, "0123456789")
        self.assertLessEqual(len(collision_key), 120)
        self.assertRegex(collision_key, r"[a-z0-9_]+\Z")

    def test_oversized_suite_timing_set_is_capped_without_blocking_other_sets(self):
        with tempfile.TemporaryDirectory(prefix="panemux-octocov-metrics-test-") as tmp:
            root = Path(tmp)
            paths = self.write_fixtures(root)
            self.write_many_frontend_suites(paths["frontend_junit"], 247)
            out_dir = root / "out"
            cmd = [
                sys.executable,
                str(ROOT / "scripts/octocov_metrics.py"),
                "--out-dir",
                str(out_dir),
                "--frontend-coverage",
                str(paths["frontend_coverage"]),
                "--go-coverage",
                str(paths["go_coverage"]),
                "--go-junit",
                str(paths["go_junit"]),
                "--frontend-junit",
                str(paths["frontend_junit"]),
                "--playwright-json",
                str(paths["playwright_json"]),
            ]
            result = subprocess.run(cmd, capture_output=True, text=True)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertIn("capped suite duration rows", result.stderr)
            for filename in ("frontend-coverage.json", "go-coverage-blocks.json", "a11y-violations.json", "test-suites.json"):
                self.assertTrue((out_dir / filename).is_file(), filename)
            suites = json.loads((out_dir / "test-suites.json").read_text())
            self.assertEqual(len(suites["metrics"]), 256)
            keys = {metric["key"] for metric in suites["metrics"]}
            self.assertIn("frontend_suite_src_suite_246_test_ts_seconds", keys)
            self.assertNotIn("frontend_suite_src_suite_000_test_ts_seconds", keys)
            octocov_custom_metrics.validate_metrics_file(out_dir / "test-suites.json")

    def test_exact_suite_timing_cap_is_not_truncated(self):
        with tempfile.TemporaryDirectory(prefix="panemux-octocov-metrics-test-") as tmp:
            root = Path(tmp)
            paths = self.write_fixtures(root)
            self.write_many_frontend_suites(paths["frontend_junit"], 246)
            metrics, warnings = self.collect(paths)
            self.assertIn("test_counts_and_suite_times", metrics)
            self.assertEqual(len(metrics["test_counts_and_suite_times"]["metrics"]), 256)
            self.assertFalse(any("capped suite duration rows" in warning for warning in warnings))

            self.write_many_frontend_suites(paths["frontend_junit"], 247)
            built = self.build(paths)
            self.assertEqual(len(built["test_counts_and_suite_times"]["metrics"]), 256)

    def test_generated_set_validation_failure_is_isolated_per_set(self):
        with tempfile.TemporaryDirectory(prefix="panemux-octocov-metrics-test-") as tmp:
            root = Path(tmp)
            paths = self.write_fixtures(root)
            original = octocov_metrics.frontend_coverage_metrics
            octocov_metrics.frontend_coverage_metrics = lambda path: {
                "key": "frontend_coverage_breakdown",
                "name": "Frontend coverage breakdown",
                "metrics": [],
            }
            try:
                metrics, warnings = self.collect(paths)
            finally:
                octocov_metrics.frontend_coverage_metrics = original
            self.assertNotIn("frontend_coverage_breakdown", metrics)
            self.assertIn("go_unexecuted_blocks", metrics)
            self.assertIn("a11y_violation_nodes", metrics)
            self.assertIn("test_counts_and_suite_times", metrics)
            self.assertTrue(any("validation failed" in warning for warning in warnings))
            out_dir = root / "validated-out"
            octocov_metrics.write_metrics(metrics, out_dir)
            self.assertFalse((out_dir / "frontend-coverage.json").exists())
            self.assertTrue((out_dir / "go-coverage-blocks.json").is_file())
            self.assertTrue((out_dir / "a11y-violations.json").is_file())
            self.assertTrue((out_dir / "test-suites.json").is_file())

    def test_generated_suite_display_names_are_sanitized_and_validate(self):
        with tempfile.TemporaryDirectory(prefix="panemux-octocov-metrics-test-") as tmp:
            root = Path(tmp)
            paths = self.write_fixtures(root)
            paths["frontend_junit"].write_text(
                '<?xml version="1.0" encoding="UTF-8"?>\n'
                '<testsuites>'
                '<testsuite name="bad&#10;&#10;**[injected](https://example.invalid)|_`name`" tests="1" failures="0" errors="0" skipped="0">'
                '<testcase name="runs" time="0.1"/>'
                '</testsuite>'
                '</testsuites>'
            )
            out_dir = root / "out"
            written = octocov_metrics.write_metrics(self.build(paths), out_dir)
            for written_path in written:
                octocov_custom_metrics.validate_metrics_file(written_path)
            suites = json.loads((out_dir / "test-suites.json").read_text())
            display_names = [m["name"] for m in suites["metrics"] if m["key"].startswith("frontend_suite_")]
            self.assertEqual(len(display_names), 1)
            self.assertNotRegex(display_names[0], r"[\\|\[\]<>\`*_#!()\x00-\x1f]")

    def test_cli_writes_files_and_reports_input_errors(self):
        with tempfile.TemporaryDirectory(prefix="panemux-octocov-metrics-test-") as tmp:
            root = Path(tmp)
            paths = self.write_fixtures(root)
            out_dir = root / "cli-out"
            cmd = [
                sys.executable,
                str(ROOT / "scripts/octocov_metrics.py"),
                "--out-dir",
                str(out_dir),
                "--frontend-coverage",
                str(paths["frontend_coverage"]),
                "--go-coverage",
                str(paths["go_coverage"]),
                "--go-junit",
                str(paths["go_junit"]),
                "--frontend-junit",
                str(paths["frontend_junit"]),
                "--playwright-json",
                str(paths["playwright_json"]),
            ]
            ok = subprocess.run(cmd, capture_output=True, text=True)
            self.assertEqual(ok.returncode, 0, ok.stderr)
            self.assertTrue((out_dir / "test-suites.json").is_file())

            partial_out = root / "cli-partial-out"
            partial_out.mkdir()
            (partial_out / "a11y-violations.json").write_text('{"key":"a11y_violation_nodes","acceptables":["current.total_nodes < 1"],"metrics":[]}')
            partial_cmd = list(cmd)
            partial_cmd[partial_cmd.index(str(out_dir))] = str(partial_out)
            partial_cmd[partial_cmd.index(str(paths["playwright_json"]))] = str(root / "missing.json")
            partial = subprocess.run(partial_cmd, capture_output=True, text=True)
            self.assertEqual(partial.returncode, 0, partial.stderr)
            self.assertIn("playwright JSON", partial.stderr)
            self.assertFalse((partial_out / "a11y-violations.json").exists())
            self.assertTrue((partial_out / "frontend-coverage.json").is_file())
            self.assertTrue((partial_out / "go-coverage-blocks.json").is_file())
            self.assertTrue((partial_out / "test-suites.json").is_file())


if __name__ == "__main__":
    unittest.main()
