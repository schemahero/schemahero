"""Summarize fixture and planner timings from a MySQL integration job."""

import csv
import json
import sys
from collections import defaultdict
from pathlib import Path


def main():
    directory = Path(sys.argv[1])
    phase_file = directory / "phases.tsv"
    print("### MySQL integration timings\n")
    if not phase_file.is_file():
        print("No fixture timings were recorded.")
        return

    totals = defaultdict(float)
    fixtures = defaultdict(dict)
    with phase_file.open() as source:
        for fixture, phase, seconds in csv.reader(source, delimiter="\t"):
            elapsed = float(seconds)
            totals[phase] += elapsed
            fixtures[fixture][phase] = elapsed

    print("| Phase | Total (s) |\n| --- | ---: |")
    for phase, total in sorted(totals.items(), key=lambda item: -item[1]):
        print(f"| {phase} | {total:.3f} |")

    print("\n| Slowest plan fixtures | Plan (s) | Metadata queries | Metadata (s) |")
    print("| --- | ---: | ---: | ---: |")
    planned = sorted(
        ((name, phases["plan"]) for name, phases in fixtures.items() if "plan" in phases),
        key=lambda item: -item[1],
    )
    for fixture, elapsed in planned[:10]:
        report = directory / f"{fixture}.json"
        if not report.is_file() or not report.stat().st_size:
            print(f"| {fixture} | {elapsed:.3f} | — | — |")
            continue
        phases = json.loads(report.read_text())["phases"]
        metadata = [value for phase, value in phases.items() if phase.startswith("mysql.metadata.")]
        count = sum(metric["count"] for metric in metadata)
        seconds = sum(metric["total_ns"] for metric in metadata) / 1e9
        print(f"| {fixture} | {elapsed:.3f} | {count} | {seconds:.3f} |")


if __name__ == "__main__":
    main()
