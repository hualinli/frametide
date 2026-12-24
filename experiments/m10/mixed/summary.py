"""Summarize both deterministic runs. No external packages."""
import csv
import re
from pathlib import Path

root = Path(__file__).resolve().parent


def summarize(label):
    with (root / (label + ".csv")).open() as data:
        rows = list(csv.DictReader(data))
    phases = {row["phase"]: row for row in rows}
    assert {"start", "load", "end", "verified", "idle"} <= phases.keys()
    assert int(phases["verified"]["requests"]) == 180000
    checks = (root / (label + ".txt")).read_text().splitlines()
    assert checks[0].startswith("verified lists,changes,noops,replays:")
    assert sum(map(int, re.findall(r"\d+", checks[0])[:3])) == 180000
    print(label, *checks, sep="\n")
    for stage in ("start", "peak", "verified", "idle"):
        row = max(rows, key=lambda r: int(r["bytes"])) if stage == "peak" else phases[stage]
        print(stage, round(int(row["bytes"]) / 2**20, 3), "MiB", row["keys"], "keys")
    print("peak RSS MiB", round(max(int(row["rss"]) for row in rows) / 2**20, 3))
    print("load ops/s", round(180000 / float(phases["end"]["seconds"])))
    print("SQL", phases["end"]["video_sql"], phases["end"]["comment_sql"])
    return checks[0]


if __name__ == "__main__":
    before = summarize("baseline")
    after = summarize("optimized")
    assert before == after
