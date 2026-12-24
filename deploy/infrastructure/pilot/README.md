# Pilot bundle for one managed model service

What an operator installs on a Linux GPU machine so that Queen can start, stop and check one model service on it, and how to take it off again. See [the workflow plan](../../../docs/infrastructure-workflow-ux-plan.md) for the goals and [the infrastructure guide](../../../docs/infrastructure.md#commands-sent-to-a-machine) for what the controller does with it.

**Tested on one GB10 with TensorFold and on one RTX 5090 with vLLM.** On 23 and 24 December 2026 the unit, the polkit rule and the commands started, checked and stopped a real model on each; see the capability table. On the GB10, `nvidia-smi` listed the engine's process with its GPU UUID, also for an engine in a container, but gave no memory total. For another machine or engine, find out the same first.

| File | Installed as | Purpose |
|---|---|---|
| `check-prerequisites.sh` | not installed | Read-only report of what is missing |
| `queen-model@.service` | `/etc/systemd/system/` | One service per model |
| `model.env.example` | `/etc/queen/models/<service>.env` | Model, revision, port and GPUs of that service |
| `queen-model-ctl` | `/opt/queen/bin/`, with links | The only commands Queen can run |
| `50-queen-model.rules` | `/etc/polkit-1/rules.d/` | Lets the SSH account start and stop those units |
| `profile.*.example.json` | on the controller | Profiles for a GB10 and for a discrete GPU |
| `status.example.txt` | not installed | What `status-<service>` prints |

## Install

On the machine, as root, for a service named `coding`. Start with a machine and a pool that serve nobody.

1. Create the accounts `queen-infra` (SSH, no password, no sudo) and `queen-model` (runs the engine).
2. Write `/opt/queen/models/coding/run`: a script that reads the environment and ends with `exec <engine> …`, so the engine runs in the foreground inside the unit. A container started through a daemon does not: its processes belong to the daemon, the GPU check cannot see them and stop does not reach them.
3. Copy `model.env.example` to `/etc/queen/models/coding.env` and fill it in. `queen-infra` reads it, so it must not hold secrets.
4. Install the unit, the rule and the script, all owned by root and not writable by anyone else:

   ```sh
   install -D -m 0644 queen-model@.service /etc/systemd/system/queen-model@.service
   install -D -m 0644 50-queen-model.rules /etc/polkit-1/rules.d/50-queen-model.rules
   install -D -m 0755 queen-model-ctl /opt/queen/bin/queen-model-ctl
   for action in start stop status; do ln -s queen-model-ctl /opt/queen/bin/$action-coding; done
   systemd-analyze verify /etc/systemd/system/queen-model@.service
   systemctl daemon-reload
   ```

   The rule needs polkit 0.106 or later. Ubuntu 22.04 ships 0.105, which ignores it: `systemctl start` then fails with an authentication error, and the site has to grant the same permission its own way.

5. As `queen-infra`, run `/opt/queen/bin/status-coding`. It should print an inactive unit and no `gpu` line.
6. Run the prerequisite check as `queen-infra`:

   ```sh
   bash check-prerequisites.sh \
     --unit queen-model@coding.service \
     --start /opt/queen/bin/start-coding \
     --stop /opt/queen/bin/stop-coding \
     --model /srv/models/coding \
     --endpoint http://127.0.0.1:8000 \
     --model-id exact-model-id
   ```

   Each line is `ok`, `missing` (not there, or not given) or `failed` (there, but not usable). A stopped engine reports `failed` for `health`, `models` and `metrics`; that is expected before the first start. Set `ENGINE_API_KEY` in the environment when the engine needs a key. It is not printed or put on a command line.

On the controller:

1. Copy the profile example that matches the machine and replace the address, model ID, revision and GPU UUID. Take the UUID from the machine's page in the console or from `nvidia-smi -L`.
2. Validate it. This contacts nothing: `infrastructure -check -config /path/to/infra.json`
3. Restart the controller, register the profile in the console and start it there. Requests stay off until you activate it.

## First run on a machine

Check these from the machine itself, next to what the console shows. Stop if they differ.

1. While the engine runs, `status-coding` prints a `gpu` line for every GPU it uses, and only those.
2. A second start leaves the same `pid`.
3. Stop ends every process of the service and touches no other service.
4. With the wrong UUID in the profile, the start ends as failed and requests stay off.

Things the first machines showed:

- An engine in a container counts as another process on the GPU. Queen refuses to start a service until that container is stopped, and it does not stop it.
- TensorFold bound to a loopback address answers only when the request names that address. Set `engine_url` to a name the engine accepts, or the health check fails while the engine is fine.
- The unit hides home folders. When the engine or the model lives in one, show the unit only those folders, read only, in a drop-in for that service: `ProtectHome=tmpfs` and `BindReadOnlyPaths=…`. This worked with a vLLM installed in a home folder.
- vLLM holds the GPU in a child process, not in the unit's main process. `status-<service>` looks at the whole control group, so it reports the right GPU.
- The first vLLM start compiled its GPU kernels and took over two minutes; the next one took 18 seconds. Leave room for that in `load_timeout_seconds`.

## Uninstall

Drain and stop the service in the console, unregister its profile and remove it from the controller configuration. Then on the machine, as root:

```sh
systemctl stop queen-model@coding.service
rm /opt/queen/bin/start-coding /opt/queen/bin/stop-coding /opt/queen/bin/status-coding /etc/queen/models/coding.env
```

After the last service, also remove `/opt/queen/bin/queen-model-ctl`, the unit, the polkit rule and the two accounts, and run `systemctl daemon-reload`. Model files are never touched.

## Capability table

Fill in one row per machine and engine. Remove addresses, account names and keys from anything you attach. A row stays **Not tested** until it was checked on that machine; results from tests, mocks or browser fixtures do not count.

| Machine model | Engine and version | Driver | SSH and port | Service unit | Wrappers | Model files | Idle metrics | GPU processes visible | Rollback | Date | Result |
|---|---|---|---|---|---|---|---|---|---|---|---|
| DGX Spark / GB10, Ubuntu 24.04 | TensorFold 1.3.8, Qwen4-35B-A3B-FP8 | 580.142 | Passed on port 22, and on another port through a tunnel | Passed | Passed | Passed, mounted read only | Passed | Yes, by UUID | Drain after activation passed. Falling back to a second replica not tested | 2026-12-23 | Passed for one service on a test pool. The engine was reached through a tunnel |
| Linux with a discrete NVIDIA GPU: RTX 5090, Ubuntu 26.04 | vLLM 0.34.1rc1 nightly, Inkling-2-Mini | 595.84 | Passed on port 22 | Passed, with the drop-in above | Passed | Passed, mounted read only | Passed | Yes, by UUID | Drain after activation passed. Falling back to a second replica not tested | 2026-12-24 | Passed for one service on a test pool, with Queen built from the fix that counts thinking as output. The engine was reached through a tunnel |

## Test the scripts

In a disposable container, from this directory: `tests/queen-model-ctl_test.sh` as root and `tests/check-prerequisites_test.sh` as an ordinary user. Both use stand-ins for the machine's commands.
