#!/usr/bin/env python3
"""Validate fixed-name octocov custom-metric JSON artifacts."""

from pathlib import Path
import sys

from octocov_custom_metrics import validate_metrics_file


def main(argv):
    if not argv:
        print(f"usage: {Path(sys.argv[0]).name} <metric-json> [<metric-json> ...]", file=sys.stderr)
        return 2
    rc = 0
    for arg in argv:
        path = Path(arg)
        try:
            validate_metrics_file(path)
        except Exception as exc:
            message = str(exc)
            if len(message) > 240:
                message = message[:237] + "..."
            print(f"octocov-metrics-validate: {path.name}: {message}", file=sys.stderr)
            rc = 1
    return rc


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
