"""Print the median of the three runs for each workload."""

from collections import defaultdict
import json
import sys
from pathlib import Path
from statistics import median

rows = defaultdict(list)
count = calls = 0
filename = "results.jsonl"
for variant in ("datasync", "phase4", "phase3", "phase2"):
    if "--" + variant in sys.argv:
        filename = f"results-{variant}.jsonl"
        break
for line in Path(__file__).with_name(filename).read_text().splitlines():
    result = json.loads(line)
    rows[result["mode"], result["concurrency"], result["host"]].append(result)
    count += result["requests"]
    calls += result["upstream"]

if len(rows) != 10 or any(
    sorted(x["round"] for x in group) != [1, 2, 3] for group in rows.values()
):
    raise ValueError("Expected 3 complete rounds of all 10 cases")
print(count, "requests,", calls, "upstream calls")
print(
    "| Mode | Clients | Gateway | Req/s | P50 ms | P95 ms | P99 ms | First output P95 ms | CPU ms/req | RSS MiB |"
)
print("|---|---:|---|---:|---:|---:|---:|---:|---:|---:|")
for (mode, workers, host), group in rows.items():
    metrics = []
    for key in (
        "rps",
        "p50_ms",
        "p95_ms",
        "p99_ms",
        "first_p95_ms",
        "cpu_ms_per_request",
        "rss_mib",
    ):
        metrics.append(
            f"{median(x[key] for x in group):.2f}" if key in group[0] else "-"
        )
    print(
        "|",
        mode,
        "|",
        workers,
        "|",
        {"bf": "Bifrost", "queen": "ant-queen"}[host],
        "|",
        " | ".join(metrics),
        "|",
    )
