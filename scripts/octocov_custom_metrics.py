"""Shared validation and display normalization for octocov custom metrics."""

import hashlib
import json
import math
from pathlib import Path
import re


class CustomMetricValidationError(ValueError):
    """A custom-metric artifact does not match the informational-only contract."""


EXPECTED_KEYS = {
    "frontend-coverage.json": "frontend_coverage_breakdown",
    "go-coverage-blocks.json": "go_unexecuted_blocks",
    "a11y-violations.json": "a11y_violation_nodes",
    "test-suites.json": "test_counts_and_suite_times",
}

MAX_METRICS_PER_SET = 256
MAX_METRIC_KEY_LENGTH = 160
MAX_GENERATED_KEY_LENGTH = 120
MAX_DISPLAY_LENGTH = 120
MAX_UNIT_LENGTH = 20
METRIC_KEY_RE = re.compile(r"[a-z0-9_]+\Z")
MARKDOWN_STRUCTURE_CHARS = set("\\|[]<>`*_#!()")


def slugify(name):
    slug = re.sub(r"[^a-z0-9]+", "_", name.lower()).strip("_")
    return slug or "unnamed"


def suite_metric_key(prefix, name, digest=None):
    base = slugify(name)
    prefix_part = f"{prefix}_suite_"
    suffix = f"_{digest}_seconds" if digest else "_seconds"
    key = f"{prefix_part}{base}{suffix}"
    if len(key) <= MAX_GENERATED_KEY_LENGTH:
        return key
    if digest is None:
        digest = hashlib.sha1(name.encode()).hexdigest()[:10]
        suffix = f"_{digest}_seconds"
    keep = MAX_GENERATED_KEY_LENGTH - len(prefix_part) - len(suffix)
    return prefix_part + (base[:keep].rstrip("_") or "unnamed") + suffix


def unsafe_display_char(ch):
    return not ch.isprintable() or ch in MARKDOWN_STRUCTURE_CHARS


def sanitize_display_text(text, max_length=MAX_DISPLAY_LENGTH):
    """Return a single-line display string without Markdown structure characters."""
    chars = []
    for ch in text:
        if unsafe_display_char(ch):
            chars.append(" ")
        else:
            chars.append(ch)
    cleaned = re.sub(r"\s+", " ", "".join(chars)).strip()
    if len(cleaned) > max_length:
        cleaned = cleaned[: max_length - 3].rstrip() + "..."
    return cleaned or "unnamed"


def validate_display_string(value, label, max_length=MAX_DISPLAY_LENGTH):
    if not isinstance(value, str) or not value:
        raise CustomMetricValidationError(f"{label}: display string must be a non-empty string")
    if len(value) > max_length:
        raise CustomMetricValidationError(f"{label}: display string exceeds {max_length} characters")
    for ch in value:
        if unsafe_display_char(ch):
            raise CustomMetricValidationError(
                f"{label}: display string contains a control or Markdown structure character"
            )


def validate_unit_string(value, label):
    validate_display_string(value, label, MAX_UNIT_LENGTH)


def is_finite_number(value):
    if isinstance(value, bool) or not isinstance(value, (int, float)):
        return False
    try:
        return math.isfinite(value)
    except OverflowError:
        return False


def object_without_duplicates(pairs):
    result = {}
    for key, value in pairs:
        if key in result:
            raise CustomMetricValidationError(f"duplicate object key {key!r}")
        result[key] = value
    return result


def validate_keys_exact(data, expected, label):
    if "acceptables" in data:
        raise CustomMetricValidationError(f"{label}: acceptables is not allowed in informational metrics")
    keys = set(data)
    missing = expected - keys
    unexpected = keys - expected
    if missing:
        raise CustomMetricValidationError(f"{label}: missing required key(s): {', '.join(sorted(missing))}")
    if unexpected:
        rendered = ", ".join(repr(key) for key in sorted(unexpected))
        raise CustomMetricValidationError(f"{label}: unexpected key(s): {rendered}")


def validate_metric_set(data, expected_key):
    if not isinstance(data, dict):
        raise CustomMetricValidationError("custom metric file must contain one JSON object")
    validate_keys_exact(data, {"key", "name", "metrics"}, "custom metric set")
    if data["key"] != expected_key:
        raise CustomMetricValidationError(
            f"custom metric set: expected key {expected_key!r}, got {data['key']!r}"
        )
    validate_display_string(data["name"], "custom metric set name")

    metrics = data["metrics"]
    if not isinstance(metrics, list) or not metrics:
        raise CustomMetricValidationError("custom metric set: metrics must be a non-empty array")
    if len(metrics) > MAX_METRICS_PER_SET:
        raise CustomMetricValidationError(
            f"custom metric set: at most {MAX_METRICS_PER_SET} metrics are allowed"
        )

    seen = set()
    for index, metric in enumerate(metrics):
        label = f"metrics[{index}]"
        if not isinstance(metric, dict):
            raise CustomMetricValidationError(f"{label}: metric must be an object")
        validate_keys_exact(metric, {"key", "name", "value", "unit"}, label)
        key = metric["key"]
        if (
            not isinstance(key, str)
            or not METRIC_KEY_RE.fullmatch(key)
            or len(key) > MAX_METRIC_KEY_LENGTH
        ):
            raise CustomMetricValidationError(
                f"{label}: metric key must be 1-{MAX_METRIC_KEY_LENGTH} lowercase letters, digits, or underscores"
            )
        if key in seen:
            raise CustomMetricValidationError(f"duplicate metric key {key!r}")
        seen.add(key)
        validate_display_string(metric["name"], f"{label} name")
        value = metric["value"]
        if not is_finite_number(value):
            raise CustomMetricValidationError(f"{label}: value must be a finite number")
        validate_unit_string(metric["unit"], f"{label} unit")


def validate_metrics_file(path):
    path = Path(path)
    expected_key = EXPECTED_KEYS.get(path.name)
    if expected_key is None:
        raise CustomMetricValidationError(f"unexpected custom metric filename {path.name!r}")
    try:
        with open(path, encoding="utf-8") as f:
            data = json.load(f, object_pairs_hook=object_without_duplicates)
    except FileNotFoundError as exc:
        raise CustomMetricValidationError(f"missing input file: {path}") from exc
    except json.JSONDecodeError as exc:
        raise CustomMetricValidationError(f"cannot parse JSON: {exc}") from exc
    except OSError as exc:
        raise CustomMetricValidationError(f"cannot read JSON: {exc}") from exc
    validate_metric_set(data, expected_key)
    return data
