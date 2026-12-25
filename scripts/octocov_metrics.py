#!/usr/bin/env python3
"""Build octocov custom-metric JSON files from the ci job's test outputs."""

import argparse
import base64
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import xml.etree.ElementTree as ET

import octocov_custom_metrics


class MetricsError(ValueError):
    """An input needed for the custom metrics is missing or malformed."""


def metric(key, name, value, unit):
    if not octocov_custom_metrics.is_finite_number(value):
        raise MetricsError(f"metric {key!r}: expected a finite number, got {value!r}")
    return {"key": key, "name": name, "value": value, "unit": unit}


def metric_set(key, name, metrics):
    return {"key": key, "name": name, "metrics": metrics}


def load_json(path, label):
    try:
        with open(path, encoding="utf-8") as f:
            return json.load(f)
    except FileNotFoundError as exc:
        raise MetricsError(f"{label}: missing input file: {path}") from exc
    except (OSError, json.JSONDecodeError) as exc:
        raise MetricsError(f"{label}: cannot read JSON from {path}: {exc}") from exc


def number(value, label):
    if isinstance(value, bool) or not isinstance(value, (int, float)):
        raise MetricsError(f"{label}: expected a number, got {value!r}")
    return value


def frontend_coverage_metrics(path):
    data = load_json(path, "frontend coverage summary")
    total = data.get("total") if isinstance(data, dict) else None
    if not isinstance(total, dict):
        raise MetricsError("frontend coverage summary: missing object member 'total'")
    metrics = []
    for key, name in (
        ("lines", "Lines"),
        ("branches", "Branches"),
        ("functions", "Functions"),
        ("statements", "Statements"),
    ):
        section = total.get(key)
        if not isinstance(section, dict):
            raise MetricsError(f"frontend coverage summary: missing object member 'total.{key}'")
        pct = number(section.get("pct"), f"frontend coverage summary total.{key}.pct")
        metrics.append(metric(key, name, pct, "%"))
    return metric_set("frontend_coverage_breakdown", "Frontend coverage breakdown", metrics)


def go_coverage_block_metrics(path):
    if not path.is_file():
        raise MetricsError(f"Go coverage profile: missing input file: {path}")
    script = Path(__file__).with_name("coverage_blocks.sh")
    result = subprocess.run(
        ["sh", str(script), "--summary", "--profile", str(path)],
        capture_output=True,
        text=True,
        check=False,
    )
    if result.returncode != 0:
        detail = (result.stderr or result.stdout).strip().splitlines()
        suffix = f": {detail[-1]}" if detail else ""
        raise MetricsError(f"Go coverage profile: coverage-blocks summary failed{suffix}")
    first = result.stdout.strip().splitlines()[0] if result.stdout.strip() else ""
    match = re.fullmatch(
        r"coverage-blocks: (\d+) of (\d+) blocks never executed \((\d+) of (\d+) statements\)",
        first,
    )
    if not match:
        raise MetricsError(f"Go coverage profile: unexpected coverage-blocks summary: {first!r}")
    zero_blocks, total_blocks, zero_statements, total_statements = (int(part) for part in match.groups())
    return metric_set(
        "go_unexecuted_blocks",
        "Go unexecuted coverage blocks",
        [
            metric("unexecuted_blocks", "Unexecuted blocks", zero_blocks, " blocks"),
            metric("total_blocks", "Total blocks", total_blocks, " blocks"),
            metric("unexecuted_statements", "Unexecuted statements", zero_statements, " statements"),
            metric("total_statements", "Total statements", total_statements, " statements"),
        ],
    )


A11Y_LABELS = (
    ("dashboard", "dashboard_nodes", "Dashboard"),
    ("pane-settings", "pane_settings_nodes", "Pane settings"),
    ("task-dashboard", "task_dashboard_nodes", "Task dashboard"),
    ("host-connect-menu", "host_connect_menu_nodes", "Host connect menu"),
)


def iter_specs(suite):
    for spec in suite.get("specs", []):
        yield spec
    for child in suite.get("suites", []):
        if isinstance(child, dict):
            yield from iter_specs(child)


def attachment_text(attachment, label):
    body = attachment.get("body")
    if body is not None:
        try:
            return base64.b64decode(body).decode("utf-8")
        except (ValueError, UnicodeDecodeError) as exc:
            raise MetricsError(f"playwright JSON: cannot decode axe attachment for {label}: {exc}") from exc
    attachment_path = attachment.get("path")
    if attachment_path:
        try:
            return Path(attachment_path).read_text(encoding="utf-8")
        except OSError as exc:
            raise MetricsError(f"playwright JSON: cannot read axe attachment for {label}: {exc}") from exc
    raise MetricsError(f"playwright JSON: axe attachment for {label} has neither body nor path")


def axe_nodes(text, label):
    total = 0
    for line in text.splitlines():
        parts = line.split("\t")
        if len(parts) < 3 or not parts[2].endswith(" node(s)"):
            continue
        try:
            total += int(parts[2].split(" ", 1)[0])
        except ValueError as exc:
            raise MetricsError(f"playwright JSON: malformed node count in axe attachment for {label}: {line!r}") from exc
    return total


def a11y_metrics(path):
    data = load_json(path, "playwright JSON")
    suites = data.get("suites") if isinstance(data, dict) else None
    if not isinstance(suites, list):
        raise MetricsError("playwright JSON: missing array member 'suites'")

    nodes = {}
    for suite in suites:
        if not isinstance(suite, dict):
            continue
        for spec in iter_specs(suite):
            for test in spec.get("tests", []):
                for result in test.get("results", []):
                    for attachment in result.get("attachments", []):
                        name = attachment.get("name", "")
                        for label, _, _ in A11Y_LABELS:
                            if name == f"axe-{label}.txt":
                                nodes[label] = axe_nodes(attachment_text(attachment, label), label)

    missing = [label for label, _, _ in A11Y_LABELS if label not in nodes]
    if missing:
        raise MetricsError(f"playwright JSON: missing axe attachment(s): {', '.join(missing)}")

    metrics = [metric("total_nodes", "Total violation nodes", sum(nodes.values()), " nodes")]
    for label, key, name in A11Y_LABELS:
        metrics.append(metric(key, f"{name} violation nodes", nodes[label], " nodes"))
    return metric_set("a11y_violation_nodes", "A11y violation nodes", metrics)


def local_name(tag):
    return tag.rsplit("}", 1)[-1]


def int_attribute(elem, name):
    value = elem.get(name)
    if value in (None, ""):
        return 0
    try:
        return int(value)
    except ValueError as exc:
        raise MetricsError(f"JUnit XML: testsuite {elem.get('name')!r} has non-integer {name}={value!r}") from exc


def parse_junit(path, label):
    try:
        root = ET.parse(path).getroot()
    except FileNotFoundError as exc:
        raise MetricsError(f"{label}: missing input file: {path}") from exc
    except (OSError, ET.ParseError) as exc:
        raise MetricsError(f"{label}: cannot parse XML from {path}: {exc}") from exc

    suites = [elem for elem in root.iter() if local_name(elem.tag) == "testsuite"]
    if not suites:
        raise MetricsError(f"{label}: no testsuite elements")

    totals = {"tests": 0, "failures": 0, "errors": 0, "skipped": 0}
    durations = []
    for suite in suites:
        name = suite.get("name") or "unnamed"
        cases = [case for case in suite if local_name(case.tag) == "testcase"]
        tests = int_attribute(suite, "tests") or len(cases)
        totals["tests"] += tests
        totals["failures"] += int_attribute(suite, "failures")
        totals["errors"] += int_attribute(suite, "errors")
        totals["skipped"] += int_attribute(suite, "skipped")

        time_value = suite.get("time")
        if time_value not in (None, ""):
            try:
                duration = float(time_value)
            except ValueError as exc:
                raise MetricsError(f"{label}: testsuite {name!r} has non-numeric time={time_value!r}") from exc
        else:
            duration = 0.0
            for case in cases:
                try:
                    duration += float(case.get("time") or 0)
                except ValueError as exc:
                    raise MetricsError(f"{label}: testcase in suite {name!r} has a non-numeric time") from exc
        durations.append((name, round(duration, 3)))
    return totals, durations


def test_suite_metrics(go_path, frontend_path, warnings=None):
    parsed = []
    metrics = []
    for prefix, display, path in (
        ("go", "Go", go_path),
        ("frontend", "Frontend", frontend_path),
    ):
        totals, durations = parse_junit(path, f"{display} JUnit XML")
        parsed.append((prefix, display, durations))
        failed = totals["failures"] + totals["errors"]
        passed = max(totals["tests"] - failed - totals["skipped"], 0)
        metrics.extend([
            metric(f"{prefix}_tests_total", f"{display} tests total", totals["tests"], " tests"),
            metric(f"{prefix}_tests_passed", f"{display} tests passed", passed, " tests"),
            metric(f"{prefix}_tests_failed", f"{display} tests failed", failed, " tests"),
            metric(f"{prefix}_tests_skipped", f"{display} tests skipped", totals["skipped"], " tests"),
        ])

    all_durations = []
    for prefix, display, durations in parsed:
        for name, duration in durations:
            all_durations.append((prefix, display, name, duration))

    duration_cap = octocov_custom_metrics.MAX_METRICS_PER_SET - len(metrics)
    cap_warning = None
    if len(all_durations) > duration_cap:
        omitted = len(all_durations) - duration_cap
        all_durations = sorted(
            all_durations,
            key=lambda item: (-item[3], item[0], item[2]),
        )[:duration_cap]
        cap_warning = (
            "test counts and suite times: capped suite duration rows "
            f"at {duration_cap} by longest duration ({omitted} omitted); fixed test counts are complete"
        )

    used = {}
    for prefix, display, name, duration in sorted(all_durations, key=lambda item: (item[0], item[2])):
        key = octocov_custom_metrics.suite_metric_key(prefix, name)
        if key in used and used[key] != name:
            digest = hashlib.sha1(name.encode()).hexdigest()[:10]
            key = octocov_custom_metrics.suite_metric_key(prefix, name, digest)
        if key in used or len(key) > octocov_custom_metrics.MAX_GENERATED_KEY_LENGTH:
            raise MetricsError(f"JUnit XML: duplicate duration metric key {key!r}")
        used[key] = name
        display_name = octocov_custom_metrics.sanitize_display_text(f"{display} suite {name}")
        metrics.append(metric(key, display_name, duration, " s"))

    if cap_warning is not None and warnings is not None:
        warnings.append(cap_warning)
    return metric_set("test_counts_and_suite_times", "Test counts and suite execution times", metrics)


def metric_builders(frontend_coverage, go_coverage, go_junit, frontend_junit, playwright_json, warnings=None):
    return (
        ("frontend_coverage_breakdown", lambda: frontend_coverage_metrics(Path(frontend_coverage))),
        ("go_unexecuted_blocks", lambda: go_coverage_block_metrics(Path(go_coverage))),
        ("a11y_violation_nodes", lambda: a11y_metrics(Path(playwright_json))),
        ("test_counts_and_suite_times", lambda: test_suite_metrics(Path(go_junit), Path(frontend_junit), warnings)),
    )


def collect_metrics(frontend_coverage, go_coverage, go_junit, frontend_junit, playwright_json):
    metrics = {}
    warnings = []
    for key, build in metric_builders(
        frontend_coverage,
        go_coverage,
        go_junit,
        frontend_junit,
        playwright_json,
        warnings,
    ):
        try:
            candidate = build()
            octocov_custom_metrics.validate_metric_set(candidate, key)
            metrics[key] = candidate
        except MetricsError as exc:
            warnings.append(str(exc))
        except octocov_custom_metrics.CustomMetricValidationError as exc:
            warnings.append(f"{key}: generated metric validation failed: {exc}")
        except Exception as exc:
            warnings.append(f"{key}: unexpected input processing error: {exc}")
    return metrics, warnings


def build_metrics(frontend_coverage, go_coverage, go_junit, frontend_junit, playwright_json):
    metrics, warnings = collect_metrics(
        frontend_coverage=frontend_coverage,
        go_coverage=go_coverage,
        go_junit=go_junit,
        frontend_junit=frontend_junit,
        playwright_json=playwright_json,
    )
    if warnings and len(metrics) < len(OUTPUT_FILES):
        raise MetricsError(warnings[0])
    return metrics


OUTPUT_FILES = {
    "frontend_coverage_breakdown": "frontend-coverage.json",
    "go_unexecuted_blocks": "go-coverage-blocks.json",
    "a11y_violation_nodes": "a11y-violations.json",
    "test_counts_and_suite_times": "test-suites.json",
}


def write_metrics(metrics, out_dir):
    out_dir = Path(out_dir)
    out_dir.mkdir(parents=True, exist_ok=True)
    for filename in OUTPUT_FILES.values():
        try:
            (out_dir / filename).unlink()
        except FileNotFoundError:
            pass
    written = []
    for key in (
        "frontend_coverage_breakdown",
        "go_unexecuted_blocks",
        "a11y_violation_nodes",
        "test_counts_and_suite_times",
    ):
        if key not in metrics:
            continue
        path = out_dir / OUTPUT_FILES[key]
        fd, tmp_name = tempfile.mkstemp(prefix=".octocov-metrics-", dir=out_dir)
        try:
            with os.fdopen(fd, "w", encoding="utf-8") as f:
                json.dump(metrics[key], f, indent=2, sort_keys=True)
                f.write("\n")
            os.replace(tmp_name, path)
        except Exception:
            try:
                os.unlink(tmp_name)
            except OSError:
                pass
            raise
        written.append(path)
    return written


def parse_args(argv):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--out-dir", required=True, type=Path)
    parser.add_argument("--frontend-coverage", required=True, type=Path)
    parser.add_argument("--go-coverage", required=True, type=Path)
    parser.add_argument("--go-junit", required=True, type=Path)
    parser.add_argument("--frontend-junit", required=True, type=Path)
    parser.add_argument("--playwright-json", required=True, type=Path)
    return parser.parse_args(argv)


def main(argv=None):
    args = parse_args(argv)
    metrics, warnings = collect_metrics(
        frontend_coverage=args.frontend_coverage,
        go_coverage=args.go_coverage,
        go_junit=args.go_junit,
        frontend_junit=args.frontend_junit,
        playwright_json=args.playwright_json,
    )
    for warning in warnings:
        print(f"octocov-metrics: warning: {warning}", file=sys.stderr)
    write_metrics(metrics, args.out_dir)
    return 0


if __name__ == "__main__":
    sys.exit(main())
