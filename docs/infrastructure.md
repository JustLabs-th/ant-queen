# Infrastructure monitoring and model replicas (P0–P2, opt-in)

P0 provides read-only GPU fleet monitoring independent of Queen's inference path. P1 adds optional model discovery, replica routing, and controlled deployment lifecycle. This is the first native implementation inspired by [SparkMan](https://github.com/umzcio/SparkMan) (Apache-2.0); it does not include SparkMan's code or assets. No database migration, change to existing providers, reboot, sudo, or automatic benchmark is introduced. A provider must be explicitly configured to use an optional replica pool.

## Components

- `cmd/infrastructure`: optional standalone Go process, Linux SSH collection, per-node snapshots in memory.
- `internal/infrastructure`: GB10 unified memory versus discrete NVIDIA VRAM, CPU utilization from two /proc/stat readings, RAM, GPU utilization/temperature/power, optional engine health and metrics.
- Queen serves `GET /admin/api/infrastructure/nodes` only behind the existing Admin/Owner authorization. Browser never accesses the collector directly.
- The Admin console includes an Infrastructure page; P0 monitoring remains read-only. If the collector is not configured the page displays a disabled state. The existing gateway continues to serve inference independently.

## Run locally (Linux management host)

1. Configure a dedicated unprivileged SSH account on each Linux GPU node, with a dedicated key and verified host keys. The collector does not accept host keys automatically and does not use sudo. Restrict the account to read-only monitoring commands using your site's SSH policy. Ensure `ssh` is installed on the collector host and `nvidia-smi` is available on the nodes.
2. Copy `configs/infrastructure.example.json` to an operator-owned file outside the repo. Replace documentation IPs with real hosts; `kind: gb10` for DGX Spark, `kind: nvidia` for a discrete RTX GPU. `engine_url` is optional and must be the server origin (no /v1 suffix). Set optional node `api_key_env` for authenticated probes; keep engine endpoints inaccessible to untrusted clients.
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
