"""Summarize successive profiles. Each row is the median of three batches."""

import json
from pathlib import Path
from statistics import median


def load(suffix):
    path = Path(__file__).with_name(f"stages{suffix}.jsonl")
    rows = [json.loads(line) for line in path.read_text().splitlines()]
    if len(rows) != 12 or any(r["requests"] != r["upstream"] for r in rows):
        raise ValueError(f"Incomplete measurements in {path}")
    return rows


def summary(rows, mode, workers):
    batch = [r for r in rows if r["mode"] == mode and r["concurrency"] == workers]
    if sorted(r["round"] for r in batch) != [1, 2, 3]:
        raise ValueError("Missing measurement round")
    result = {
        k: median(r[k] for r in batch)
        for k in batch[0]
        if k not in ("stage_ms", "mode", "host")
    }
    result["range"] = (
        f'{min(r["rps"] for r in batch):.0f}–{max(r["rps"] for r in batch):.0f}'
    )
    for k in batch[0]["stage_ms"]:
        result[k] = median(r["stage_ms"][k] for r in batch)
    return result


def table(header, columns, rows):
    print("| " + " | ".join(header) + " |")
    print("|---|---|" + "---:|" * len(columns))
    for label, name, result in rows:
        values = [result.get(k, "-") for k in columns]
        print(
            "|",
            label,
            "|",
            name,
            "|",
            " | ".join(f"{v:.2f}" if isinstance(v, float) else v for v in values),
            "|",
        )


if __name__ == "__main__":
    sets = [
        (name, load(suffix))
        for name, suffix in (
            ("Before", "-before"),
            ("Reserve", "-reserve"),
            ("Settlement", "-settlement"),
            ("Capture", "-capture"),
            ("After", ""),
        )
    ]
    table(
        [
            "Load",
            "Build",
            "Req/s",
            "Range",
            "P50",
            "P95",
            "P99",
            "First output P95",
            "CPU ms/req",
            "RSS MiB",
        ],
        [
            "rps",
            "range",
            "p50_ms",
            "p95_ms",
            "p99_ms",
            "first_p95_ms",
            "cpu_ms_per_request",
            "rss_mib",
        ],
        [
            (f"{mode} × {workers}", name, summary(data, mode, workers))
            for mode in ("chat", "stream")
            for workers in (1, 8)
            for name, data in (sets[0], sets[-1])
        ],
    )
    print()
    fields = [
        "start",
        "reserve",
        "attempt",
        "capture",
        "stream_capture",
        "finish_attempt",
        "finish",
    ]
    table(
        ["Mode", "Build", *fields],
        fields,
        [
            (mode, name, summary(data, mode, 8))
            for mode in ("chat", "stream")
            for name, data in sets
        ],
    )
