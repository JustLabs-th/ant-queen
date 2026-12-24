"""Validate complete paired runs and summarize medians by key count and clients."""

from collections import defaultdict
import json
from pathlib import Path
from statistics import median
import sys


def summarize(paths):
    groups = defaultdict(list)
    builds = {}
    order = ["baseline", "queen"]
    for path in paths:
        rows = [json.loads(line) for line in path.read_text().splitlines()]
        if len(rows) != 16:
            raise ValueError(f"{path}: expected 16 measurements")
        keys = rows[0]["ledger"]["keys"]
        if keys not in (1, 8):
            raise ValueError(f"{path}: invalid key count")
        clients = rows[0]["concurrency"]
        size = 50 * clients
        expected = 0
        for i, row in enumerate(rows):
            mode = "chat" if i < 8 else "stream"
            rep = (i % 8) // 2
            host = order[(i + rep) % 2]
            if i % 8 == 0:
                expected += 16 * clients
            expected += size
            n = expected // keys
            if (
                (row["mode"], row["round"], row["variant"]) != (mode, rep + 1, host)
                or row["requests"] != size
                or row["upstream"] != size
                or row["concurrency"] != clients
                or row["ledger"] != dict(keys=keys, checked_per_key=n,
                                          spent_per_key=n * 76, reserved=0)
                or builds.setdefault(host, row["sha256"]) != row["sha256"]
            ):
                raise ValueError(f"{path}: inconsistent row {i+1}")
            groups[keys, clients, mode, host].append(row)
    if len(set(builds.values())) != 2:
        raise ValueError("Expected two different gateway builds")
    print("keys clients mode build rounds RPS P95_ms queue_ms batch_size")
    for group, rows in sorted(groups.items()):
        values = [median(row[k] for row in rows) for k in ("rps", "p95_ms")]
        values += [median(row["billing"][k] for row in rows)
                   for k in ("queue_ms", "batch_size")]
        print(*group, len(rows), *(round(v, 5) for v in values))


if __name__ == "__main__":
    summarize([Path(p) for p in sys.argv[1:]] or sorted(Path(__file__).parent.glob("queue-*.jsonl")))
