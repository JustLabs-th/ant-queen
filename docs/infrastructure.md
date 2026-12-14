# Infrastructure monitoring (P0, opt-in)

Read-only GPU fleet monitoring, independent of Queen's inference path. This is the first native implementation inspired by [SparkMan](https://github.com/umzcio/SparkMan) (Apache-2.0); it does not include SparkMan's code or assets. No database migration, provider changes, inference routing, reboot, sudo, deployment or automatic benchmark is introduced.

## Components

- `cmd/infrastructure`: optional standalone Go process, Linux SSH collection, per-node snapshots in memory.
- `internal/infrastructure`: GB10 unified memory versus discrete NVIDIA VRAM, CPU utilization from two /proc/stat readings, RAM, GPU utilization/temperature/power, optional vLLM /health and /metrics.
- Queen serves `GET /admin/api/infrastructure/nodes` only behind the existing Admin/Owner authorization. Browser never accesses the collector directly.
- The Admin console includes a read-only Infrastructure page. If the collector is not configured the page displays a disabled state. The existing gateway continues to serve inference independently.

## Run locally (Linux management host)

1. Configure a dedicated unprivileged SSH account on each Linux GPU node, with a dedicated key and verified host keys. The collector does not accept host keys automatically and does not use sudo. Restrict the account to read-only monitoring commands using your site's SSH policy. Ensure `ssh` is installed on the collector host and `nvidia-smi` is available on the nodes.
2. Copy `configs/infrastructure.example.json` to an operator-owned file outside the repo. Replace documentation IPs with real hosts; `kind: gb10` for DGX Spark, `kind: nvidia` for a discrete RTX GPU. `engine_url` is optional and must be the server origin (no /v1 suffix). The current probe expects private unauthenticated /health and /metrics; keep those inaccessible to untrusted clients.
3. Set the same securely generated secret of at least 32 characters in the environment of both processes: `QUEEN_INFRASTRUCTURE_TOKEN`. Do not commit it. Example generation: `openssl rand -hex 32`.
4. From the repo, run `go run ./cmd/infrastructure -config /path/to/infra.json`. The listener defaults to loopback port 4190.
5. Start Queen with `QUEEN_INFRASTRUCTURE_URL=http://127.0.0.1:4190` and the shared token in its environment. If Queen is containerized, use a separately reachable internal TLS endpoint or deploy the collector within a trusted private container network; localhost inside a container is not the host. Configure both process environments explicitly. For the development Compose stack, set the two variables in the operator environment or .env and add `-f deploy/compose.infrastructure.yaml` after `-f deploy/compose.yaml` in the existing Compose command. The override only passes environment variables to the gateway; it does not start the collector, expose ports, or change the default stack.
6. Open Admin > Infrastructure. Viewing a node is read-only. Missing GPU metrics are rendered as unavailable rather than zero.

Only expose the collector to Queen. Use TLS (e.g. a trusted internal reverse proxy) across hosts because the service token is otherwise unencrypted. Rotate the token independently from inference keys, and use OIDC for Queen when others can reach the console. The collector does not use Queen's database, API keys, or Codex workers.

## Limits

- Works with Linux hosts over SSH; Windows RTX hosts require a future platform adapter. No live machine or hardware compatibility test is implied.
- Unified memory uses system MemTotal / MemAvailable rather than adding GPU VRAM. Unsupported GPU fields may be null.
- Poll loops run independently approximately every five seconds after the prior sample finishes, with per-node timeouts and a maximum of eight concurrent collections. Old snapshots are marked stale after 45 seconds (long delays can occur with many unreachable nodes). Data is not retained across restarts; no historical series yet.
- Prometheus metric names vary by vLLM version; recognized running/waiting/total generated tokens and KV cache gauges are optional. Only simple metric samples are parsed.
- Deployment, automatic discovery, routing/replicas, historical telemetry, alerts, diagnostics, benchmark and maintenance features remain subsequent work. In particular, Queen's gateway shutdown drain is not equivalent to draining a model replica.

## Verification

`go test ./internal/infrastructure ./internal/transport/http`, `go vet ./...`, and `go build ./cmd/...`. In web run `pnpm format:check && pnpm typecheck && pnpm build`. Then verify the disabled, pending, online, offline and degraded states against a test node. The default gateway workflow runs automated checks on pushes.
