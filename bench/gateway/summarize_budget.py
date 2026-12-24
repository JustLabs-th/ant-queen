"""Show per-request stage means and the client latency budget for Phase 5."""

import json
from pathlib import Path
import sys


def report(path):
    rows = [json.loads(line) for line in path.read_text().splitlines()]
    rounds = 1 if rows and rows[0]["duration_target"] else 3
    expected = [(h, m, i + 1) for h in ("mock", "queen")
                for m in ("chat", "stream") for i in range(rounds)]
    if [(r["host"], r["mode"], r["round"]) for r in rows] != expected:
        raise ValueError(f"{path}: incomplete Phase 5 run")
    total = 0
    print(path.name)
    print("mode round rps mean_ms quota admit headers capture finish other target gap")
    for r in rows:
        if r["explicit_commit"] or r["concurrency"] != 8 or r["requests"] != r["upstream"]:
            raise ValueError("Expected normal 8-client traffic without cache hits")
        if r["host"] == "mock":
            continue
        total += r["requests"] + (64 if r["round"] == 1 else 0)
        if r["ledger"] != dict(keys=1, checked_per_key=total, spent_per_key=total*76, reserved=0):
            raise ValueError("Unexpected cumulative settlement")
        s = r["stage_ms"]
        # Queue and DB timings are nested. Auth and model overlap each other,
        # and quota release overlaps finish. Leave unassigned time in 'other'.
        parts = [s["quota"], s["reserve_attempt"], s["upstream_headers"],
                 s["capture"] + s.get("stream_capture", 0), s["finish"]]
        mean = r["mean_ms"]
        target = 8000 / (3000 if r["mode"] == "chat" else 1200)
        values = [r["rps"], mean, *parts, mean - sum(parts), target, mean - target]
        print(r["mode"], r["round"], *(f"{v:.3f}" for v in values))


if __name__ == "__main__":
    if not sys.argv[1:]:
        raise SystemExit("Pass one or more Phase 5 JSONL files with stage_ms and ledger")
    for arg in sys.argv[1:]:
        report(Path(arg))
