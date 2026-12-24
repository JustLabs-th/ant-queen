"""Synthetic OpenAI endpoint and closed-loop client. Standard library only."""

import concurrent.futures
import http.client
import http.server
import json
import math
from pathlib import Path
import sys
import threading
import time

MODEL = "gpt-4o-mini"
TEXT = "blue " * 32
USAGE = dict(prompt_tokens=12, completion_tokens=32, total_tokens=44)
calls = 0
lock = threading.Lock()


class Mock(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    disable_nagle_algorithm = True

    def log_message(self, *args):
        pass

    def do_GET(self):
        self.reply(str(calls).encode(), False)

    def reply(self, data, stream):
        self.send_response(200)
        self.send_header(
            "Content-Type", "text/event-stream" if stream else "application/json"
        )
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_POST(self):
        global calls
        req = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        if not self.path.endswith("/chat/completions") or req.get("model") != MODEL:
            return self.send_error(400)
        with lock:
            calls += 1
            seq = calls
        base = dict(id=f"chatcmpl-{seq}", model=MODEL, created=int(time.time()))
        if not req.get("stream"):
            choice = dict(
                index=0,
                message=dict(role="assistant", content=TEXT),
                finish_reason="stop",
            )
            return self.reply(
                json.dumps(
                    dict(base, object="chat.completion", choices=[choice], usage=USAGE)
                ).encode(),
                False,
            )
        base["object"] = "chat.completion.chunk"

        def frame(delta, finish=None):
            choice = dict(index=0, delta=delta, finish_reason=finish)
            return "data: " + json.dumps(dict(base, choices=[choice])) + "\n\n"

        data = (
            frame({"role": "assistant"})
            + frame({"content": "blue "}) * 32
            + frame({}, "stop")
        )
        data += (
            "data: "
            + json.dumps(dict(base, choices=[], usage=USAGE))
            + "\n\ndata: [DONE]\n\n"
        )
        self.reply(data.encode(), True)


def api(host, path, body=None):
    conn = http.client.HTTPConnection(host, 8080, timeout=8)
    conn.request(
        "POST" if body else "GET",
        path,
        json.dumps(body) if body else None,
        {"Content-Type": "application/json", "X-Gateway-Admin": "1"},
    )
    resp = conn.getresponse()
    data = resp.read()
    conn.close()
    if resp.status != 200 and resp.status != 201:
        raise RuntimeError((resp.status, data[:200]))
    return json.loads(data)


def run(host, mode, workers, n, duration=0):
    stream = mode == "stream"
    body = json.dumps(
        dict(
            model=MODEL,
            messages=[dict(role="user", content="Repeat blue 32 times")],
            max_tokens=64,
            temperature=0,
            stream=stream,
            **({"stream_options": {"include_usage": True}} if stream else {}),
        )
    )
    if mode in ("prime", "hit") and Path("/tmp/round").exists():
        body = body.replace(
            "Repeat", Path("/tmp/round").read_text().strip() + " Repeat"
        )
    headers = {"Content-Type": "application/json"}
    if host == "bf":
        headers["x-bf-vk"] = open("/tmp/bf-key").read()
    if host == "queen" and "--multi" not in sys.argv:
        headers["Authorization"] = "Bearer " + open("/tmp/key").read()
    if mode in ("hit", "miss", "prime"):
        headers["X-Gateway-Cache"] = "use"
    barrier = threading.Barrier(workers + 1, timeout=30)
    go = threading.Event()

    def batch(worker):
        local_headers = headers.copy()
        if host == "queen" and "--multi" in sys.argv:
            local_headers["Authorization"] = (
                "Bearer " + Path(f"/tmp/key-{worker % 8}").read_text()
            )
        target = "baseline" if "--baseline" in sys.argv else host
        if target == "baseline":
            local_headers["Host"] = "queen:8080"
        conn = http.client.HTTPConnection(target, 8080, timeout=15)
        results = []
        barrier.wait()
        go.wait()
        i = worker
        while (time.perf_counter() < deadline if duration else i < n):
            payload = (
                body
                if mode != "miss"
                else body.replace("Repeat", f"{stamp}-{i} Repeat")
            )
            i += workers
            start = time.perf_counter()
            conn.request("POST", "/v1/chat/completions", payload, local_headers)
            resp = conn.getresponse()
            first = None
            if resp.status != 200:
                raise RuntimeError((host, mode, resp.status, resp.read()[:350]))
            if (
                mode in ("hit", "miss")
                and resp.getheader("X-Gateway-Cache") != mode.upper()
            ):
                raise RuntimeError("unexpected cache result")
            if stream:
                content = ""
                done = False
                for line in resp:
                    if not line.startswith(b"data:"):
                        continue
                    event = line[5:].strip()
                    if event == b"[DONE]":
                        done = True
                        continue
                    for choice in json.loads(event)["choices"]:
                        content += choice["delta"].get("content") or ""
                        if first is None and content:
                            first = (time.perf_counter() - start) * 1000
                if not done:
                    raise RuntimeError("missing DONE")
            else:
                content = json.loads(resp.read())["choices"][0]["message"]["content"]
            if content != TEXT:
                raise RuntimeError("content mismatch")
            results.append(((time.perf_counter() - start) * 1000, first))
        conn.close()
        return results

    stamp = time.time_ns()
    before = api("mock", "/count")
    with concurrent.futures.ThreadPoolExecutor(workers) as pool:
        futures = [pool.submit(batch, i) for i in range(workers)]
        barrier.wait()
        start = time.perf_counter()
        deadline = start + duration
        go.set()
        rows = [row for future in futures for row in future.result()]
        elapsed = time.perf_counter() - start
    if duration:
        n = len(rows)
    upstream = api("mock", "/count") - before
    if upstream != (0 if mode == "hit" else n):
        raise RuntimeError(f"unexpected upstream calls: {upstream}")
    latencies = sorted(x[0] for x in rows)
    out = dict(
        host=host,
        mode=mode,
        concurrency=workers,
        requests=n,
        upstream=upstream,
        seconds=elapsed,
        rps=n / elapsed,
        mean_ms=math.fsum(latencies) / n,
    )
    for p in (50, 95, 99):
        out[f"p{p}_ms"] = latencies[math.ceil(n * p / 100) - 1]
    if stream:
        out["first_p95_ms"] = sorted(x[1] for x in rows)[math.ceil(n * 0.95) - 1]
    print(json.dumps(out), flush=True)


if __name__ == "__main__":
    if sys.argv[1:] == ["mock"]:
        http.server.ThreadingHTTPServer.request_queue_size = 128
        http.server.ThreadingHTTPServer(("", 8080), Mock).serve_forever()
    elif sys.argv[1] == "init":
        for i in range(8 if "--multi" in sys.argv else 1):
            key = api(
                "queen",
                "/admin/api/keys",
                dict(
                    name=f"bench-{i}",
                    allowed_models=[MODEL],
                    rpm=100000,
                    concurrency=64,
                    monthly_budget_microusd=0,
                ),
            )
            with open(
                f"/tmp/key-{i}" if "--multi" in sys.argv else "/tmp/key", "w"
            ) as f:
                f.write(key["token"])
    else:
        run(sys.argv[1], sys.argv[2], int(sys.argv[3]), int(sys.argv[4]), int(sys.argv[5]) if "--duration" in sys.argv else 0)
