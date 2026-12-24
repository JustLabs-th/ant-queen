"""Run from ant-queen: python bench/gateway/run.py [--smoke]."""

import base64
import json
import os
from pathlib import Path
import secrets
import subprocess
import sys
import time

ROOT = Path(__file__).resolve().parent
NET = "aq-" + secrets.token_hex(5)
BF = "maximhq/bifrost:v2.3.2"
names = {}
smoke = "--smoke" in sys.argv


def docker(*args):
    return subprocess.check_output(
        ["docker", *args], text=True, encoding="utf-8", errors="replace", timeout=180
    ).strip()


def launch(alias, image, *cmd, flags=()):
    name = NET + "-" + alias
    cid = docker(
        "run",
        "-d",
        "--name",
        name,
        "--network",
        NET,
        "--network-alias",
        alias,
        "--cpus=2",
        "--memory=1g",
        *flags,
        image,
        *cmd,
    )
    names[alias] = cid


def execute(alias, *args):
    return docker("exec", names[alias], *args)


def sample(host):
    # PID 1 in both images is the gateway binary. Linux procfs USER_HZ=100.
    stat = execute(host, "cat", "/proc/1/stat").split(") ", 1)[1].split()
    return (int(stat[11]) + int(stat[12])) * 10, int(stat[21]) / 256


def traffic(host, mode, workers, n, seconds=0, baseline=False):
    return json.loads(
        execute(
            "load",
            "python",
            "/traffic.py",
            host,
            mode,
            str(workers),
            str(n),
            *(["--baseline"] if baseline else []),
            *([str(seconds), "--duration"] if seconds else []),
            *(["--multi"] if multi else []),
        )
    )


phases = [p for p in ("phase2", "phase3", "phase4") if "--" + p in sys.argv]
if len(phases) > 1:
    raise SystemExit("Choose a single benchmark phase")
phase = phases[0] if phases else ""
if "--datasync" in sys.argv:
    result_file = "results-datasync.jsonl"
else:
    result_file = f"results-{phase}.jsonl" if phase else "results.jsonl"
multi = "--multi" in sys.argv
if "--datasync" in sys.argv and "--phase3" not in sys.argv:
    raise SystemExit("--datasync requires --phase3 to keep baseline results separate")
phase5 = "--phase5" in sys.argv
diagnostic = "--explicit-commit" in sys.argv
duration = int(sys.argv[sys.argv.index("--seconds") + 1]) if "--seconds" in sys.argv else 0
if "--seconds" in sys.argv and not 1 <= duration <= 600:
    raise SystemExit("--seconds must be in 1..600 per mode")
if (duration or diagnostic) and not phase5:
    raise SystemExit("--seconds and --explicit-commit require --phase5")
if phase5 and (phase or multi or smoke):
    raise SystemExit("--phase5 runs single-key trials separately")
compare = "--compare-queue" in sys.argv
if compare and (phase or phase5 or smoke or not (ROOT / "gateway.baseline").is_file()):
    raise SystemExit("Use --compare-queue [--multi] after building gateway.baseline")
# The old build ignores the option, so one configuration serves both sides of the comparison.
deferred = "--deferred" in sys.argv
clients = int(sys.argv[sys.argv.index("--clients") + 1]) if "--clients" in sys.argv else 8
if (deferred or clients != 8) and not compare:
    raise SystemExit("--deferred and --clients require --compare-queue")
if clients not in (8, 32, 64):
    raise SystemExit("--clients must be 8, 32 or 64")
profile = "--profile" in sys.argv or multi or phase5 or compare


def prepare():
    cfg = dict(
        listen="0.0.0.0:8080",
        public_url="http://queen:8080",
        database_url="postgres://postgres@pg:5432/postgres?sslmode=disable",
        redis_url="redis://redis:6379",
        encryption_key=base64.b64encode(secrets.token_bytes(32)).decode(),
        auth=dict(mode="disabled", insecure_allow_remote=True),
        providers=dict(
            openai=dict(type="openai", base_url="http://mock:8080/v1", api_key="dummy")
        ),
        models={
            "gpt-4o-mini": dict(
                provider="openai",
                model="gpt-4o-mini",
                max_input_tokens=8192,
                max_output_tokens=1024,
                input_usd_per_million=1,
                output_usd_per_million=2,
                cache_ttl_seconds=60,
            )
        },
        capture=dict(
            storage="filesystem",
            directory="/tmp/archive",
            retention_days=1,
            archive_after="1h",
        ),
        experimental_deferred_settlement=deferred,
    )
    vk = "sk-bf-" + secrets.token_hex(24)
    (ROOT / "vk").write_text(vk)
    bf = dict(
        governance=dict(
            virtual_keys=[
                dict(
                    id="bench",
                    name="bench",
                    value=vk,
                    is_active=True,
                    provider_configs=[
                        dict(
                            provider="openai",
                            weight=1,
                            allow_all_keys=True,
                            allowed_models=["gpt-4o-mini"],
                        )
                    ],
                )
            ]
        ),
        providers=dict(
            openai=dict(
                keys=[
                    dict(
                        id="local",
                        name="local",
                        enabled=True,
                        value="dummy",
                        models=["gpt-4o-mini"],
                        weight=1,
                    )
                ],
                network_config=dict(
                    allow_private_network=True,
                    base_url="http://mock:8080",
                    max_retries=0,
                ),
            )
        ),
    )
    (ROOT / "queen.json").write_text(json.dumps(cfg))
    (ROOT / "bf.json").write_text(json.dumps(bf))
    src = ("-v", f"{ROOT}/traffic.py:/traffic.py:ro")
    mount = ("-v", f"{ROOT}:/bench:ro")
    pg_args = ("postgres", "-c", "wal_sync_method=open_datasync") if "--datasync" in sys.argv else ()
    launch("pg", "postgres:17-alpine", *pg_args, flags=("-e", "POSTGRES_HOST_AUTH_METHOD=trust"))
    launch("redis", "redis:7-alpine")
    launch("mock", "python:3.12-alpine", "python", "/traffic.py", "mock", flags=src)
    launch(
        "load",
        "python:3.12-alpine",
        "sleep",
        "3600",
        flags=(*src, "-v", f"{ROOT}/vk:/tmp/bf-key:ro"),
    )
    if not profile:
        launch(
            "bf",
            BF,
            flags=(
                "-v",
                f"{ROOT}/bf.json:/app/data/config.json:ro",
                "-e",
                "LOG_LEVEL=info",
            ),
        )
        # Bifrost needs its public price list on first boot. No inference is
        # sent until this temporary outbound network has been detached.
        docker("network", "connect", "bridge", names["bf"])
    for _ in range(60):
        if (
            subprocess.run(
                [
                    "docker",
                    "exec",
                    names["pg"],
                    "pg_isready",
                    "-h",
                    "127.0.0.1",
                    "-U",
                    "postgres",
                ],
                stdout=subprocess.DEVNULL,
            ).returncode
            == 0
        ):
            break
        time.sleep(0.25)
    docker(
        "run",
        "--rm",
        "--network",
        NET,
        *mount,
        "alpine:latest",
        "/bench/migrate",
        "-config",
        "/bench/queen.json",
    )
    launch(
        "queen",
        "alpine:latest",
        "/bench/gateway",
        "-config",
        "/bench/queen.json",
        flags=(*mount, *(["-e", "ANT_BENCH_EXPLICIT_COMMIT=1"] if diagnostic else [])),
    )
    if compare:
        launch("baseline", "alpine:latest", "/bench/gateway.baseline",
               "-config", "/bench/queen.json", flags=mount)
    if not profile:
        for _ in range(55):
            state = docker("inspect", "--format", "{{.State.Status}}", names["bf"])
            if state != "running":
                raise RuntimeError(state)
            probe = execute("bf", "sh", "-c", "grep -i ':1F90 ' /proc/net/tcp* || true")
            if probe:
                break
            time.sleep(0.5)
        else:
            raise RuntimeError("bf readiness timeout")
        docker("network", "disconnect", "bridge", names["bf"])
    for host in ("queen", "baseline") if compare else ("queen",):
        for _ in range(30):
            if execute(host, "sh", "-c", "grep -i ':1F90 ' /proc/net/tcp* || true"):
                break
            time.sleep(0.25)
        else:
            raise RuntimeError(f"{host} readiness timeout")
    execute("load", "python", "/traffic.py", "init", *(["--multi"] if multi else []))


def stages():
    code = """
import http.client
conn=http.client.HTTPConnection("queen",8080,timeout=10)
conn.request("GET","/metrics")
r=conn.getresponse()
assert r.status==200, r.status
for line in r.read().decode().splitlines():
    if line.startswith("gateway_inference_stage_seconds_sum"):
        print(line)
"""
    raw = execute("load", "python", "-c", code)
    assert raw
    return {s.split('"')[1]: float(s.split()[-1]) for s in raw.splitlines()}


def billing(host="queen"):
    raw = execute("load", "python", "-c", """
import urllib.request
req = urllib.request.Request("http://TARGET:8080/metrics", headers={"Host":"queen:8080"})
with urllib.request.urlopen(req, timeout=10) as r:
    for line in r.read().decode().splitlines():
        if line.startswith("gateway_billing_") and ("_sum" in line or "_count" in line):
            print(line)
""".replace("TARGET", host))
    return {line.split()[0]: float(line.split()[1]) for line in raw.splitlines()}


def averages(before, after):
    values = {}
    for key, value in after.items():
        if "_sum" not in key:
            continue
        count_key = key.replace("_sum", "_count")
        count = after[count_key] - before.get(count_key, 0)
        if count:
            total = value - before.get(key, 0)
            if "batch_size" in key:
                values["batch_size"] = total / count
                values["transactions"] = int(count)
            else:
                values[key.split('"')[1] + "_ms"] = 1000 * total / count
    return values


def reconcile(expected):
    # The isolated database contains exactly the warmups and measured calls.
    # Check each key independently, including the 12 + 32*2 mock charge.
    query = """
    WITH actual AS (
      SELECT k.id, count(r.id) AS n,
        count(*) FILTER (WHERE r.state='completed' AND r.usage_status='reported'
          AND r.cost_microusd=76 AND l.cost_microusd=76 AND l.status='reported'
          AND b.settled_at IS NOT NULL AND b.key_id=k.id) AS valid
      FROM api_keys k LEFT JOIN requests r ON r.key_id=k.id
      LEFT JOIN usage_ledger l ON l.request_id=r.id
      LEFT JOIN budget_reservations b ON b.request_id=r.id GROUP BY k.id
    )
    SELECT n,valid,COALESCE(sum(reserved_microusd),0),COALESCE(sum(spent_microusd),0)
    FROM actual LEFT JOIN budget_periods ON key_id=id GROUP BY id,n,valid
    """
    # Deferred settlement follows the last answer; one that never catches up is an error below.
    pending = "SELECT count(*) FROM budget_reservations WHERE settled_at IS NULL"
    for _ in range(50):
        if execute("pg", "psql", "-U", "postgres", "-At", "-c", pending) == "0":
            break
        time.sleep(0.1)
    raw = execute("pg", "psql", "-U", "postgres", "-At", "-c", query)
    rows = [list(map(int, line.split("|"))) for line in raw.splitlines()]
    keys = 8 if multi else 1
    n = expected // keys
    if rows != [[n, n, 0, n * 76]] * keys:
        raise RuntimeError(f"ledger mismatch at {expected}: {rows}")
    return dict(keys=keys, checked_per_key=n, spent_per_key=n * 76, reserved=0)


def compare_queue():
    import hashlib
    paths = {"baseline": "gateway.baseline", "queen": "gateway"}
    hashes = {h: hashlib.sha256((ROOT / p).read_bytes()).hexdigest() for h, p in paths.items()}
    kind = "settle" if deferred else "queue"
    size = "" if clients == 8 and not deferred else f"{clients}clients-"
    path = ROOT / f"{kind}-{8 if multi else 1}keys-{size}{NET}.jsonl"
    warm, n = 8 * clients, 50 * clients
    print(path.name, flush=True)
    expected = 0
    with path.open("x") as out:
        for mode in ("chat", "stream"):
            for host in paths:
                traffic("queen", mode, clients, warm, baseline=host=="baseline")
                expected += warm
                reconcile(expected)
            for rep in range(4):
                for host in (list(paths) if rep % 2 == 0 else list(reversed(paths))):
                    before = billing(host)
                    cpu, _ = sample(host)
                    result = traffic("queen", mode, clients, n, baseline=host=="baseline")
                    end, _ = sample(host)
                    stats = averages(before, billing(host))
                    expected += result["requests"]
                    audit = reconcile(expected)
                    result.update(round=rep+1, variant=host, sha256=hashes[host],
                                  cpu_ms_per_request=(end-cpu)/n,
                                  billing=stats, ledger=audit)
                    print(json.dumps(result), file=out, flush=True)
                    print(mode, rep+1, host, round(result["rps"]), round(stats["queue_ms"],4), flush=True)


def phase5_trials():
    path = ROOT / f"phase5-{time.strftime('%Y%m%d-%H%M%S')}-{NET}.jsonl"
    print(path.name, flush=True)
    expected = 0
    with path.open("x") as out:
        for host in ("mock", "queen"):
            for mode in ("chat", "stream"):
                traffic(host, mode, 8, 64)
                if host == "queen":
                    expected += 64
                    reconcile(expected)
                for rep in range(1 if duration else 3):
                    stage_start = stages() if host == "queen" else {}
                    before = billing() if host == "queen" else {}
                    cpu, _ = sample(host)
                    result = traffic(host, mode, 8, 400, duration)
                    end, rss = sample(host)
                    stats = averages(before, billing()) if host == "queen" else {}
                    if host == "queen" and not {"queue_ms", "batch_size", "acquire_ms",
                            "commit_ms" if diagnostic else "sql_commit_ms"} <= stats.keys():
                        raise RuntimeError(f"missing billing metrics {stats}")
                    if host == "queen":
                        n = result["requests"]
                        expected += n
                        result["stage_ms"] = {
                            key: 1000 * (total - stage_start.get(key, 0)) / n
                            for key, total in stages().items()
                        }
                        result["ledger"] = reconcile(expected)
                    result.update(round=rep+1, duration_target=duration, key_rpm=100000 if host=="queen" else None,
                                  explicit_commit=diagnostic, billing=stats,
                                  cpu_ms_per_request=(end-cpu)/result["requests"], rss_mib=rss)
                    print(json.dumps(result), file=out, flush=True)
                    print(host, mode, rep+1, round(result["rps"]), flush=True)


def profile_stages():
    for mode in ("chat", "stream"):
        traffic("queen", mode, 4, 16)
    with (ROOT / "stages.partial").open("w") as out:
        for rep in range(3):
            for mode in ("chat", "stream"):
                for workers in ((8,) if multi or phase in ("phase3", "phase4") else (1, 8)):
                    n = 128 if workers == 1 else 400
                    before = stages()
                    cpu, _ = sample("queen")
                    result = traffic("queen", mode, workers, n)
                    end, rss = sample("queen")
                    after = stages()
                    result.update(
                        round=rep + 1,
                        cpu_ms_per_request=(end - cpu) / n,
                        rss_mib=rss,
                        stage_ms={
                            k: 1000 * (v - before.get(k, 0)) / n
                            for k, v in after.items()
                        },
                    )
                    print(json.dumps(result), file=out, flush=True)
                    print(rep, mode, workers, round(result["rps"]), flush=True)
    name = "multi" if multi else "single"
    if "--datasync" in sys.argv:
        name += "-datasync"
    target = "multi-before.jsonl" if multi else "stages.jsonl"
    if phase in ("phase3", "phase4"):
        target = f"{name}-{phase}.jsonl"
    (ROOT / "stages.partial").replace(ROOT / target)


def measure():
    for h in ("queen", "bf"):
        for m in ("chat", "stream"):
            print("warm", traffic(h, m, 2, 6), flush=True)
    traffic("queen", "miss", 1, 1)
    traffic("queen", "prime", 1, 1)
    traffic("queen", "hit", 1, 1)
    if smoke:
        return
    pending = ROOT / "results.partial"
    with pending.open("w") as out:
        for rep in range(3):
            for mode, workers in (
                ("chat", 1),
                ("chat", 8),
                ("stream", 1),
                ("stream", 8),
                ("miss", 8),
                ("hit", 8),
            ):
                hosts = ["queen", "bf"] if mode in ("chat", "stream") else ["queen"]
                for host in hosts[:: 1 if rep % 2 == 0 else -1]:
                    if mode == "hit":
                        # Re-prime a fresh prompt per round to avoid TTL expiry on slower machines.
                        execute("load", "sh", "-c", f"echo {rep} > /tmp/round")
                        traffic("queen", "prime", 1, 1)
                    cpu, _ = sample(host)
                    result = traffic(host, mode, workers, 128 if workers == 1 else 400)
                    end, rss = sample(host)
                    result.update(
                        round=rep + 1,
                        cpu_ms_per_request=(end - cpu) / result["requests"],
                        rss_mib=rss,
                    )
                    print(json.dumps(result), file=out, flush=True)
                    print(
                        rep + 1, host, mode, workers, round(result["rps"]), flush=True
                    )

    pending.replace(ROOT / result_file)


if __name__ == "__main__":
    if "--reuse-build" not in sys.argv:
        subprocess.run(
            ["go", "build", "-o", str(ROOT) + os.sep, "./cmd/gateway", "./cmd/migrate"],
            env=dict(os.environ, GOOS="linux", GOARCH="amd64", CGO_ENABLED="0"),
            check=True,
            cwd=ROOT.parents[1],
        )
    docker("network", "create", "--internal", NET)
    try:
        prepare()
        if compare:
            compare_queue()
        elif phase5:
            phase5_trials()
        elif profile:
            profile_stages()
        else:
            measure()
    except Exception:
        for alias in ("queen", "bf"):
            if alias in names:
                print(ascii(docker("logs", "--tail", "5", names[alias])[-1200:]))
        raise
    finally:
        if names:
            docker("rm", "-f", "-v", *names.values())
        docker("network", "rm", NET)
        for file in ("queen.json", "bf.json", "vk"):
            (ROOT / file).unlink(missing_ok=True)
