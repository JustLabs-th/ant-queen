# Infrastructure monitoring and model replicas (P0–P2, opt-in)

P0 provides read-only GPU fleet monitoring independent of Queen's inference path. P1 adds optional model discovery, replica routing, and controlled deployment lifecycle. This is the first native implementation inspired by [SparkMan](https://github.com/umzcio/SparkMan) (Apache-2.0); it does not include SparkMan's code or assets. No database migration, change to existing providers, reboot, sudo, or automatic benchmark is introduced. A provider must be explicitly configured to use an optional replica pool.

## Components

- `cmd/infrastructure`: optional standalone Go process, Linux SSH collection, per-node snapshots in memory.
- `internal/infrastructure`: GB10 unified memory versus discrete NVIDIA VRAM, CPU utilization from two /proc/stat readings, RAM, GPU utilization/temperature/power, optional engine health and metrics.
- Queen serves `GET /admin/api/infrastructure/nodes` only behind the existing Admin/Owner authorization. Browser never accesses the collector directly.
- The Admin console includes an Infrastructure page; P0 monitoring remains read-only. If the collector is not configured the page displays a disabled state. The existing gateway continues to serve inference independently.

## Admin menu

Admin → Infrastructure has nine pages in three groups. Pages that used to be separate now sit together on one page, each as its own panel:

| Group | Page | Contains |
|---|---|---|
| Essentials | Guided setup | The setup wizard |
| Essentials | Machines & engines | One row per machine: memory, services, traffic and the next step, with search and filters kept in the URL. A machine opens on its own page (`?section=nodes&node=<id>`) with Services, GPUs & memory, Activity and Settings (Edit and Remove) |
| Essentials | History & alerts | Hardware history, alerts, speed test |
| Review and plan | Production readiness | Readiness checks |
| Review and plan | Model management | Aliases, metadata and registered models |
| Managed pools | Replicas & routing | Model replicas, routing policy |
| Managed pools | Deploy a model | Placement planner, model activation, canary rollout |
| Managed pools | Scaling & capacity | Autoscaling, warm standby, workload scheduling, capacity benchmarks |
| Managed pools | Operations & maintenance | Operations, maintenance, cluster topology, configuration |

Older links such as `?view=infrastructure&section=engines` still work: they open the page that now holds that panel. The old-to-new map is `mergedSections` in `web/src/components/infrastructure.tsx`.

## What Queen may do on a machine

`GET /admin/api/infrastructure/capabilities` answers this for every monitored machine, and `GET /admin/api/infrastructure/nodes/{id}/capabilities` for one. Admin and Owner can read them; they change nothing. The Machines pages offer an action only when the answer allows it.

| Mode | Meaning |
|---|---|
| `monitor` | Queen can read the machine. No approved service is assigned to it. Every machine added in the console starts here |
| `external` | Queen can call an engine there, but did not start it and cannot stop it |
| `managed` | The operator configured a start or stop script for at least one service on it |

Each action (`start`, `stop`, `restart`, `drain`, `resume`) has `allowed`, and when refused a `reason`, a `message` and a `next` step. Lifecycle refusals come from the same check that `POST /replicas/{id}/{action}` enforces (`transitionBlock` in `action_guard.go`), which activation and maintenance also go through. It refuses start, stop and restart when the machine's last SSH reading is missing, failed or older than 45 seconds; drain and resume still work, because they send no command to the machine. The answer is stricter than the route in one case: it refuses stop and restart when the last metrics do not show an idle engine, while the route checks the live engine just before it stops anything.

`checks` lists each prerequisite with its own result. `model_files` is always `not_checked`: use the script in [deploy/infrastructure/pilot](../deploy/infrastructure/pilot/README.md) on the machine. Queen does not verify which GPU a service uses, and the console says so.

A machine that cannot be read keeps its last working reading in `last`, beside the failed one, so the console can show it with its age. History and placement do not use it.

## Commands sent to a machine

A start, stop or restart is an **operation**. The controller writes it down before it sends anything, sends its command at most once and never repeats it by itself. **Operations → Service commands** follows each one, also after leaving the page. `GET /admin/api/infrastructure/operations` lists them and `GET /admin/api/infrastructure/operations/{id}` returns one.

| State | Meaning |
|---|---|
| `accepted`, `checking`, `stopping`, `starting` | Before and during the command. Checks come first, and a refusal says that nothing was sent |
| `waiting_for_engine` | The start command ended. That does not mean the model is loaded |
| `verifying_placement` | The engine answers. The machine is asked about the model revision and GPUs |
| `succeeded`, `failed` | Settled. A failed start is left as it is; Queen does not stop it |
| `unknown` | No answer came after the command was sent, or the controller restarted meanwhile |
| `closed` | An owner looked at the machine and settled an unknown operation |

While an operation is `unknown`, Queen refuses start, stop, restart and resume for that service. It reads the machine instead, and settles the operation when two readings in a row agree. If they cannot settle it, an owner checks the machine and chooses **I checked the machine**. Neither choice sends a command.

The console adds a `key` to `POST /replicas/{id}/{action}`. The same key from the same person returns the same operation, so a second click or a retry after a lost answer does not start twice. Draining the last replica that can serve a model is refused unless the request has `accept_downtime`. The same holds for rolling back an activated replica in the activation wizard.

Before a start, the console shows the machine, model revision, GPUs and neighbouring services. Before a drain, stop or restart it shows the requests in progress, the replicas ready to take over, and the providers, aliases, policies and keys linked to the pool (`GET /admin/api/impact?kind=pool&name={pool}`). When something goes wrong, follow [Recovering a managed model service](infrastructure-recovery.md).

### From a request to the machine

The pool transport answers with `X-Queen-Replica`, `X-Queen-Node`, `X-Queen-Operation` and `X-Queen-Devices`. The gateway stores them with the attempt (`request_attempts.served_by`) and shows them in **Requests → Attempts**; it does not pass them to its callers. It believes them only from a provider that points at a pool of its own controller. The operation is left out when Queen cannot tell that its command started the running process, and the GPUs are left out unless a recent report proved the placement. Update the controller before the gateway: an older one sends none of this.

### Supervised profiles

A replica or deployment profile with a `status_script` is supervised: Queen checks its service on the machine, not only its endpoint.

| Field | Use |
|---|---|
| `operation_journal_path` | Top level. Private file for operations, in a directory with mode 0700. Without it they are kept in memory only |
| `status_script` | Path on the machine that prints a report. Needs both scripts, `devices` and the journal |
| `devices` | The UUIDs of every GPU the service must use, never indexes |
| `model_revision` | Optional. Must equal the `revision` in the report |
| `command_timeout_seconds` | For each script, default 90 |
| `load_timeout_seconds` | From the end of the start command to an answering engine, default 600 |

For a supervised profile:

- Start is refused while another process, or another profile's service, uses one of its GPUs. That work is not stopped. This also means that two profiles cannot share a GPU.
- A service that already runs is checked, not started again.
- Resume and activation need a report from the last 45 seconds with the approved revision and exactly the approved GPUs.
- Stop succeeds only when the unit is inactive and none of its processes is left.

The report is one `name=value` per line: `unit`, `state`, `pid`, and optionally `revision`, `gpu` and `other_gpu` (repeated, by UUID). Anything else makes it invalid. `deploy/infrastructure/pilot/queen-model-ctl` prints it for systemd units.

A profile without `status_script` keeps working as before, and the console says that its placement is unverified. An older static replica still takes requests as soon as its start script ends.

Validate a configuration without contacting anything: `go run ./cmd/infrastructure -check -config /path/to/infra.json`.

## Run locally (Linux management host)

1. Configure a dedicated unprivileged SSH account on each Linux GPU node, with a dedicated key and verified host keys. The collector does not accept host keys automatically and does not use sudo. Restrict the account to read-only monitoring commands using your site's SSH policy. Ensure `ssh` is installed on the collector host and `nvidia-smi` is available on the nodes.
2. Copy `configs/infrastructure.example.json` to an operator-owned file outside the repo. Replace documentation IPs with real hosts; `kind: gb10` for DGX Spark, `kind: nvidia` for a discrete RTX GPU. Set `ssh_port` when sshd does not listen on 22; monitoring and start or stop scripts use the same port, account and `known_hosts` file. For another port, `known_hosts` needs the `[host]:port` form that `ssh-keyscan -p` prints. Only that file is used: keys in the system-wide `/etc/ssh/ssh_known_hosts` are ignored. `engine_url` is optional and must be the server origin (no /v1 suffix). Set optional node `api_key_env` for authenticated probes; keep engine endpoints inaccessible to untrusted clients.
3. Set the same securely generated secret of at least 32 characters in the environment of both processes: `QUEEN_INFRASTRUCTURE_TOKEN`. Do not commit it. Example generation: `openssl rand -hex 32`.
4. From the repo, run `go run ./cmd/infrastructure -config /path/to/infra.json`. The listener defaults to loopback port 4190.
5. Start Queen with `QUEEN_INFRASTRUCTURE_URL=http://127.0.0.1:4190` and the shared token in its environment. If Queen is containerized, use a separately reachable internal TLS endpoint or deploy the collector within a trusted private container network; localhost inside a container is not the host. Configure both process environments explicitly. For the development Compose stack, set the two variables in the operator environment or .env and add `-f deploy/compose.infrastructure.yaml` after `-f deploy/compose.yaml` in the existing Compose command. The override only passes environment variables to the gateway; it does not start the collector, expose ports, or change the default stack.
6. Open Admin > Infrastructure. Viewing a node is read-only. Missing GPU metrics are rendered as unavailable rather than zero.

Only expose the collector to Queen. Use TLS (e.g. a trusted internal reverse proxy) across hosts because the service token is otherwise unencrypted. Rotate the token independently from inference keys, and use OIDC for Queen when others can reach the console. The collector does not use Queen's database, API keys, or Codex workers.

## Limits

- Works with Linux hosts over SSH; Windows RTX hosts require a future platform adapter. No live machine or hardware compatibility test is implied.
- Unified memory uses system MemTotal / MemAvailable rather than adding GPU VRAM. Unsupported GPU fields may be null.
- Poll loops run independently approximately every five seconds after the prior sample finishes, with per-node timeouts and a maximum of eight concurrent collections. Old snapshots are marked stale after 45 seconds (long delays can occur with many unreachable nodes). Data is not retained across restarts; no historical series yet.
- Prometheus metric names vary by engine and version; recognized running/waiting/total generated tokens and KV cache gauges are optional. Only simple metric samples are parsed.
- Historical telemetry, alerts, diagnostics, benchmark, automatic replica creation and maintenance features remain subsequent work. Queen's gateway shutdown drain is separate from the per-replica drain below.

## Verification

`go test ./internal/infrastructure ./internal/transport/http`, `go vet ./...`, and `go build ./cmd/...`. In web run `pnpm format:check && pnpm typecheck && pnpm build`. Then verify the disabled, pending, online, offline and degraded states against a test node. The default gateway workflow runs automated checks on pushes.

## P1: managed model replicas

P1 is optional. The existing Queen gateway, provider API, model aliases, keys, policy, quotas, budget, capture, retry behavior, and Responses API stay in place. A pool is an internal OpenAI-compatible transport, not a second public gateway. It does not own the model catalog or authorize end users. Operators must explicitly point a Queen provider at it, as with any other OpenAI-compatible provider.

### Configure a pool

1. Use `configs/infrastructure.replicas.example.json` as an example (the original P0 config still works). Each replica belongs to a pool and a configured Linux node, with an engine origin (defaults to that node's `engine_url`). Each independent engine origin must be unique, including in reality: don't use two aliases for one engine. Multiple instances on one node can use distinct explicit replica `engine_url` values. Use the same model ID on every replica intended for the same Queen model alias. The engines must be compatible in model version, tokenizer, context, tool support and other settings; matching ID alone does not establish equivalence.
2. Set `QUEEN_INFRASTRUCTURE_TOKEN` as in P0 and a **different** `QUEEN_INFRASTRUCTURE_ROUTING_TOKEN` (at least 32 characters, e.g. another `openssl rand -hex 32`) on the collector. Set per-engine credential environment variables named by `api_key_env` if required. Omit the field for a private unauthenticated engine. These keys never reach the browser or Queen provider catalog.
3. Start the collector. On each restart all replicas are **drained** by default (fail closed). Admins and Owners see model discovery from `GET /health` and `GET /v1/models` with exact model IDs. An Owner must Resume an existing healthy engine, or Start it if a lifecycle script is configured. Do not expose its private listener to end users.
4. For a pool named `coding`, add a Queen OpenAI provider in the existing Owner UI or operator YAML. Example:
   ```yaml
   providers:
     coding-fleet:
       type: openai
       base_url: http://127.0.0.1:4190/pools/coding/v1
       api_key: ${QUEEN_INFRASTRUCTURE_ROUTING_TOKEN}
   ```
   Use an actual reachable internal origin (and TLS when crossing hosts). If your YAML loading mechanism does not expand the example variable, provide the secret through the existing encrypted Owner UI or your operator config templating; never commit the literal secret. Create a Queen Model alias referring to `coding-fleet` and the exact discovered upstream model ID, with limits/pricing per your policy. Do not change existing production aliases until verified. The provider key is the **routing** token, not the management token or an engine key.
5. Existing clients continue calling Queen, e.g. `/v1/chat/completions` and `/v1/responses`. The controller receives only the internal provider request. Requests select the ready active replica advertising the requested model with the fewest in-flight requests, rotating equal-load ties. Transport forwards the request unchanged to the fixed engine `/v1/chat/completions`, with the engine's credential only. When all matching replicas are unavailable, the pool returns 503 rather than silently falling back to another model. Health expires after 20 seconds; connection errors and 502/503/504 mark a replica unready until a fresh probe. An uncertain transport failure returns 500 to avoid triggering Queen's retryable-status policy. No additional inference retries in the controller.

### Operator-owned lifecycle

Start and stop are disabled unless that replica declares `start_script` and/or `stop_script`. These must be absolute executable paths on the configured node, installed separately by the operator. They are not supplied by SparkMan and are not shipped as universal Docker commands: engine image, GPU device, bind port, model cache, parallelism, credentials and service manager vary by site. Use fixed, audited, idempotent scripts that start/stop **only that replica's** existing service/container; they must return nonzero on failure, and start must return only after the start operation succeeds (readiness is probed separately). Configure the dedicated SSH account with least privilege, strict verified host keys and SSH restrictions for the telemetry and exact lifecycle commands. No browser-supplied shell command, model path, arbitrary host, or sudo is accepted. Do not use a blanket privileged Docker group if avoidable.

- **Resume**: makes a drained replica eligible only once discovery says it is ready.
- **Drain**: atomically removes the replica from new admissions; existing requests, including SSE streams, continue. `draining` transitions to `drained` when all admissions finish.
- **Start**: Owner can start a drained/stopped replica; after script success it becomes active, but routes only after fresh discovery.
- **Stop**: Owner must first drain and reach zero in-flight. The controller additionally checks both engine-specific running and waiting request metrics twice before running the stop script. Missing, malformed, or busy metrics refuse the stop; no force-stop exists. A stopped replica must be started rather than resumed. A failed/refused operation leaves it drained with a safe error message. Scripts time out after 90 seconds; an SSH interruption may leave remote work running, so inspect the node before retrying.

Lifecycle actions are exposed only to Queen Owner (with existing CSRF protection and audit-before-action); Admin can view the list. Controller routes: management token for `GET /nodes`, `GET /replicas`, `POST /replicas/{id}/{drain|resume|start|stop}`; separate routing token for `POST /pools/{pool}/v1/chat/completions`. Neither service token is forwarded to engines. The Admin UI polls replicas and renders their states, readiness, discovered models, and in-flight counts.

### Operating constraints

- All Queen instances sharing a pool must point to **one** controller instance. The in-flight registry and admission lock are in memory, not distributed; do not run multiple controllers for the same engines. Reconfigure/resume after restart. For graceful shutdown, the controller stops accepting connections and waits up to 30 minutes for existing HTTP handlers. Route requests have a 30-minute maximum lifetime and 32 MiB input limit; Queen's configured limits still apply.
- Give the controller exclusive inference access to managed engines (network policy). Direct or other-controller traffic bypasses admission and can race the idle check; the controller cannot guarantee drain in that topology. If a stream cancels, the two engine idle checks help avoid stopping while its generation is still finishing.
- This is preconfigured replica orchestration, not a general arbitrary scheduler, container provisioning API, autoscaler, or multi-node tensor parallelism system. The example DGX Spark and RTX 5090 hosts are placeholders. P0 node monitoring and P1 replica discovery/stop support separate optional engine keys.
- Run the unit tests with `go test -race ./internal/infrastructure ./internal/transport/http`. Before production, verify streamed requests and round-robin/least-in-flight on a test pool, both healthy and unreachable nodes, authenticated discovery, successful and failed script execution, and the real engine's idle metrics. No live deployment is performed by the feature implementation.

## P1.1–P1.3: multi-engine contracts and capability registry

The protocol adapter remains Queen's existing `openai` provider implementation (request encoding, usage, streaming and Responses translation). No new gateway provider type is needed for these engines. The internal `engines.Adapter` interface implements health, discovery and normalized metrics; a fixed registry supplies engine-specific contracts. Lifecycle remains operator-owned SSH scripts and admission/drain remain in the Fleet controller, independent of engine. No new dependencies or database migration.

Specify `"engine": "tensorfold"` (or `"vllm"`, `"sglang"`, `"llama.cpp"`, `"openai"`) on a node or replica. Omitted engine defaults to vLLM for legacy configs; a replica inherits its node's engine unless overridden. Unknown identifiers are rejected. The optional `api_key_env` on a node authenticates its health/metrics; a replica inherits it only when using the node's origin implicitly. For a replica with an explicit origin, specify its own key environment variable if needed. Secrets never enter API/UI responses. The public provider remains type `openai`, not the engine identifier.

Every supported engine uses `GET /health`, `GET /v1/models` and `POST /v1/chat/completions` at its configured origin. The generic `openai` adapter expects those same endpoints but has no verified metrics contract; it can route and drain Queen admissions but **cannot stop an engine**. It is not a universal adapter for arbitrary native APIs. The registry is explicit, rather than guessing identity from HTTP headers or scrape contents.

| Engine | Running | Waiting | KV/cache ratio | Generated tokens |
| --- | --- | --- | --- | --- |
| vLLM | `vllm:num_requests_running` | `vllm:num_requests_waiting` | `vllm:kv_cache_usage_perc` | `vllm:generation_tokens_total` |
| TensorFold | `tensorfold:requests_running` | `tensorfold:requests_waiting` | `tensorfold:kv_cache_usage_ratio` | `tensorfold:generation_tokens_total` |
| SGLang | `sglang:num_running_reqs` | `sglang:num_queue_reqs` | `sglang:token_usage` (token pool utilization) | `sglang:generation_tokens_total` |
| llama.cpp | `llamacpp:requests_processing` | `llamacpp:requests_deferred` | `llamacpp:kv_cache_usage_ratio` (older versions, optional) | `llamacpp:tokens_predicted_total` |

Documentation contracts checked 2026-12-14: [vLLM metrics](https://docs.vllm.ai/en/latest/design/metrics/), [vLLM serving](https://docs.vllm.ai/en/latest/serving/openai_compatible_server/), [TensorFold API](https://github.com/ashhart/TensorFold/blob/main/docs/api.md), [SGLang production metrics](https://github.com/sgl-project/sgl-project.github.io/blob/main/markdown/references/production_metrics.md), [SGLang HTTP server](https://github.com/sgl-project/sglang/blob/main/python/sglang/srt/entrypoints/http_server.py), [llama.cpp server](https://github.com/ggml-org/llama.cpp/blob/master/tools/server/README.md). These are upstream reference contracts, not live engine compatibility tests.

Enable `--enable-metrics` for SGLang and `--metrics` for llama-server. Only direct standalone, non-disaggregated engine endpoints are supported for managed Stop, not multi-model routers, shared proxies, or prefill/decode-disaggregated topologies. llama.cpp discovery requires a single advertised model; its router's metrics require a model query, deliberately unsupported. TensorFold versions may omit metrics they cannot measure; a missing gauge is unknown, not zero. The vLLM swapped gauge and TensorFold active HTTP request gauge, if present, also must be zero. SGLang's waiting/running gauges are for a standalone scheduler. Use exclusive traffic and verify gauges capture all outstanding work on your exact build before configuring a stop script. No native engine shutdown endpoints or arbitrary runtime commands are used. Metrics with malformed values, timestamps, non-finite or negative values, fractional request counts or oversize bodies cannot authorize Stop. Stop always uses fresh double scrapes; displayed capabilities alone never authorize an action.

The controller's management-token-only `GET /engines` returns supported adapter descriptors, exposed through `GET /admin/api/infrastructure/engines` with existing Admin authorization. `GET /replicas` adds the selected engine, observed capabilities and normalized metric values without changing the existing fields. Health, discovery, scrape access, complete idle gauges, cache and token support are observations; missing values remain null. Stale replica observations clear capabilities and metrics. The Admin UI displays registry, selected engine, metrics and capability state. Owner-only lifecycle actions remain audited. A model ID match does not mean tool behavior, tokenizer, model weights, context window, or streaming usage reports are equivalent across engines. Verify equivalence before mixing them in production.

Tests use HTTP fixtures for the documented contracts (including authenticated probes, mixed-engine routing, strict idle checks, generic rejection and llama.cpp router rejection). Real GPU/engine validation is required separately; no live hardware or production deployment is implied.


## P2: history, alerts, and synthetic benchmark (opt-in)

Copy `configs/infrastructure.analytics.example.json` or add the optional `analytics` object to the operator's config. Existing configs without it remain unchanged.

- Historical metrics are sampled once per minute from existing authenticated controller snapshots. Per configured node/replica, retain a maximum of 1,440 points and 24 hours. Node points include CPU, memory used percent, peak GPU utilization and temperature, plus available engine gauges/counters. Replica points include its admission count, health/state and normalized engine metrics. Missing metrics are null (not zero); stale node/replica engine data is omitted. Generated tokens are cumulative engine-reported counters, not rates, and may reset after engine restart. The UI offers selectable per-resource time series.
- Optional `history_path` must be an absolute file path in a private writable directory created by the operator (e.g. `/var/lib/queen-infrastructure/history.json`). The controller writes a limited-size JSON snapshot via a temporary private file and atomic rename every minute; no database migration. Without a path, history is in memory only. On restart the configured series' valid recent points are loaded; invalid/unreadable configured history prevents startup instead of overwriting it. Write failures are surfaced in the dashboard; sampling continues in memory. Do not share the file between controllers or point it at other application data.
- Alerts are generated after two consecutive known bad samples: node offline/stale, GPU peak temperature >= `temperature_c` (default 85 C), active replica unready, replica KV ratio >= `kv_ratio` (default .90) or waiting requests >= `waiting_requests` (default 16). Known healthy readings resolve them; unknown metrics do not masquerade as recovery. Intentional non-active replica states resolve its load/readiness alerts. The dashboard displays active alerts and the last 128 resolutions in memory; no email/Slack notifications, automated remediation, or durable alert/benchmark history yet.

### Safe benchmark

Benchmark is disabled unless `analytics.benchmark` is true and an individual replica has `benchmark_model` set to an exact discovered model ID. Prefer a dedicated test replica/pool. An Owner can start it from the replica panel; Admin can view results. One benchmark runs per controller, with a one-minute minimum start interval, three sequential synthetic text requests, 64 requested output tokens each, 20-second per-request and 75-second overall deadlines, 1 MiB response bound, no retries and no caller-provided prompt/model/URL/parameters. The controller reserves an active ready replica only with zero existing admissions and observed idle gauges, excludes it from normal routing for the test, checks the engine's fresh idle metrics before each sample, and releases the admission on completion/failure. A Drain waits for the already admitted sample and prevents later samples. The existing exclusive standalone-engine topology requirements apply. Do not configure this on a pool where temporarily losing one replica is unacceptable. Generic engines without idle gauges cannot benchmark.

The benchmark calls the fixed OpenAI-compatible chat endpoint directly with the configured engine credential and a synthetic prompt; it is an audited operator test, not end-user traffic billed or journaled by Queen's provider quota/capture path. It asks for SSE and usage, records total latency, time to first visible output (reasoning-only chunks are not visible output), actual reported completion tokens and end-to-end output tokens/second. Unknown usage stays null. Failed or incomplete streams are not successful samples. Results are the last 32 runs in memory, not a production load test or peak throughput claim. No benchmark runs automatically. For production comparisons use the same model/settings/prompt and independent hardware validation.

### API and verification

Management token: `GET /analytics`, `GET /history/{kind}/{id}`, `POST /benchmarks/{id}`. Queen Admin API proxies only validated resource identifiers; Owner actions are audited and protected by existing CSRF/authentication. Routing credentials are not accepted. Existing /nodes, /replicas, /engines and public inference interfaces remain intact.

Tests cover bounded retention, persistence/reload, rule debounce and resolution, null metrics, management-only benchmark, capped workload and admission/drain. Validate on a real test engine before enabling benchmark in an operational pool. No live benchmarks or deployment are performed by this change.

## P3: cluster topology, capacity-aware routing and maintenance

Copy `configs/infrastructure.cluster.example.json` as an operator-owned example. All values are illustrative, not measured capacity for DGX Spark or RTX 5090. No config migration is required.

- Optional node `cluster` label groups physical nodes in the topology panel (default `default`). Pools continue to span labels; cluster labels are inventory, not tensor-parallel groups or placement constraints.
- Optional replica `weight` (1–100, default 1) normalizes in-flight load: choose the available matching replica with lowest in-flight/weight, rotating ties as before. This is concurrent load balancing, not a promise of proportional request distribution for sequential requests. `max_in_flight` (1–10,000, default 0/unlimited) limits concurrent admissions, including SSE until the response finishes. A saturated replica is skipped; if every matching replica is saturated/unavailable return the existing 503. Set limits after actual workload measurements. No retry behavior is changed.
- Optional `cluster_management` enables node maintenance. `min_ready_replicas` defaults to 1 (zero means default), maximum 64; it counts eligible matching replicas outside the target node, not distinct physical hosts. An Owner cordons a node atomically only when every currently active replica has fresh model discovery and adequate other-node capacity for every advertised model in its pool. Existing requests and an already-admitted benchmark sample are allowed to finish; new admissions, benchmarks, start and resume are blocked on the cordoned node. Pending lifecycle operations block cordon. A second cordon is idempotent. The redundancy check is at cordon time, not a guarantee against future failures or concurrent saturation. Individual replica drain retains its existing behavior.
- Wait for the node's local drain to finish. The UI reports a fresh idle observation for managed replicas only, and clears pre-drain observations until the next poll after final admission release. This is not an authorization to reboot/shut down a host: check independent engine metrics, direct/unmanaged workloads, services and maintenance requirements. For configured managed engine Stop use the existing two independent idle scrapes and operator script. Perform OS/driver updates, reboot and network changes outside Queen using existing change management; there is no automatic host update or arbitrary command facility.
- Uncordon is permitted after all admissions and lifecycle transitions complete; it deliberately leaves replicas drained or stopped. Check health, then explicitly Resume or Start the intended replicas. Restarting the controller clears cordons but all replicas start drained (fail closed); maintenance state is not durable. Do not resume until checking the node.
- Optional `cluster_management.diagnostics` enables fixed read-only Linux SSH inventory: kernel, NVIDIA driver, interface operational state/link speed (unknown when unsupported), and detected InfiniBand/RDMA device names. This is not an RDMA connectivity, bandwidth, NCCL, or distributed inference benchmark. No IP addresses, network modifications, privilege escalation or arbitrary user-provided commands. The host SSH restrictions must permit the updated fixed telemetry command, or leave diagnostics disabled.
- Management API: `GET /topology`, `POST /nodes/{id}/{cordon|uncordon}`. Queen Admin API proxies topology and Owner-only audited CSRF-protected actions. Routing credentials cannot access management endpoints. No new provider protocol, service, migrations or dependencies. Use one controller for a pool and exclusive engine access as before.

Tests cover weighted concurrent selection, caps, model and freshness checks, redundancy, maintenance while requests are held, fresh idle observations, explicit reactivation, management-token separation, config bounds and diagnostic parsing. Verify physical network/driver readings against each production node and exercise maintenance on a test pool before use.

## V4.1 — UI-managed compute nodes (opt-in)

Use `configs/infrastructure.nodes.example.json` or add these operator-owned settings to the existing infrastructure configuration:

```json
{
  "node_registry_path": "/var/lib/queen-infrastructure/nodes.json",
  "node_registry_cidrs": ["192.0.2.0/24"]
}
```

The example range is documentation-only; replace it with the dedicated GPU management subnet(s) or individual /32 (IPv4) or /128 (IPv6) targets. Create the registry directory owned by the controller's unprivileged service account with permissions **0700**; it must be on persistent local storage. The registry file is atomically replaced with mode 0600 and is never overwritten if loading fails. Use one controller and one registry file; back up the registry with the controller configuration. Existing JSON-defined nodes and replicas are unchanged and shown as config-owned/read-only. An enabled registry permits starting with an empty `nodes` list. Total static and UI nodes are capped at 64.

### Add a node

1. On the GPU host, configure the dedicated read-only SSH account with the public key corresponding to the controller-owned `ssh_key`. Install OpenSSH and NVIDIA drivers; `nvidia-smi` must work without sudo. The controller needs `ssh` and `ssh-keyscan`. Ensure SSH restrictions permit the fixed monitoring command (and diagnostics if enabled), not an arbitrary shell. Keep the controller SSH private key out of the gateway/UI. Use a separate narrowly authorized account/server configuration if lifecycle scripts are already in use; the dynamic registry never runs them.
2. Open Admin → Infrastructure → Compute nodes → Add node (Owner only). Set immutable node ID, literal canonical IP, SSH port, SSH username and cluster; choose Auto detect or an explicit hardware type. Only explicitly allowlisted unicast addresses are permitted. DNS names, link-local/loopback addresses, arbitrary engine URLs, private keys, and command fragments are not accepted in this workflow. Restrict network egress in addition to the application allowlist.
3. Discover the Ed25519 SSH host fingerprint. **This candidate is not trusted until verified**. On the intended machine's console or through an independently trusted channel, run `ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub -E sha256`. Paste the matching SHA256 fingerprint into the confirmation field. Do not copy an unverified candidate as confirmation. A changed key requires explicit independent verification; no automatic trust-on-first-use.
4. Test connection. The controller rescans, compares the fingerprint, and uses an isolated pinned known-hosts file with strict host key checking. It reads fixed CPU, memory and NVIDIA GPU data and identifies GB10 vs discrete GPU from the detected GPU model names (mixed unified/discrete GPU hosts and hosts without NVIDIA GPUs are not supported). No inference, package installs, sudo, agent forwarding, or lifecycle commands are run. Authentication, network and telemetry errors are sanitized and displayed.
5. Save node. The controller repeats the verification and persists the record before publishing it; polling starts automatically without a restart. The wizard does not pass credentials, private keys, environment variable names or shell commands. Edits and deletes require the current revision to prevent stale browser writes. Deleting removes monitoring only, never stops engines or removes software. Config-owned IDs and addresses cannot be overridden by registry changes.

Nodes added through the registry appear in current GPU telemetry, topology (monitor-only), and existing analytics/alerts when enabled; new history appears after the next one-minute sampling interval. Every saved revision begins a new history lineage, so a changed/reused ID never inherits another host's measurements. Removing a node removes its managed series at the next sampling interval; existing static history is unchanged. History remains subject to the existing retention/persistence configuration. The registry is for monitoring and inventory: engine endpoints, API credentials, replica/pool configuration and lifecycle control remain operator-owned config until subsequent versions. Windows and push-based agents are not part of V4.1.

Management-token-only controller API: `GET /node-registry`, `POST /node-registry/test` (without fingerprint discovers only; with independently confirmed fingerprint performs the read-only check), `PUT /node-registry/{id}`, `DELETE /node-registry/{id}`. Admin/Owner may read via Queen; only Owner may test, save, or remove (existing CSRF protection and audit-before-action). Routing tokens are rejected. HTTP inputs are strictly decoded with a small limit, test concurrency is bounded, and registry polling uses up to 16 concurrent probes alongside the separate 8-collection budget for config-owned nodes. Old controller versions without the registry endpoint can continue serving telemetry; update the optional collector to use the new registry UI.

The tests use synthetic SSH/key fixtures, disk persistence, race-aware polling, API token separation, strict request parsing, and browser wizard flow. Before operational use, test real Ed25519 host keys and hardware discovery against a test GPU host. No live host onboarding or deployment is part of this feature.

## V4.2 — engine registration and model discovery

In Admin → Infrastructure → Inference engines & models, an Owner can register **an already running engine** on a node in the V4.1 compute inventory. This does not install packages, create containers, create a replica, or start inference. Existing static node/replica monitoring and routing remain unchanged.

1. Choose an eligible node with a canonical literal IP, a unique Queen provider name, explicit engine adapter, HTTP(S) and API port. The server constructs the origin from the controller inventory, not from a supplied arbitrary URL. Registry-owned nodes must have a verified SSH fingerprint; config-owned literal IPs are trusted as operator inventory. Loopback, metadata, link-local, DNS and mapped addresses are not accepted. The gateway must itself reach the selected engine; TLS must be trusted by the gateway. Prefer HTTPS when sending credentials beyond a trusted private network.
2. Enter the engine API key (use `none` for an unauthenticated endpoint so Queen omits the Authorization header on probes and inference). Test connection performs only the existing bounded adapter health, model discovery and optional metrics GET requests; it does not persist the key or run generation. The adapter is selected explicitly (vLLM, TensorFold, SGLang, llama.cpp or generic OpenAI), and capability detection measures observed support rather than guessing identity or context size.
3. Register engine repeats the test and checks node identity again before creating an insert-only **OpenAI-compatible Queen provider**, with API key encrypted using the existing provider credential store. No separate secrets file or new protocol. Migration 00029 adds optional engine registration metadata to provider rows; apply existing migrations before running the new gateway. The origin cannot be retargeted by editing the Provider; use the existing Providers page to rotate its key. A duplicate name or registered origin cannot overwrite an existing provider.
4. Discover models with a saved engine credential, select an exact advertised model ID and create an alias. Enter explicit maximum input/output tokens and USD-per-million pricing; discovery does not infer model capabilities or grant access. Import rechecks discovery and node identity, checks the provider version and inserts the alias without overwriting any existing alias. New aliases follow the existing quota, budget, capture and policy paths, and access is not automatically granted. Use the Models page to edit advanced settings and Policies/API Keys to grant access.
5. Remove a provider only after all aliases referring to it have been removed or deliberately remapped. Removing a provider deletes its credential and metadata, not the remote engine. A changed/removed node identity blocks new discovery/import, but **does not silently stop or retarget existing inference**. Existing alias traffic uses the saved direct provider endpoint until an operator changes or removes its aliases. Managed pool/lifecycle orchestration remains V4.3; an engine registration alone is not a replica, and the connection observation is on-demand, not continuous background monitoring.

Read API: `GET /admin/api/infrastructure/engine-providers`. Owner-only, CSRF-protected and audited: `POST .../engine-providers/test`, `PUT .../engine-providers/{name}`, `POST .../engine-providers/{name}/discover`, `POST .../engine-providers/{name}/aliases`. Ordinary provider deletion and key rotation keep their existing Owner restrictions. Probes are bounded and do not follow redirects; metadata responses exclude credentials. Existing operator-provided providers win on name collision. Test fixtures cover encrypted registration, exact discovery, duplicate protection, node identity changes, provider mutation and browser import; live engine compatibility must be verified on actual hardware.

## V4.3 — deployment profiles, replica membership and safe restart

V4.3 extends the existing Fleet controller rather than adding a second orchestrator or a remote shell. See `configs/infrastructure.deployments.example.json`. The operator prepares **dedicated Fleet-only** engines and fixed, least-privilege start/stop executables on config-owned Linux nodes; each profile specifies node, exact engine origin and adapter, credential environment reference, pool, weight, capacity and optional executable paths using the existing `ReplicaConfig` contract. All static replicas and profiles together are limited to 64, with unique identifiers and origins. An engine can be deployed with Docker, systemd or another operator-controlled runtime behind those fixed executables; Queen does not install packages, download weights, generate arbitrary launch commands or create remote containers. Script success must mean the requested process transition completed; keep scripts idempotent, narrowly scoped and independent of other replicas. The collector uses strict known-host verification, a dedicated SSH identity, no agent or port forwarding and no browser-supplied shell arguments. Profiles on UI-added monitor-only nodes require operator promotion to config with a pinned known-host entry first.

Set `deployment_registry_path` to a separate absolute file inside an existing private (0700) directory, using only one controller process per registry and pool. Profile credentials remain operator-owned environment variables on the controller. Static `replicas` still work without this option; profiles are initially invisible to routing and replica polling. Restart the **controller once** after setting the operator configuration, then use Admin → Infrastructure → Model replicas:

1. Select a preapproved deployment profile and **Register replica**. This persists membership atomically (0600 file) and creates a drained replica without executing any command. Polling discovers current readiness, exact model IDs and engine metrics. Existing replica state, weighted admission limits and per-model routing remain intact. A controller restart restores membership but never restores active admissions or replays an operation. The registry records hashes of operator definitions, including inactive profiles; changed/removed known identities fail startup. To revise those definitions, schedule maintenance, drain all traffic, stop the controller, back up and reconcile the registry explicitly; never reuse an ID for a different engine (history uses the profile ID). Adding a new profile does not modify others.
2. Start if necessary, wait for fresh readiness, then explicitly Resume. Profile starts and all restarts remain drained until Resume; legacy static start behavior is unchanged. Drain blocks new requests immediately and awaits complete streaming responses and benchmark admissions. The existing node cordon model-coverage guard remains intact; individual drain is explicit and may reduce capacity or make a model unavailable. Unregister requires drained/stopped with zero in-flight work; it persists removal without stopping the remote engine.
3. **Restart** requires a drained, non-cordoned replica with both scripts and no in-flight requests. The controller refuses to stop/restart when fresh engine idle gauges are missing, or any running/waiting work is observed. Two idle probes separated by two seconds precede the stop script; the start script runs only after successful stop, within one 90-second operation context. An error leaves admissions closed and reports a sanitized error; inspect the node before retrying. Neither restart nor stop forcibly cancels requests. A new health/discovery probe is required before resuming after restart. Generic OpenAI-compatible engines without verified idle metrics cannot safely stop/restart through Queen.
4. **Create pool provider** selects a registered pool and a new unique provider name. Set `QUEEN_INFRASTRUCTURE_ROUTING_TOKEN` in the gateway to the same distinct routing credential configured in the collector (32+ characters, different from management). The gateway verifies it with the routing-only read-only `GET /pools/{pool}/v1/models` API before encrypting it into the existing provider row. The model list is the union of exact IDs observed on fresh registered replicas (including drained replicas), not a guarantee of active capacity. The new normal OpenAI provider points at `<controller-origin>/pools/<pool>/v1`; create or explicitly remap aliases in Models and grant appropriate access via Policies. No direct alias, existing provider, policy or key is automatically changed. The existing pool inference transport supports chat completions, not arbitrary upstream paths.
5. Do not use a V4.2 direct provider for a dedicated Fleet endpoint. Before registering a profile or starting/stopping/restarting a replica, Queen rejects a known direct provider on the same host/port. First create a pool provider, explicitly migrate aliases, remove the direct provider and ensure direct in-flight requests finish. This guard cannot discover other gateways, host aliases, external clients or reverse proxies; **exclusive Fleet admission and operator-enforced network access are required** for safe lifecycle. The management-token controller API assumes the operator enforces this exclusivity. A V4.2 registration alone still does not manage a process or turn an engine into a replica.

API: management token `GET /deployment-profiles`, `PUT /deployment-profiles/{id}`, `DELETE /deployment-profiles/{id}` (no request payload); existing `POST /replicas/{id}/restart` is newly supported. Gateway equivalents are under `/admin/api/infrastructure`; writes and `PUT /pool-providers/{name}` (body `{"pool":"coding"}`) are Owner-only, CSRF-protected and audited. Read access is Admin/Owner. The routing token cannot access profile metadata or lifecycle operations. No new PostgreSQL migration beyond V4.2 is required. Test fixtures cover private persistent membership, profile identity conflict, authorization, exact model discovery, drain and restart safety, duplicate pool provider protection and browser workflow; verify actual operator scripts, credentials and GPU hosts in a staging environment before production use.

## V4.4 — adaptive routing and capacity management

V4.4 changes only the optional Fleet pool transport, not direct providers, gateway model aliases, policy authorization, quotas, capture or the lifecycle controller. Existing configurations continue to use **weighted least in-flight**, with identical readiness, exact model matching, drain/cordon, benchmark reservation and per-replica admission caps. A pool may opt into adaptive selection without changing the inference API.

See `configs/infrastructure.routing.example.json` (illustrative values, not hardware sizing recommendations). Add the optional `routing_policies` object keyed by a declared pool ID, including profiles that have not yet been registered:

```json
{
  "routing_policies": {
    "coding": {
      "strategy": "adaptive",
      "max_in_flight": 12,
      "max_waiting_requests": 0,
      "max_kv_cache_ratio": 0
    }
  },
  "routing_policy_path": "/var/lib/queen-infrastructure/routing.json"
}
```

- **Eligibility:** only registered, active, uncordoned, fresh-ready, non-benchmarking replicas advertising the exact model ID and below their own admission cap are eligible. Optional pool-level `max_in_flight` is a hard atomic cap across all registered replicas in the pool, including streaming and reserved benchmarks. Zero disables the cap. Lowering it does not cancel existing requests; it blocks new admissions until usage falls below the new limit.
- **Pressure gates:** optional `max_waiting_requests` (1–10,000) and `max_kv_cache_ratio` (greater than zero through 1) exclude a replica when its observed gauge meets or exceeds the limit. Zero disables each gate. If enabled, missing, failed or stale gauges make the replica ineligible. These are sampled observations, not real-time engine-enforced limits; they may temporarily leave a pool with no eligible replica. Generic engines without metrics should use disabled pressure gates. No request is queued at Fleet and no automatic retry or model substitution is added. If no eligible replica exists, the existing 503 response is returned before any generation is sent.
- **Adaptive score:** after eligibility, select the lowest score. Start with Queen in-flight / operator weight. If engine-running gauges are fresh on all candidates, take the maximum of that base and bounded engine running / weight. Add twice the bounded queue / weight, four times KV ratio, twice node memory pressure, and up to ten points of upstream response-header latency in seconds, using only each additional dimension that is observed on **every eligible candidate**. Equal scores are broken by least-recently admitted as before. Missing gauges never count as zero; common-signal omission plus weighted load avoids favoring uninstrumented engines. This is a transparent heuristic, not a trained scheduler or a token-capacity forecast.
- **Memory:** reuse cached telemetry, with no additional SSH/GPU monitoring. Discrete GPUs use the peak observed VRAM-used ratio when all GPU memory fields are present; GB10 uses node-wide unified host memory pressure. Observations older than 45 seconds or degraded/missing are excluded. This is a soft node-level signal, not per-replica free KV memory, and does not guarantee a specific context length or OOM protection.
- **Latency:** observe successful upstream response-header arrivals during real pool requests, with a 25% new-sample EWMA separated by exact model ID and streaming vs non-streaming mode. This is not TTFT or a throughput benchmark. Use it in scoring only when every candidate has at least two fresh samples (five-minute freshness). Keep at most 64 model/mode entries per replica; invalidate on lifecycle change, unregister or health/discovery failure. No synthetic inference is sent for routing previews. Header arrivals do not imply that the entire generation completed successfully.

Admin → Infrastructure → **Routing & capacity** shows each pool's active capacity, current strategy, admissions/rejections since controller startup, last selected replica and exact discovered model suggestions. Choose a model and streaming mode for **Preview routing**: the same scoring code returns eligible candidates, exclusion reasons, score, available signals and the replica that would be chosen at that moment. A preview is read-only, does not reserve capacity, and may differ from a future real request as load changes. Model suggestions are bounded; enter a full advertised ID if omitted.

Set optional `routing_policy_path` to a separate absolute file in an existing private (0700) directory to enable Owner edits. Default policies are operator-owned config; the persisted per-pool overrides take precedence. Files are private (0600) and written atomically before publishing new policies. Edits use a revision derived from the current policy to reject conflicting stale changes. Invalid or unknown stored pools fail startup rather than silently discarding policies. Without this path the UI is read-only. No database migration is needed. Membership, replica weights, per-replica limits and executable definitions remain operator-managed through existing V4.3 configuration; V4.4 does not start/stop engines, change weights, provision GPUs or automatically scale.

Controller management endpoints: `GET /routing`, `GET /routing/{pool}/preview?model=<url-encoded-id>&stream=true|false`, `PUT /routing/{pool}` with `{"revision":"<current revision>","policy":{...}}`. Gateway equivalents are under `/admin/api/infrastructure`. Read access is Admin/Owner; editing is Owner-only, CSRF-protected, strictly decoded and audited. Routing credentials cannot access these endpoints. Metrics/counters are ephemeral and reset on controller restart; persisted policy survives. Existing V4.3 start/drain/restart semantics and distinct management/routing tokens remain unchanged.

For migration from a V4.2 direct provider to a pool, register a second dedicated same-model replica first if available, then create a pool provider and deliberately migrate aliases. For a single direct engine without a spare, plan a maintenance window, remove/remap its direct aliases and remove the direct provider after traffic has drained, then register the profile and create the pool provider. Fleet's lifecycle/exclusivity contract still applies.

### V4.5 — Capacity benchmark and advisory planning

Capacity benchmarking extends the existing Quick Benchmark without changing its
three-request workload or enabling it by default. Use
`configs/infrastructure.capacity.example.json` as a starting point: set
`analytics.benchmark` and `analytics.capacity_benchmark` to true, and opt each
target in with its exact advertised `benchmark_model` and all three
`benchmark_max_concurrency`, `benchmark_max_prompt_bytes`, and
`benchmark_max_output_tokens` limits. Follow the deployment registry's
definition reconciliation procedure when changing registered profiles.

From Admin → Infrastructure → Capacity benchmark, an Owner selects an idle
replica and a synthetic prompt size in bytes, generation token limit, maximum
concurrency and first-output/total latency targets. Inspect the load limits and
confirm before starting. Management API: GET `/capacity-benchmarks` and POST
`/capacity-benchmarks/{id}` with a strict JSON plan (see fields below); the Admin
proxy prefixes `/admin/api/infrastructure`, enforces the existing Owner/CSRF
write policy and audits the attempt before forwarding. Inference credentials
cannot invoke these endpoints.

```json
{"max_concurrency":4,"prompt_bytes":4096,"output_tokens":128,"first_output_target_ms":2000,"latency_target_ms":15000}
```

* Bound concurrency to 1–8, prompt bytes to 256–262144, output to 16–512 tokens,
  and prompt bytes per wave to 1 MiB. Latency targets are 100–60000 ms with
  total latency at least first output latency. All plans are additionally
  bounded by operator limits and existing replica/pool admission ceilings.
* Reserve all requested slots from Queen's shared routing admission path.
  The target must be ready, active, not cordoned, have observed idle gauges
  and advertise the benchmark model. Quick and Capacity benchmarks share one
  running job and a cooldown. Only the controller-owned engine origin and
  credential are used; prompt text is synthetic and never customer input.
* Test 1, 2, 4, … up to the exact requested maximum, two waves per stage.
  At most 30 generation requests; per-request deadline 60 s, suite deadline
  8 minutes. Check fresh idle gauges and applicable queue/KV limits before each
  wave; drain prevents future waves and waits for the reserved wave to finish.
  Stop increasing load on failure, unavailable usage, short output or latency
  violation. Use a maintenance window: clients bypassing Queen cannot be
  reserved or isolated by Queen.
* Each stage reports successful requests, engine-reported prompt token range,
  worst time to first streamed output (TTFT proxy; not tokenizer-level TTFT),
  worst total latency and aggregate generated tokens / measured wave duration.
  Passing requires both waves, successful outputs and explicit valid usage,
  at least 80% of requested output tokens, and both latency targets. Missing
  metrics remain unknown, never estimated.
* Recommendations use the latest run per unchanged replica definition/epoch
  within 24 hours. Select the next-lower **measured passing** stage for
  headroom where available; otherwise use the only measured passing stage.
  Suggested integer weights compare measured aggregate throughput relative to
  the slowest comparable replica (1–100), only for the same pool, exact model,
  requested prompt/output sizes and latency targets, with engine-reported
  prompt token counts within 5% across the comparison group. No policy or
  admission limits are changed automatically. A failed/interrupted run is not
  used for recommendations. Review workload, hardware and results before
  manually changing operator limits. This is a bounded synthetic probe, not
  a production traffic/SLO guarantee, a sustained soak test or a 1M-context test.
* Latest 16 runs are retained in controller memory; restart clears them.
  No database migration or hardware test is implied by the mocked CI tests.

### V4.6 — Operations and observability

When controller analytics is enabled, Admin → Infrastructure → **Infrastructure
operations** provides a triage view above the existing node, routing, capacity
and history panels. No new remote probes, inference requests, providers, DB
migration or lifecycle automation are required.

* Incident Center deduplicates existing alert transitions by resource, rule and
  occurrence ID. Two consecutive observed bad samples (one minute sampling)
  fire an incident; a known clear observation resolves it. Unknown/missing
  readings do not clear incidents. Acknowledgement is a separate, idempotent
  Owner-only action, not resolution or suppression. Recurrence gets a new
  unpredictable ID and is initially unacknowledged. Active incidents appear
  before the latest 128 resolved occurrences, with severity, timestamps, filter
  by state/severity/resource/symptom, and fixed advisory runbook checks.
* Existing node offline/stale, active replica unready, GPU temperature, KV and
  queue alerts remain. The view additionally detects incomplete node telemetry,
  device memory pressure (default `analytics.memory_pressure_ratio: 0.95`;
  ratio in (0,1]), and unavailable independently monitored node engines.
  Memory pressure uses the existing GB10 unified-host vs discrete peak-GPU
  pressure computation and requires fresh valid measurements; it is not a
  model allocation estimate. Configured replica/profile nodes use replica
  lifecycle-aware health alerts rather than the independent engine rule, to
  avoid flagging intentional shutdown. Temperatures and thresholds are
  operator-defined observations, not hardware certification or root causes.
* If no sample has been taken or it is over two minutes old, display stale
  analytics explicitly. Stale/missing metrics are unknown, not healthy. Active
  incidents and acknowledgement timestamps are controller-memory state; the
  existing optional 24-hour metric history file still persists metric points.
  Controller restart resets incident state and pool counters. Registering a
  changed node revision clears that node's obsolete incident/history lineage.
  Gateway audit records retain the identity, action and incident ID of each
  acknowledgement attempt. No notification delivery or automatic remediation.
* Each configured pool records cumulative admitted/rejected counts (pool-cap
  rejections are a subset) and initial upstream HTTP header outcomes: 2xx,
  429, other 4xx, 5xx, other statuses, transport failures before headers and
  caller-context-ended before headers. Counters begin at controller start; an
  accepted inference can still be in progress before any headers, and
  reservations can include a synthetic benchmark. A successful HTTP status
  does **not** establish successful generation, complete SSE delivery or TTFT.
  No request/response bodies, raw errors, credentials or per-request model
  labels are captured. Quick and Capacity Benchmark calls bypass this
  production-routing telemetry.
* Header latency uses nearest-rank percentiles of the latest 256 successful
  header observations per configured pool within five minutes: p50 at one
  sample, p95 at 20 or more. Missing/expired/insufficient observations are null.
  This is a bounded recent-sample percentile, not a full-traffic SLO or
  end-to-end output latency. Use V4.5 for synthetic generation timing.
* Controller API: management-token-only GET `/operations` and bodyless POST
  `/incidents/{incident_id}/acknowledge`. Acknowledging a resolved incident
  returns 409; unknown/stale occurrence IDs return 404. Admin API uses
  `/admin/api/infrastructure` prefix, existing read authorization and
  Owner/CSRF protection plus audit-before-proxy for acknowledgement. Routing
  token cannot invoke these endpoints. Older controllers continue serving
  their existing UI panels; operations displays unavailable.

### V4.7 — Supervised maintenance and recovery

Opt in with `cluster_management.rolling_maintenance: true` (see
`configs/infrastructure.maintenance.example.json`). The default is disabled.
Existing manual lifecycle, routing, history and benchmark endpoints keep
their previous behavior outside a maintenance step.

From Admin → Infrastructure → **Maintenance & recovery**, an Owner selects and
orders up to 16 registered replicas, sets a relative 5–120 minute window
starting when created, a 15–900 second drain/idle timeout, and a 30–900 second
post-lifecycle readiness timeout. Creation checks current eligibility but does
not drain or execute any scripts. This is a supervised rolling workflow, not
a scheduler or unattended automatic remediation.

1. Confirm **drain** for the current replica. Recheck active state, fresh
   discovery, known request gauges, configured stop/start scripts, no
   benchmark/cordon, pool capacity, and at least `min_ready_replicas` eligible
   replicas on other nodes in the same pool for every exact advertised model.
   Admission to the target stops atomically. Existing SSE requests complete.
   Wait for zero Queen admissions and a new, post-drain engine idle observation.
2. Confirm **restart** separately. Gateway checks the current provider catalog
   for a dedicated engine origin at **both** confirmations, including after
   the drain; matching direct providers block the action. Controller repeats
   readiness, model set, idle and alternative checks. The existing lifecycle
   service performs two live idle checks before running only the
   operator-configured stop/start executables. Immediately before stop, it
   checks the maintenance window, cancellation and alternate capacity again.
3. After both scripts succeed, require two distinct fresh, idle health and
   discovery observations with the exact pre-restart model set, and applicable
   queue/KV gates. Only then resume the replica. The next target remains
   pending until an Owner confirms its drain. No additional generation probes
   or arbitrary commands are sent.
4. On failure, timeout or cancellation, stop advancing. A drained target stays
   drained for explicit recovery using existing controls; no forced cancellation
   of customer requests and no script rollback is claimed. Cancel during a
   committed restart waits for the bounded existing lifecycle to end and
   prevents automatic resume. Window expiry blocks new steps; a committed
   stop/start pair can finish beyond the window rather than interrupt recovery.
   After failure, inspect actual engine state/logs, repair using approved
   lifecycle scripts, verify fresh readiness/model discovery and explicitly
   resume when safe.

Only one window may be active. While its current step is draining, awaiting
restart, restarting or verifying, Fleet rejects competing manual replica/node
actions, membership changes, policy changes and benchmark reservations globally;
normal inference is unaffected except the drained target. Between steps the
lock is released and every next confirmation revalidates current conditions.
These checks cannot guarantee zero downtime if other hardware fails, external
clients bypass Queen, a direct provider is changed after confirmation, or
operator scripts affect additional engines; use dedicated origins and
single-replica scripts, maintenance windows and independent operational checks.

The latest 16 windows and their step outcomes stay in controller memory; a
controller restart does not replay commands or restore active admissions.
Gateway audit logs record attempts against window/replica IDs (creation target
is fleet). No schema migration, remote scheduler or live hardware validation
is included.

Management API: GET /maintenance, strict JSON POST /maintenance,
bodyless POST /maintenance/{id}/steps/{replica}/drain,
POST /maintenance/{id}/steps/{replica}/restart and
POST /maintenance/{id}/cancel. Gateway prefix /admin/api/infrastructure,
existing read authorization, Owner/CSRF and audit-before-proxy for writes.
Routing credentials are not accepted. Example creation body:

```json
{"replicas":["coding-spark","coding-5090"],"window_minutes":30,"drain_timeout_seconds":120,"ready_timeout_seconds":180}
```

## V4.8 — Guided infrastructure setup

Owners can open **Infrastructure → Set up infrastructure → Open setup wizard**.
The wizard is an alternative to the existing management panels, not a new
orchestrator. Each action uses the same authenticated, audited management API
and is committed individually; leaving the wizard does not undo previously
saved changes. Admins retain their existing read access but cannot open the
mutation wizard. Unsaved fields and engine credentials are kept only in
component memory, never browser storage. Use a trusted secure admin connection.

Choose the connection mode before creating anything:

* **Direct engine**: select an existing monitored node or add a monitoring-only
  node using the existing independently verified SSH host fingerprint workflow.
  Select an eligible literal-IP node, engine adapter (vLLM, SGLang, TensorFold,
  llama.cpp or compatible OpenAI endpoint), protocol and port. Test the actual
  credentials, then register; changed inputs invalidate the test and the server
  repeats its checks. Choose an advertised exact model ID, enter real model
  limits and pricing, and create a new alias (or explicitly reuse an existing
  discovered alias). This path bypasses Fleet. New direct onboarding and alias
  imports reject origins belonging to configured replicas or reserved deployment
  profiles (even unregistered), including the same host and port with a
  different scheme. Unavailable or incomplete Fleet inventory fails closed;
  update the optional controller to a compatible revision before new onboarding.
  Existing providers, aliases, discovery and inference continue unchanged.
  This origin check cannot detect external clients, DNS aliases or independently
  configured proxies; dedicate managed endpoints to Fleet.
* **Managed pool**: select an operator-defined deployment profile that binds a
  node, dedicated engine origin and pool. The registry must be enabled and the
  engine must already be running (use approved operator lifecycle controls
  separately if needed). Register as drained after explicit confirmation; wait
  for fresh readiness and nonempty model discovery, then explicitly confirm
  resume. The existing controller enforces maintenance, cordon and readiness
  checks. Choose the existing policy or edit it using the current revision;
  preview routing for an exact model ID before creating a new pool provider
  with the distinct routing token. Preview is a point-in-time decision, not
  a reservation or inference test. Pool provider creation is insert-only.
  Create a new alias or deliberately remap one in **Models** afterwards; the
  wizard never upserts model mappings for a pool or guesses model limits.

The review shows what the completed steps actually saved and which model ID to
use. Grant model access separately via Policies or API keys. No engine install,
arbitrary SSH/shell commands, automatic lifecycle actions, inference probes,
implicit alias migrations, deployments or automatic rollback are performed.
If a step fails, correct the error and retry that step; return to the existing
management panels to inspect or recover already-saved resources. Changing
routing policies or resuming replicas can affect live traffic; confirm changes
deliberately. Profiles, SSH keys, routing tokens and executable definitions
remain operator-owned.

## V4.9 — Versioned infrastructure configuration

Operator opt-in: add a separate path to the controller's JSON configuration
(the directory must exist, be private mode 0700, and be owned by the controller):

```json
{"configuration_management_path": "/var/lib/queen-infrastructure/configuration.json"}
```

Open **Infrastructure → Infrastructure configuration → Open configuration
manager**. This is deliberately a scoped live settings manager rather than a
raw file editor. It exposes the complete version-1 admission settings snapshot:
pool strategy, pool inflight/queue/KV limits, replica weight (1–100) and
replica inflight cap (0–10000). Zero disables a limit; nonzero queue/KV gates
still require fresh observed gauges. Replica IDs, node/pool relationships and
engine names are displayed for context but are not editable. Monitoring nodes,
deployment registrations and providers still use their existing panels.
Credentials, key paths, origins, executable paths, environment variables,
benchmark opt-ins, node topology and membership remain operator-owned or
protected by their existing workflows. No config upload can change them.

Owners can edit structured fields or import a complete exported JSON snapshot
(max 64 KiB). Admins can inspect settings/history and export without write
controls. Import cannot add/remove pool or replica IDs, omit limits, or supply
unknown fields. Validate and preview first; the server returns a field-level
diff and a digest binding the exact candidate to its base revision. Confirm
Apply separately. Stale revisions or modified reviews fail; reload and review
again. Apply adjusts only future admissions, including benchmark reservations;
active SSE streams and in-flight counters are not cancelled or reset.
Configuration writes (including old routing-panel updates in managed mode)
are blocked during an active maintenance step or benchmark reservation.

The first startup imports effective routing values from the existing
`routing_policy_path` if present, together with operator-defined replica
defaults. It writes a private versioned journal containing the baseline.
Thereafter the journal is authoritative; the old routing file is neither
overwritten nor replayed on restart. The existing routing PUT endpoint joins
the same journal with a revision check. Operators can omit the new path to
retain the old non-versioned behavior. Once opting in, keep the path configured
to retain effective settings. Older controller binaries do not understand the
journal; do not downgrade by pointing their routing_policy_path at it. Export
the pool policies into the legacy map and reconcile replica weights and limits
in operator config during an approved offline downgrade.

The latest 16 revisions (including current) are retained, stored with the
current settings in a single bounded private file via temp file, sync and
atomic rename before publishing in memory. The journal is bound to the
operator-defined replica definitions and default policies; changed inventory
or corrupt journal fails startup instead of applying unrelated historical
settings. External modifications during runtime reject writes. Only a single
controller owns this file; do not edit it while running. If topology changes
are required, export settings and back up the journal, stop the controller in
an approved drain window, reconcile the operator configuration, archive the
old journal and initialize a compatible new one. Explicitly preview any
reimport. A restart never replays active admissions or lifecycle scripts.
Rollback selects a retained historical snapshot, previews it against the
current revision and creates a **new** revision, not a destructive history
rewind. It restores only the admission subset; not topology, credentials,
provider catalog, hardware state or running requests.

Controller management endpoints: GET /configuration,
GET /configuration/versions/{revision}, POST /configuration/preview,
PUT /configuration, POST /configuration/rollback. Gateway prefix is
/admin/api/infrastructure. Owner, CSRF and audit-before-proxy apply to writes;
preview requires Owner, reads use existing Admin/Owner permissions, and
routing credentials cannot access the management endpoints. Gateway forwards
typed JSON and never forwards browser credentials. No database migration,
remote commands, automatic deploy or service restart is performed.

## V4.10 — Production readiness center

In Admin → Infrastructure → Production readiness center, open the panel and
select **Run readiness assessment**. Admin and Owner can read, filter and export
the same report; no extra role, migration, configuration toggle or lifecycle
permission is required. Existing engine and provider interfaces are reused.

The management-only controller `GET /readiness` gathers local observations;
the gateway's `GET /admin/api/infrastructure/readiness` adds provider/model
catalog checks. The latter returns the report only, not the internal origin
inventory, raw probe errors, key values, or journal path. The gateway does not
make upstream inference calls, start a benchmark, drain a node, restart an
engine, modify catalog records, or persist a manual checklist. A disabled,
older or unreachable controller produces an unknown result, not a green one.

Checks cover:

- **Health:** node observations within 45 seconds, replica observations within
  20 seconds, current admission gates, and analytics updates within two
  minutes; maintenance and active incidents are surfaced.
- **Compatibility:** the selected registered adapter and observed health,
  discovery and idle metrics. Generic OpenAI compatibility does not prove safe
  idle detection or support for model-level features.
- **Configuration:** current pool policies/replica tuning match inventory; an
  enabled private version journal must match the loaded digest. Unregistered
  profiles and unavailable rollback evidence are flagged.
- **Capacity:** reuse the latest eligible completed capacity benchmark for the
  exact model, definition and epoch within 24 hours. Compare the effective
  replica limit with the conservative suggestion (zero means unlimited).
  The recorded synthetic workload is not an operator-approved production SLO.
- **Failover:** for each fresh exact model in each pool, count currently
  eligible replicas and distinct node IDs using the existing drain, cordon,
  queue, KV-cache, replica/pool capacity and benchmark gates. Estimate
  surviving replicas after removing the largest eligible node; compare against
  the configured minimum. This snapshot is not a failover exercise and does
  not account for shared physical failure domains, retries, or future load.
  Up to 128 pool/model pairs are included; truncation prevents a clean result.
- **Catalog:** flag direct Queen providers sharing managed engine origins,
  pool routes with invalid type/target/credential metadata, missing exact
  model aliases, and uncovered pools. Outside managed providers are explicitly
  unassessed; DNS aliases, other clients and stored routing credentials require
  manual verification. The controller and database observations are not a
  distributed transaction; refresh after changing settings.

A blocker makes the automated result **Blocked**; warnings or unknowns make
it **Needs review**. **Automated checks passed** means only the described
observations passed; it is never a production approval. The manual checklist
requires real workload validation, an authorized Queen API smoke test,
a controlled failover/recovery exercise, hardware and rollback review, and
owner sign-off. Checkboxes are local self-attestations that reset when the
assessment is refreshed or closed. Export **queen-production-readiness.json**
to retain the snapshot, evidence and local attestations for separate review.
Do not treat the exported report as an approval or distribute it outside the
authorized infrastructure team without reviewing its internal identifiers.

## V4.11 — Model management center

Open **Admin → Infrastructure → Model management center**. Admin and Owner
can inspect Queen aliases, registered engine providers, and exact model IDs from
managed replica pools. Owners can explicitly discover a registered direct
engine and import a fresh exact model, or import an eligible model using an
existing managed pool provider. If a pool has no provider, create one in the
existing deployment setup first. Existing Models settings remain the source
of truth for editing existing aliases and their prices, limits, and client
capabilities.

The controller's management-only `GET /model-inventory` uses existing
replica observations (20-second freshness) and actual admission gates,
including drain, cordon, queue/KV, capacity, and active benchmarks. It lists
up to 128 distinct pool/model pairs with their observed replica IDs, engine
kinds, eligible replica and node counts. Missing/stale observations or
truncation mean unknown coverage, not proof of model absence. Unregistered
profiles do not count. No engine probes, inference, downloads, loads, unloads,
or lifecycle changes are triggered by this snapshot.

The gateway's Admin/Owner `GET /admin/api/infrastructure/model-inventory`
combines these observations with the existing catalog. Credential values and
endpoint URLs are not returned. A pool alias marked eligible has observed
eligible replicas, not verified model behavior or authentication. Direct engines
are discovered explicitly through the existing Owner-only discovery endpoint;
external providers are outside the pool assessment. Older/unreachable
controllers retain catalog visibility but show unknown pool evidence.

Owner-only `POST /admin/api/infrastructure/pool-model-aliases` accepts
`{"alias":"my-coder","model":{...}}` with the existing model configuration
shape. The API checks the stored provider and distinct routing key, validates
the exact model via the pool's authenticated read-only models endpoint, and
rechecks eligibility from a current controller snapshot. It locks the UI
provider row version for the insert; changed/deleted providers and duplicate
aliases are rejected. Operator-defined aliases are protected. Existing direct
engine imports use their existing verification and insert-only endpoint.
An alias creation never changes routing, grants policies, updates other
aliases or verifies that a future request will be admitted.

Optional metadata is stored in the existing model configuration JSON/YAML:

```yaml
models:
  my-coder:
    provider: coding-pool
    model: qwen/coder
    max_input_tokens: 4096
    max_output_tokens: 512
    context_window_tokens: 8192
    quantization: FP8
    images: false
    input_usd_per_million: 0
    output_usd_per_million: 0
```

Context window and quantization are operator declarations, not inferred
from the model name or advertised as verified engine capabilities. If context
is declared, it must accommodate the sum of the configured input and output
limits; leave it unset when unknown. Existing optional images, PDF, and
thinking declarations retain their tri-state behavior. The metadata is
descriptive and does not change engine context configuration, request
enforcement, model storage or the public model API contract. No database
migration is needed. Live workload and authorization acceptance are separate.

## V4.12 — Model placement planner (dry run)

Open **Infrastructure → Model placement planner** as Admin or Owner. Select an
existing Queen model alias (its operator-declared context, input/output limits and
quantization are read from the catalog) or enter a manual model label and optional
declared context. Choose a registered engine adapter, workload prompt/output
tokens and concurrent sequences. Enter **measured resident weights** and runtime
overhead in MiB; the planner deliberately does not infer memory from model IDs,
active MoE parameter counts, file download sizes or weight quantization names.

For conventional full attention, KV bytes/token = 2 × attention layers × KV
heads × head dimension × KV element bytes. Use manual, measured bytes/token for
MLA, hybrid, sliding-window, state-space or otherwise nonstandard caches; include
other persistent cache state and engine-specific allocation in overhead as
appropriate. This is a conservative full-context-per-sequence calculation without
prefix reuse:

- Context = prompt + output tokens.
- KV MiB = ceil(context × concurrent sequences × KV bytes/token / 1,048,576).
- Required MiB = resident weights + runtime overhead + KV MiB.
- Budget MiB = max(0, floor(total) − ceil(current used) − ceil(total × reserve %)).
  Reserve is 5–90% of **total** memory, additional to measured use.
- Remaining = budget − required. Memory-only concurrency/context limits use the
  remaining budget after static weights and runtime overhead, holding the other
  workload dimension fixed. They are theoretical, not engine/scheduler limits
  or throughput guarantees.

Each discrete GPU is a separate placement candidate; GB10 nodes use host
MemTotal minus measured used memory (MemAvailable proxy), once per node, only
when a GPU was detected. GPU observation positions are not physical CUDA device
identifiers. Host unified-memory availability does not guarantee allocatable
accelerator memory. No VRAM aggregation, CPU offload, distributed execution,
simultaneous placement, reservations, weight reuse, memory reclamation, or
actual model/engine compatibility verification is implied. A fresh measurement
is not a reservation; recalculate and validate on hardware before deploying.

Stale/offline/missing or invalid memory observations remain unknown. Cordon,
drain, lifecycle changes, benchmarks and active maintenance block suggestions.
Monitoring-only nodes, unverified engines and missing declared context require
review. A declared context or input/output violation blocks suggestions even if
memory fits. The deterministic top estimate requires fresh memory, an available
managed node, fresh observed engine evidence, complete inventory and declared
workload limits; it is not an approval to deploy. Inventory and GPU counts are
bounded, and incomplete inventory suppresses the top estimate. Export JSON
includes the draft, timestamps, assumptions, candidates and warnings.

The Admin/Owner endpoints are GET `/admin/api/infrastructure/placement-options`
and POST `/admin/api/infrastructure/placement-plan` (bounded, strict JSON;
read-only computation). They reuse the catalog and engine registry; the gateway
reads only GET `/placement-inventory` on the configured controller with the
management credential. The controller uses existing collector/Fleet observations
and exposes no origins, commands, credentials or raw errors. Older or
unavailable controllers yield an explicit calculation-only report. No routing
credential is accepted for the inventory. No lifecycle, inference, SSH,
download, model alias, or deployment changes are performed by this workflow.

## V4.13 — Model deployment wizard

After calculating a placement plan, open **Model deployment wizard** in the
placement panel. Reviewable candidates require a complete inventory, fresh
memory fit on an available node, and a workload within declared model limits.
Select the node/device and a matching **unregistered operator-owned deployment
profile** on the same node and engine. If none matches, the administrator must
configure a dedicated profile in the existing controller configuration; the
wizard does not synthesize launch commands, URLs, credentials, scripts, model
downloads or engine flags.

Use **Preview deployment registration** to review the model, profile/pool,
engine, memory budget and headroom, existing lifecycle capability and admission
cap, plus unresolved operator checks. Admin and Owner may preview. Only Owner
can explicitly acknowledge that the independently configured profile serves the
intended model/device/settings and choose **Register as drained**.

The gateway resolves model alias metadata from the current catalog, reads the
current profile, and applies the existing direct-provider origin exclusion on
both preview and confirmation. Strict bounded JSON accepts only the placement
assumptions and profile/node/device IDs, review revision, timestamp and
acknowledgement. Browser-supplied model metadata, origins, launch parameters and
commands are rejected. Management-token controller endpoints
`POST /deployment-wizard/preview` and `POST /deployment-wizard/register`
are reached through the corresponding `/admin/api/infrastructure` routes.
The routing token cannot access them. Confirm requires same-origin and Owner
authorization and a durable audit record before the gateway requests a write.

The five-minute review revision binds selection, workload assumptions, resolved
catalog metadata, the immutable profile definition, checked origin and
membership epoch. It is a consistency check, not an authentication token.
Confirmation re-evaluates fresh memory, limits, inventory completeness, node
state, maintenance and membership under the same Fleet lock used for registry
persistence. A changed revision, absent/registered profile, expired preview,
inadequate memory or active maintenance blocks registration. An unobserved
engine is flagged for operator review: a matching configured profile is not
evidence that the engine/model is running or compatible.

Registration invokes the existing persisted profile membership path with
initial state **drained**, no readiness or model observations, no lifecycle
commands and no resumed routing. It neither saves planner assumptions to the
existing profile nor reserves memory. GPU observation labels are not device
bindings. Verify the operator-managed launch configuration and actual hardware
before using separate start and resume controls. A network failure during
confirmation is ambiguous; refresh profile inventory before a new preview.
The old registration UI/API remains backwards compatible.

## V4.14 — Model activation and verification wizard

Open **Infrastructure → Model activation wizard** after registering a dedicated
deployment profile as drained. Admin can inspect the sanitized activation view;
Owner must acknowledge each mutating action. The wizard supports only
registered operator-owned profiles with `analytics.benchmark: true` and an exact
`benchmark_model` in the profile, an engine adapter with an idle metrics
contract, and **exactly one advertised model** matching that configured ID.
Multi-model deployments and engines without observable idle metrics cannot use
wizard activation; existing guarded lifecycle controls remain available outside
a wizard session. No arbitrary model, prompt, script, destination or credentials
can be submitted from the browser.

1. Select a profile. Preflight requires a registered, drained/stopped idle
   membership, no active Fleet maintenance or cordon, and the operator opt-in.
   **Start model (keep drained)** uses the existing operator start script only
   when a stop script is also configured; choose **Use existing drained engine**
   for an externally started/already-running engine. No inference is routed.
2. **Verify health and run smoke test** reserves one slot under the existing
   Fleet admission lock and pool/replica limits while the target is drained.
   The engine adapter checks health, the exact single model and live idle
   request gauges. One existing bounded streaming benchmark request uses
   the fixed short greeting prompt, max 16 output tokens, 20-second request
   timeout, 1 MiB response cap, and no retries. It requires actual output and
   a completed SSE stream. Health, discovery and idle are checked again before
   releasing the reservation. No customer prompt or generated content is kept.
   Verification is asynchronous, bounded by a 45-second deadline; failures
   remain drained, and duplicate verification/lifecycle operations are blocked.
3. **Enable verified routing** is separate and explicit. It requires a
   successful verification no older than 60 seconds, the same lifecycle epoch,
   fresh health/model/idle observations, no cordon/maintenance/active requests,
   and existing routing-policy/admission checks. It calls the same guarded
   resume mechanism; it does not create aliases or rewrite pool policy.
4. **Rollback safely** before routing requests the existing idle-guarded stop
   only for a start performed by this wizard, including a potentially partial
   failed start. Busy or unknown engines refuse stop and remain drained.
   For a session that already opened routing, rollback drains customer
   admissions and lets existing requests naturally finish; it never stops the
   engine automatically. An externally started engine can be released from the
   wizard via Cancel, leaving routing drained. No forced cancellations.
   A failed stop may require manual node inspection.
   
The gateway uses GET `/admin/api/infrastructure/activation` and Owner-only
POST `/admin/api/infrastructure/activation/{profile}/{action}` for
`start`, `prepare`, `verify`, `activate`, `rollback`, and `cancel`.
Every action requires same-origin authorization, explicit acknowledgement,
a durable audit record and (after session creation) the matching run ID.
The gateway checks the current dedicated-profile origin against direct
providers before upstream actions/activation; cancellation and active
routing-only drain do not contact the engine. The controller endpoints
GET `/activation` and POST `/activation/{profile}/{action}` use the management
token only, never the routing token. Registry removal and legacy lifecycle
actions are rejected while a wizard owns the replica. Nodes may still cordon
safely; that invalidates verification. Maintenance and routing changes are
rechecked at each step. Sessions are bounded to one in-memory record per
registered replica, not a durable scheduler; controller restart discards
verification and restores all memberships drained, requiring a new session.
Audit records survive via the existing gateway audit store.

Verification is a bounded functional check, not a throughput benchmark, a
placement reservation, proof of model quality, or a permanent attestation.
The operator still reviews actual hardware, model configuration and access
control, and later observations are subject to existing routing checks. No
deployment to real hardware is performed by CI.

### V4.15 — Model rollout and canary traffic

1. Register a dedicated profile in the deployment wizard. Use the activation wizard to verify it (exact single advertised model, fresh idle metrics, successful smoke inference), **but do not enable normal routing**.
2. Keep active, fresh replicas for the exact same served model ID in the same pool on other nodes. The configured minimum-ready baseline count must hold independently of the candidate. Direct engine providers must not share the candidate origin.
3. Open **Model canary rollout**. An Owner selects the verified profile, reviews thresholds, acknowledges and starts at 5%. Each stage (5/10/25/50%) caps the candidate's prefix share of admitted matching requests. Missing capacity consumes no extra canary allocation; baseline-only routing is used instead. Existing routing limits still apply. No cross-model alias rewrite or request replay.
4. Compare baseline/canary admitted and successful/error HTTP-header outcomes, caller cancellations, mean successful HTTP header latency, and header outcomes/sec. These are **not** end-to-end inference success, TTFT, or generated tokens/sec. Mixed workload comparisons are observational, not a controlled benchmark. At each stage the Owner must explicitly acknowledge advance: both cohorts need the configured minimum successful observations, elapsed duration, acceptable errors and latency, and all candidate header outcomes settled. Pending baseline headers from a prior stage do not count in the next stage.
5. Automatic rollback disables candidate admissions on expired window, candidate readiness/model/lifecycle change, routing policy change, maintenance, loss of sufficient healthy baseline, excessive canary errors or latency. Owner may also roll back immediately. Existing HTTP requests/streams may finish; no engine stop, forced cancellation, or automatic retirement.
6. After a successful 50% stage, **Promote to normal routing** removes the cap and restores ordinary weighted/adaptive selection. Baseline replicas are retained; this does not force 100% traffic to the candidate or replace binaries/models.
   
Defaults: 5 successful header observations per cohort, 30 seconds per stage, 5% maximum header error rate, 1.5× mean successful header latency, 30-minute expiry. Configurable within bounded limits. A single latest in-memory run is retained per pool; the controller restarts with drained membership, not an automatically resumed rollout. Admins are read-only; Owners must explicitly acknowledge each action. Management endpoints: GET /rollouts and POST /rollouts/{id}/{start|advance|promote|rollback}; gateway routes under /admin/api/infrastructure/rollouts. Mutations are audited and carry a trusted registered origin and matching run ID (except start). Rollback is allowed even if direct-origin conflict is detected, because it only drains.


## V4.16 — Auto scaling and capacity management

The Infrastructure Auto scaling and capacity panel supports time-bounded, Owner-authorized
routing membership changes for a homogeneous pool of warm engines. It does not provision GPUs,
start/stop engines, alter routing limits, or auto-apply capacity benchmark recommendations.
Prepare dedicated, already-running replicas on distinct nodes with finite positive per-replica
admission limits and exact single-model discovery. Drain standby replicas manually after testing;
verify that no direct Queen provider or external caller bypasses the fleet. The pool must have
fresh running/waiting gauges and idle standbys. Choose min/max active counts (at least the cluster
minimum), separate low/high utilization thresholds, 30–600 second cooldown and 5–120 minute
window. Enable only after explicit acknowledgement. Admins can observe but cannot mutate.

The controller samples every five seconds and counts an observation round only after every
member has published a strictly newer sample than in the previous counted round. It computes load
from the larger of gateway in-flight and observed running requests per active replica, divides
by effective capacity (sum of configured replica caps capped by pool limit), and observes waiting
requests. Three successive samples and the cooldown are required for a single resume/drain.
Scale-out is bounded by actual warm standby and the existing pool cap. Scale-in only removes a
replica resumed during that window, only when idle, and preserves the minimum and post-removal
headroom, including the minimum number of remaining replicas satisfying readiness and
queue/KV pressure gates (ignoring temporary in-flight saturation). Original active replicas are never auto-drained. Existing inference is not cancelled.
Maintenance, canary, stale/missing metrics, configuration changes, ownership or inventory changes
suspend automation; expiration or explicit stop preserves current membership. The window and last
32 transition events are in memory; restart does not restore automation or resume traffic.
Reauthorize after resolving a suspension. Do not change direct-provider routing during a window;
exclusive origins are checked at authorization, not continuously by the collector.

Management API: GET /autoscaling and POST /autoscaling/{pool}/{start|stop}. Admin proxy:
GET /admin/api/infrastructure/autoscaling; Owner POST /admin/api/infrastructure/autoscaling/{pool}/{start|stop}.
The start draft includes acknowledge and plan (min_replicas, max_replicas, high_percent,
low_percent, cooldown_seconds, window_minutes); stop includes acknowledge and the current run_id.
The gateway validates dedicated origins and records an audit attempt before forwarding.
Each start/stop requires a separate UI acknowledgement tied to the current pool, plan and window.
Engine running/waiting gauges above 640,000 are treated as invalid and suspend automation.
Load is a request-slot proxy, not measured GPU utilization, KV cache capacity or token throughput.
KV pressure gates remain enforced by existing routing policy; no separate GPU utilization scaling trigger is introduced.

## V4.17 — Intelligent workload scheduling (opt-in)

The existing fleet admission path remains unchanged unless a pool is explicitly declared in
`scheduling_policies`. Example operator config (merge into the existing infrastructure JSON;
IDs and model names must match configured replicas and their exact advertised model):

```json
{
  "scheduling_policies": {
    "coding": {
      "tuning": { "queue_limit": 8, "wait_ms": 1500, "interactive_bytes": 8192, "interactive_output_tokens": 512 },
      "max_memory_ratio": 0.95,
      "max_kv_ratio": 0.90,
      "replicas": {
        "spark": { "model": "qwen/coder", "max_request_bytes": 131072, "max_output_tokens": 8192, "context_tokens": 262144 },
        "gpu5090": { "model": "qwen/coder", "max_request_bytes": 16384, "max_output_tokens": 2048, "context_tokens": 32768 }
      }
    }
  }
}
```

These are illustrative operator-declared envelopes, not a hardware certification or a measurement
of a specific DGX/RTX installation. Every configured replica in an enabled pool must declare
its exact model, maximum request bytes, output token cap and context budget. Requests must be
text chat, contain an explicit positive `max_tokens` or `max_completion_tokens` (not both), and
request one completion. Unknown request fields, duplicate top-level fields and multimodal
content are rejected on enabled pools; no request parameters are rewritten. JSON body bytes
plus requested output tokens are a deliberately conservative **proxy**, not exact tokenization;
templates/tokenizers and engine-specific behavior still require operator validation. The
model engine remains authoritative for actual context limits. No embedding or semantic
coding/reasoning classification in this release.

The scheduler first applies existing readiness, drain, cordon, benchmark, replica/pool admission
and routing pressure gates, then matches configured workload envelopes. Optional scheduling
memory/KV thresholds fail closed on missing/stale measurements; zero disables the corresponding
extra gate. Existing adaptive scoring uses in-flight load, fresh queue/KV, node memory pressure
and header latency where available. Canary slots require both a workload-compatible candidate
and an eligible compatible baseline on a different node, and never exceed the existing cap.
Autoscaling continues to control existing warm membership; the scheduler never starts/stops
engines or changes routing membership.

Interactive class is server-derived from configured request byte and output budget thresholds;
others are bulk. No client priority header is trusted. A busy pool queues at most 0–64 requests
and 10–10,000 ms per configured window, with global bounds of 128 queued requests and 32 MiB
of retained queued request bodies. Per-class FIFO, three interactive admissions then a waiting
bulk turn. The selected queue head can wait until capacity becomes available or its deadline;
there is no cross-model bypass of the head, preemption or retry after an upstream send.
Cancellation releases queue reservations; a queue-full request gets 429, deadline/ unavailable
503, unsupported input 400, and a known envelope mismatch 422. In-flight requests retain their
existing lifetime, including SSE.

The Workload scheduling panel opens on demand: Admins can inspect capability, load, queue
statistics and the last 32 decisions per pool (model ID, request/output size, class, outcome,
replica, wait duration and bounded rejection reasons; no prompt text or credentials). Owners
may apply bounded runtime queue tuning with explicit acknowledgement and current revision,
only when the queue is empty. Capability/pressure gates remain operator-owned in config.
Runtime tuning, queues and decision histories are in memory and reset on restart.
GET /scheduling and PUT /scheduling/{pool} use management credentials; Admin proxy GET and
Owner-only audited PUT under /admin/api/infrastructure/scheduling. Direct providers bypass the
fleet scheduler; use managed pools and dedicated engine origins.

Scheduler queue depth is not a new auto-scaling trigger; existing engine telemetry and in-flight
capacity signals remain unchanged. The generic routing preview remains a base routing preview;
workload-specific decisions appear in scheduling history.

### V4.18 — Workload performance and optimization

Capacity benchmark now offers reproducible presets (same existing authenticated
capacity API, owner confirmation, exact operator-approved model and ceilings):

| Profile | Synthetic prompt bytes | Requested output tokens | First output / total SLO |
| --- | ---: | ---: | ---: |
| Interactive | 1,024 | 64 | 5 / 30 s |
| Generation | 4,096 | 256 | 10 / 60 s |
| Long-context probe | 65,536 | 128 | 30 / 60 s |

Select a preset and concurrency independently (up to the existing limit of 8,
operator ceilings and 1 MiB synthetic prompt bytes per wave). The preset never
silently shrinks to fit hardware; unsupported plans are rejected. Custom runs
remain supported. These are synthetic workload sizes, not model-specific context
lengths or model-quality tests. No actual GPU, speculative-decoding or quantization
benchmark has been run by CI.

The GET /capacity-benchmarks response adds profiles, performance and comparisons
without changing the POST contract. The latest attempt per replica and exact
profile is used; a newer failed/interrupted attempt suppresses older evidence for
that profile. A completed but SLO-limited escalation may retain earlier passing
stages. Evidence expires after 24 hours, is tied to the replica definition and
epoch, and disappears if the current operator ceilings no longer allow the plan.
Each row reports the lower passing concurrency (if available), its sample count,
nearest-rank p50/p95 first streamed output, p95 total latency, aggregate output
tokens/s, and measured engine-reported prompt/output token ranges. Small sample
percentiles are descriptive, not statistically robust production SLOs.
Pairwise comparisons require a shared passing concurrency, same pool, exact model
and preset, different nodes, and both observed input and output token ranges
within 5%; they use the largest shared comparable level. No cross-model ranking.

The report displays whether the synthetic serialized request would fit the
current declared V4.17 scheduling envelope and its current classification.
That is a static check, not a runtime admission guarantee. No scheduler tuning,
weights, context limits, or autoscaling settings are automatically applied.
Existing benchmark reservation, opt-in, rate/cooldown, SSE and output checks
remain. Capacity benchmark reservations and later waves reject a pool with active
canary rollout, auto scaling or queued scheduler workloads, and check the
declared workload and fresh pressure guards for the synthetic request. A wave
already committed finishes under existing drain semantics. Quick benchmarks
also reject active rollout, scaling and queued workloads. History is bounded and
in memory; results reset on controller restart.


### V4.19 — Cache-aware adaptive routing

For a managed pool, select the optional `cache_aware` routing strategy through
the same Owner-authorized routing/configuration workflow (all existing
revision, audit, validation and rollback rules apply). It preserves adaptive
load scoring and all admission, pressure, Canary and scheduling gates.
Default weighted and adaptive strategies do not use the new signal.

The vLLM adapter reads optional `vllm:prefix_cache_queries_total` and
`vllm:prefix_cache_hits_total` Prometheus counters (queried and cached
tokens). Source: https://docs.vllm.ai/en/v0.20.2/api/vllm/v1/metrics/loggers/
A measurement requires two consecutive healthy observations within 30 seconds,
the same replica epoch, one exact advertised model, identical bounded series
sets (at most 64), non-resetting counters, and at least 128 queried tokens.
No activity, counter resets, disappearing labels, missing or malformed
optional metrics invalidate only the cache signal; they do not break existing
health or idle metrics. Metric labels are hashed for continuity and not
exposed. No request content, prompt hash or tenant identifiers are stored.

The optimization is a small bounded score preference (maximum score
difference 0.25) only when all eligible candidates have fresh comparable
vLLM prefix-cache and KV utilization observations. A replica with KV
utilization at or above 90% receives no bonus; configured pressure gates
still take precedence. Otherwise the strategy falls back to adaptive scoring.
Routing preview displays the observed hit ratio and number of queried tokens,
including when the strategy is disabled. These are engine-wide observations
for a single served model, not request-specific hit probabilities.
SGLang, TensorFold, llama.cpp and generic OpenAI adapters retain their existing
capabilities; unsupported prefix metrics remain unknown and never grant
a cache preference. This change does not enable, flush, resize or move engine
KV caches, change context sizing, cache responses, or implement session affinity.
Actual cache behavior and throughput must be measured on target hardware.

### V4.20 — Token-aware admission and context management

Opt in per existing scheduling pool with an operator-owned policy field:

```json
"token_admission": {
  "reference_replica": "gpu-0",
  "same_tokenizer_and_template": true,
  "timeout_ms": 2000
}
```

The reference must be a fixed, configured active vLLM replica. All configured
members (including deployment profiles) must use vLLM and declare the same
exact model. The operator must verify identical tokenizer revision, chat
template and rendering configuration on all members and use dedicated trusted
engine origins: the request text is sent once to the named reference for
counting, and the unchanged original request is sent to the selected replica
only after admission. No fan-out or fallback tokenization origin is used.
The tokenizer request carries engine credentials only, no client credentials.

The optional vLLM chat POST /tokenize contract receives model, messages,
add_generation_prompt=true and add_special_tokens=false. The response
must contain a positive count, matching token ID array and max_model_len.
See https://docs.vllm.ai/en/v0.15.0/api/vllm/entrypoints/serve/tokenize/protocol/
and https://docs.vllm.ai/en/v0.23.0/api/vllm/entrypoints/serve/tokenize/serving/.
Only plain string messages with system/developer/user/assistant roles are
supported in this initial strict mode. Tools, tool choice, response-format,
reasoning effort, message extensions and multimodal inputs are rejected rather
than estimated ambiguously. Pools without token_admission retain the existing
byte-based proxy and broader legacy scheduler contract.

Measured input + requested output must fit both the operator-declared
replica context and reference-reported model context limit. Independent
request-byte and output ceilings remain; the reference-byte ceiling also
bounds the preflight. The reference's smaller context may conservatively
limit other replicas. The system does not truncate, summarize, rewrite
messages, or infer memory capacity. The existing pressure, drain, exact model,
rollout and scheduler gates remain. The reference probe uses a real in-flight
slot, waits for no existing queue to avoid taking its capacity, and cannot
target a running canary candidate. A drain or lifecycle change during the
probe aborts admission after releasing the slot. A single preflight per pool
and at most four globally are allowed; timeout 100–4000 ms; response 16 MiB max.
Busy preflight or queue returns 429; unavailable, invalid or stale tokenizer
returns 503; unsupported input 400; over-budget 422. No silent byte fallback
in token-aware pools. Queue deadline starts after preflight; decision elapsed
time includes it. Queue class remains byte/output-based. Live policy tuning
is rejected while a probe or queue is active.

Admin scheduling view shows the reference, active probe count, measured input
tokens and reference limit in bounded metadata-only traces (no prompt, token
IDs or tokenizer responses retained). Native tokenizer availability and
equivalence require operator verification on the actual engine/model versions.
Existing direct providers and performance benchmark behavior are unchanged
(the synthetic benchmark remains subject to its conservative byte proxy).

### V4.21 — Full-chat render admission (tools and inline vision)

This is a separate opt-in extending V4.20; omit `render_chat` to retain
plain-text `/tokenize` admission exactly as before. Existing byte-mode pools
are unchanged. Example operator-owned scheduling policy field:

```json
"token_admission": {
  "reference_replica": "gpu-0",
  "same_tokenizer_and_template": true,
  "timeout_ms": 4000,
  "render_chat": {
    "same_renderer_and_processor": true,
    "allow_tools": true,
    "allow_inline_images": true
  }
}
```

The fixed reference must be a trusted active vLLM instance exposing
`POST /v1/chat/completions/render`. This is vLLM's full chat preprocessing
endpoint, not a second generation request. See:
- https://docs.vllm.ai/en/v0.32.0/serving/online_serving/renderer/
- https://docs.vllm.ai/en/v0.23.0/api/vllm/entrypoints/serve/render/serving/
- https://docs.vllm.ai/en/v0.32.0/api/vllm/entrypoints/scale_out/token_in_token_out/protocol/

On supported vLLM versions the scale-out endpoints are opt-in
(`vllm serve ... --enable-scale-out`); Queen does not enable them or change
engine startup flags. Enabling all scale-out routes may expand the engine's
attack surface: keep the engine on a private network and restrict access to
trusted Queen instances. Never expose its render/generate endpoints publicly.
Verify that the deployed version returns the documented GenerateRequest
with token_ids, model, sampling_params.max_tokens and image placeholder
ranges when applicable. Disabled or incompatible endpoint returns 503,
never a silent byte or tokenize fallback.

Before attesting, test representative tool history, tool schema, image and
plain text prompts against the exact production model and compare render
token count with actual input usage. Use equivalent decoder-only models,
tokenizer and weights revisions, parser, default sampling/render/template
configuration, deterministic templates, and image processor on every pool
replica. Do not enable for unverified model families or engine configurations.
A matching model name alone does not prove render equivalence.

The renderer receives the original **built provider** chat payload, including
tool definitions, tool calls/results, inline images and explicit max_tokens.
Queen reuses its existing provider decoder and never executes a tool or
rewrites, truncates, summarizes or changes the generated request. Only
the current provider request subset is supported; response format overrides,
reasoning-effort overrides, engine-specific template or processor overrides,
and unsupported content types remain rejected. Tool definitions, tool choice
(auto/none/required or named function) and tool history require allow_tools.
At most 64 definitions and 128 historical tool calls are admitted.

Images require allow_inline_images and must be inline base64 PNG/JPEG with
matching decoded header, valid encoded bytes and recognized detail option,
maximum two images, 1 MiB decoded compressed data per image, 2048 pixels per
side, and 4 Mi pixels total. Outside this mode, the existing scheduler continues
rejecting multimodal traffic. Remote HTTP(S), file paths, audio, video, GIF,
WebP, embeddings and caller-controlled processor settings are not admitted.
Decoded headers are validated without decoding the full pixel buffer;
the engine must still protect its image decoder and bound processing costs.
The original scheduling 4 MiB request limit and per-replica byte gate remain.

The response is capped at 16 MiB, including any serialized multimodal
features, so large processor outputs may be rejected. Queen counts token_ids,
checks that the response identifies the expected model and that output budget
is not clamped, and requires one valid non-overlapping in-range image
placeholder per input image. Image spans already occupy token_ids; they are
not added again. No generated features, image bytes, tool schema, arguments,
token IDs or engine diagnostics are retained in Fleet traces. Engine-side
request logging is controlled by the operator; disable payload logging for
sensitive traffic. Reference receives the full payload once for preflight;
the chosen replica receives it once for generation. The response is not
forwarded to the token-in generation API.

Render does not report max_model_len. The configured fixed reference's
context_tokens is a conservative ceiling alongside each selected replica's
context_tokens. An output budget clamped by the renderer or an otherwise
over-budget workload returns 422. Invalid metadata, a disabled/failed
renderer, deadline, or reference lifecycle change fails closed with 503.
Rejected unsupported input returns 400 before a network probe. The existing
preflight slot/queue/global bounds, drain, cancellation, pressure, rollout
and authorization gates apply unchanged. Admin scheduling now shows the
enabled render workload types and counts of tool definitions, history calls
and inline images beside measured input tokens; the reference limit is labeled
configured rather than engine-reported. Policies remain operator-owned;
Admin cannot enable render mode from the UI.
The gateway's existing model authorization, image capability flag, estimated
input cap, output clamp and tenant quotas still apply before the scheduler.
Render admission validates the effective provider payload after those checks;
it does not replace quota accounting or override the public gateway policy.

### V4.22 — Engine compatibility qualification

For V4.20/V4.21 token-admission pools the Workload scheduling panel now has
Engine compatibility. Owner explicitly acknowledges a synthetic check and
starts it; Admin can inspect the latest report but cannot start it. The
management API uses the same separate management credential and Owner audit
gate as scheduling tuning:

```http
POST /admin/api/infrastructure/scheduling/{pool}/qualification
Content-Type: application/json

{"revision":1,"acknowledge":true}
```

Returns 202 on acceptance; the latest report appears in
`GET /admin/api/infrastructure/scheduling` (schema version 1, additive
qualification fields). No arbitrary prompt, tool schema, image, engine URL,
credential, or command is accepted by this endpoint. The V4.22 result is ephemeral
and advisory by default (see V4.23 for optional enforcement): **it never enables token admission, changes weights,
cordons/drains replicas, starts/stops engines, or blocks normal routing based
on a previous qualification result**. Byte-mode and non-vLLM pools are not
qualified by this version.

The controller automatically chooses a fixed synthetic fixture suite for
the configured mode: text with whitespace, multilingual multi-turn chat,
and (when enabled) function definition/call/result history and a small
inline PNG. The reference is tested twice per fixture for repeatability.
Each configured visible, ready, idle candidate is compared against the
reference; unavailable or busy candidates are skipped rather than treated
as passing. Only the existing vLLM `/tokenize` or
`/v1/chat/completions/render` contract is exercised. No actual generation,
tool execution or customer request replay occurs.
See the verified token/renderer contracts:
https://docs.vllm.ai/en/v0.9.2/api/vllm/entrypoints/openai/protocol.html
and https://docs.vllm.ai/en/v0.32.0/serving/online_serving/renderer/.

For fixed synthetic probes only, compare ordered token IDs using SHA-256
over a length-delimited fixed-width encoding; render mode also compares
validated image placeholder ranges. Equal counts with different tokens
are a mismatch. Synthetic digests stay local to the active run and are not
published or retained in default advisory mode. V4.23 optionally retains a
bounded synthetic reference signature in memory. Normal admission still returns only the count and
limit; it does not fingerprint customer prompts. Report stores case name,
safe reason, input/reference counts and context limit. Tokenize results
check that engine-reported max_model_len covers the declared replica context.
Render returns no model context limit, so the report labels the declared
context as configured and checks the fixed output budget was honored.
Different configured contexts need not be identical; context adequacy is
checked separately per replica.

There is one fleet-wide run at a time, a 60-second start-to-start cooldown,
a 90-second total deadline, and the existing per-probe timeout/response size
bounds. The check takes one real in-flight slot per probe and respects pool
capacity, observed idle gauges, freshness, pressure limits, existing queue,
benchmark, lifecycle, scaling and canary gates. A request arriving during
a probe can receive the existing 429 response; schedule checks in a quiet
maintenance window without active lifecycle operations. No queued work is
leapfrogged. A drain waits for the in-flight probe; no subsequent probe
occurs on that replica. If reference fails or changes, remaining candidates
are skipped. Large pools may produce incomplete results at deadline; rerun
when idle. Only the latest report per pool is retained. It expires after
15 minutes and is invalidated on observed readiness/model or lifecycle
epoch change (including drain/resume) or scheduling revision change.

A passing fixture suite is **evidence, not proof of identical model weights,
vocabulary, all possible chat templates, full model context capacity,
arbitrary tool grammars, image processor tensors, generation usage, or
accuracy**. The operator still must verify exact deployed configuration
and representative production-shaped usage before enabling token admission.
This is not a cryptographic attestation of the remote engine or GPU.

### V4.23 — Qualification-aware routing and automatic revalidation

Existing pools remain advisory, with no automatic probes or new routing
restrictions. Operators may extend a configured V4.20/V4.21 token-admission
policy with the following optional fields (inside `token_admission`):

```json
{
  "qualification_routing": {
    "require_passed": true,
    "auto_revalidate": true
  }
}
```

The two switches are independent. Start with automatic revalidation in
advisory mode to inspect results, then enable enforcement only after
verifying model configuration and planning a maintenance window. These
settings are static operator configuration, not user-request overrides or
new Admin write actions. Owner retains the existing acknowledged manual
check; Admin can read status. The scheduling panel displays mode, automatic
revalidation, last run source, per-member evidence and expiry. Evidence
passing the qualification gate is not a guarantee of available capacity.

When `require_passed` is true, the fixed reference must have fresh evidence
before receiving a customer's tokenizer/render request, and every selected
inference replica must have matching current evidence. There is no
byte-count or unqualified fallback. A request with no qualified fitting
member fails with 503 (trace outcome `qualification_required`); queued
requests stop waiting if all qualified fitting members lose evidence. Other
routing, pressure, capacity, policy and drain gates still apply. Existing
in-flight generation is not interrupted. A newly started/restarted
controller has no evidence: strict traffic remains unavailable until a
successful manual or automatic qualification. Drain/resume, observed model
or readiness changes, revision changes, and elapsed freshness invalidate
evidence; newly activated replicas must qualify before serving. Do not
assume a strict pool can immediately serve a new canary or scaling member:
the existing operation guards can defer qualification until the operation
ends. Capacity benchmarks also respect workload gating.

Evidence is stored in RAM only, one record per configured member. A bounded
SHA-256 signature of the fixed synthetic reference suite binds candidate
passes to the observed reference version. It is never exposed by the API
or persisted and contains no customer data or raw token IDs. A changed or
failed reference invalidates its previous candidate baseline; a failed
candidate loses only its own evidence. Skipped checks retain still-current
evidence, while each successful check renews that member's 15-minute TTL.
Every candidate additionally depends on fresh reference evidence. The
latest report is separate from these per-member records.

Automatic revalidation uses the same bounded runner and operation guards
as manual qualification: one fleet run, 60-second fleet cooldown, 90-second
deadline, at least two minutes between runs per pool. The existing
five-second reconciliation ticker considers enabled pools in rotating
order. It requests checks for newly ready or stale members or evidence
within two minutes of expiry. It skips unavailable or dormant members;
busy pools may defer beyond expiry. This does not promise continuous
service under sustained load: strict mode intentionally fails closed.
Probes use the existing real in-flight accounting and may briefly cause
429 responses; no automatic start, stop, cordon, rollout or deploy occurs.
Qualification is still limited to fixed synthetic tokenizer/render
fixtures, not proof of identical model weights, behavior or all inputs.

### V4.24 — Qualification-aware rollout and scaling

This is an additive integration of V4.15/V4.16 and the V4.23 strict
qualification gate. No new switch, API write action, engine lifecycle
command or external dependency is needed. Only pools explicitly configured
with `token_admission.qualification_routing.require_passed: true` use these
lifecycle checks. Advisory/legacy pools retain their prior behavior.
Owner must still authorize the existing rollout/scaling window and approved
engine origins; Admin has observation-only access.

- **Canary:** the start action requires the existing fresh activation
  verification and a qualified matching baseline on other nodes. The
  candidate stays drained at a 0% cap while a scoped compatibility check
  runs. Only after the reference and candidate pass, and all original
  guards are rechecked, does the controller resume the candidate and start
  the first 5% traffic stage. Pending checks do not accumulate canary or
  baseline stage samples. Stage advancement and promotion continue to
  require the original observation gates plus fresh qualification. Loss
  of evidence in a running canary uses existing rollback/drain behavior.
- **Scaling:** require fresh evidence for all initial active members.
  Three fresh high-load samples and the existing cooldown/bounds still
  select a standby. The selected warm replica remains drained, is not
  counted in active capacity, and cannot be manually resumed or removed
  during the pending check. A successful check revalidates the approved
  inventory, current policy, capacity, origin and lifecycle stamps before
  adding it. A mismatch or verification/operation failure suspends the
  scaling window without adding capacity. Unqualified active members
  cause a strict scaling window to suspend rather than risking scale-in.
  Operator stop preserves current membership. No engine is started or
  stopped by the check.
- **Safety:** qualification is the same fixed synthetic V4.22 suite and
  bounded fleet worker. A scope permits only the exact current approved
  operation to check its selected drained candidate and active reference;
  other maintenance, lifecycle, readiness, pressure, in-flight, idle
  metrics and queue guards remain in force. Evidence stays in RAM and
  never enables arbitrary drained traffic. On a successful controlled
  routing-only resume the evidence stamp is updated with the new
  qualification epoch under the same lock. Ordinary drain/resume still
  invalidates evidence. Rollback, stop, timeout, policy/identity change
  or lifecycle cancellation cannot authorize a late resume.
- **Limits:** pending preflight waits at most three minutes, capped by
  the owner-approved operation window and the existing 60-second canary
  activation verification lifetime. Qualify the baseline and let the
  fleet qualification cooldown elapse before verifying and starting a
  canary. Qualification never jumps queued or active inference. Sustained
  traffic may prevent a quiet check and cause a safe rollback/suspension;
  it is not a guarantee of instantaneous capacity under overload. Strict
  preflight is part of the approved operation even when periodic
  `auto_revalidate` is false. With auto revalidation enabled, the same
  scoped runner can renew active evidence during an approved window;
  expiry or mismatch can still fail closed. An owner must reauthorize a
  suspended scaling window or rolled-back candidate after remediation.

The existing Admin rollout and scaling panels expose a read-only
`qualification` object (candidate, pending/checking/passed/failed/cancelled,
safe reason and timestamps). No additional permissions are granted.
Workload scheduling shows rollout/scaling as the qualification report
source. Management responses remain schema version 1 (additive fields).

## V4.25 — Warm standby inventory and demand forecast (read-only)

First slice of warm standby planning. It reports; it never acts.

- `GET /infrastructure/warm-standby` (Admin UI: Autoscaling section) lists, per pool, the
  active replica count, each drained replica and whether it could take traffic now, and a
  demand forecast. A standby is ready when it passes the routing gates as if it were active
  (not cordoned, fresh readiness, within queue and KV limits) and is idle; otherwise the
  reason is shown (`not_idle`, `unready_or_stale`, `cordoned`, ...).
- Pools that require qualification (`qualification_routing.require_passed`) are marked: a
  ready standby still needs compatibility qualification before it receives traffic.
- The forecast fits a straight line to pool utilization (load over admitted capacity)
  sampled every 20 seconds, kept in memory for 15 minutes. It needs at least 6 samples
  spanning 3 minutes, otherwise it reports `insufficient`. It projects 5 minutes ahead, is
  clamped to 0–200%, and calls the trend `rising` or `falling` at 1 point per minute.
  Samples are skipped when any active replica has stale or unknown metrics, so unknown
  load is never recorded as zero.
- Nothing is resumed, drained or probed from this view, and no routing or scaling
  decision reads the forecast. Pre-qualifying standbys and scale-up that rechecks
  evidence before resume are later slices.
- The history lives in the controller's memory: a restart starts the forecast over.
