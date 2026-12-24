# Recovering a managed model service

What to do when a start, stop or drain does not end as expected. It covers services that Queen starts through [approved profiles](infrastructure.md#commands-sent-to-a-machine) and assumes the commands of the [pilot bundle](../deploy/infrastructure/pilot/README.md) for a service named `coding`.

**Partly rehearsed.** The drills at the end say what was tried on a real machine. Fill in the rest before relying on this page.

## Rules that always apply

- Look first. Queen never repeats a command by itself, so do not repeat one either until you know what the first one did.
- Requests off is the safe state. A service that runs without requests harms nobody.
- **Do not restart the controller to clear a problem.** Every request to a pool passes through it, so a restart cuts all of them, and afterwards every replica of every pool is drained until an owner resumes it.
- Never delete the operation journal to get rid of an `unknown` operation. Settle it in the console.

## Look at the service

1. Console: **Operations → Service commands** shows the last command, its state and what the machine reported.
2. Machine: `/opt/queen/bin/status-coding` prints the unit, process, revision and GPUs. `journalctl -u queen-model@coding` has the engine's own log.
3. One request: open it in **Requests**, tab **Attempts**. It names the replica, the machine, the command that started the service and the GPUs, when each is known.

## What you see and what to do

| What you see | What it means | What to do |
|---|---|---|
| Outcome unknown | The answer was lost after the command was sent | Wait for two readings, or press **Recheck status**. If it stays unknown, run `status-coding` on the machine, then choose **I checked the machine**. Neither button sends a command |
| Placement mismatch, or the wrong model revision | The service runs, but not as its profile approves. Requests stay off | Drain it if it is active. Correct the environment file on the machine or the profile on the controller, stop the service, then start it again |
| A GPU is in use by another process | Queen sent nothing and stopped nothing | Find the owner of that work first. Use another profile, or start again once the GPU is free |
| Engine busy, or idle unknown, when stopping | Requests are still running, or the metrics are missing | Wait for the running requests. If the metrics are missing, check the engine's `/metrics` from the controller. Queen will not stop it before then |
| Machine unreachable | Queen cannot read the machine, so it sends no command | Drain the replica in the console; this needs no connection. Repair the network or SSH, and check the service before resuming |
| SSH identity changed | The host key is not the pinned one | Do not accept the new key from Queen. Confirm the fingerprint with the machine's administrator over another channel |
| The start ended as failed | The service was left as it is. It may still be loading or running | Read its log. Stop it from the console, or on the machine when Queen refuses, before starting again |

## Take a bad service out

1. **Drain** it, or use **Rollback routing** in the activation page when it was activated there. Requests that are running finish; new ones go elsewhere.
2. If it is the last replica that can serve its model, Queen asks for an explicit yes to the downtime. Bring another replica into service first when you can.
3. Check that the replica to fall back on is active and ready, then send one request through its alias in the Playground.
4. Stop the service only after it is drained and idle. A rollback after activation leaves the engine running, and Queen does not stop an engine it cannot start.

## Stop new commands

Use this when a command reached the wrong machine or GPU, or ran twice.

1. **Operations → Cluster → Cordon** the machine. Start, restart and resume are then refused there. Stop and drain still work. A cordon is refused when other machines cannot take over its models, and a controller restart clears it.
2. To block every command to one service whatever the console shows, remove its links on the machine: `rm /opt/queen/bin/start-coding /opt/queen/bin/stop-coding`. The next command then fails without touching the service.
3. Keep the operation journal and the service's log. They are the evidence of what was sent.

## After a controller restart

1. Every replica is drained, and operations that were running are `unknown`. No command is repeated.
2. Settle the unknown operations first.
3. For each service that should take requests: compare the machine's report with its profile, then resume or activate it. Start with one replica per model.
4. Send one request per alias in the Playground.

If the controller does not start, its log says what it refuses. Copy that file aside and restore the copy from before the change. `infrastructure -check -config /path/to/infra.json` validates the configuration without contacting anything. Start without the journal only as a last resort, and only after checking every service on its machine: Queen has then forgotten which commands were still open.

## Going back a version

- Copy the controller's configuration, node registry, deployment registry, routing settings and operation journal before each change, while the controller is stopped. Restore them together.
- An older gateway works with the newer database: the column that records which replica answered is optional.
- Update the controller before the gateway. An older controller refuses a rollback that carries the yes to downtime, and it does not say which replica answered.
- Going back starts nothing, stops nothing and turns no requests on.

## Drills

Do these on a machine and a pool that serve nobody. A result from a test, a mock or a stand-in does not count.

| Drill | Expected | Date and machine | Result |
|---|---|---|---|
| Lose the answer of a start after it reached the machine | Outcome unknown, one process on the machine, no second start | 2026-12-23, GB10 with TensorFold; 2026-12-24, RTX 5090 with vLLM | Passed. The answer was dropped at the controller; no cable was pulled |
| Restart the controller while the model loads | Drained, the same operation is still listed, nothing sent again | 2026-12-23, GB10 with TensorFold; 2026-12-24, RTX 5090 with vLLM | Passed |
| Drain while a long answer streams | The answer finishes, no new request arrives | 2026-12-23, GB10 with TensorFold; 2026-12-24, RTX 5090 with vLLM | Passed |
| Stop while the engine is busy, then with its metrics blocked | Refused both times | 2026-12-23, GB10 with TensorFold; 2026-12-24, RTX 5090 with vLLM | Passed |
| Activate, then roll back to the previous replica | The alias answers from the previous replica | | Not rehearsed |
| Cancel after **Use existing drained engine** | The engine keeps running | 2026-12-23, GB10 with TensorFold | Passed |
| Recover from an unknown outcome with this page only | Done by someone who did not write it | | Not rehearsed |
