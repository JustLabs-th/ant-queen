# Pilot machine check (P0)

`check-prerequisites.sh` reports whether a Linux GPU machine is prepared for a model service that Queen may start and stop. It only reads. It does not install, start, stop or change anything, and it sends nothing except requests to the engine origin you name.

This is the first step of [the workflow plan](../../../docs/infrastructure-workflow-ux-plan.md). The unit template, the start, stop and status wrappers and the example profiles belong to P2 and are not here yet: they depend on what this check finds on the pilot machines.

## Run it

Copy the script to the machine and run it as the account the infrastructure controller logs in with, so that its permissions are the ones being checked:

```sh
bash check-prerequisites.sh \
  --unit model-coding.service \
  --start /opt/queen/bin/start-coding \
  --stop /opt/queen/bin/stop-coding \
  --model /srv/models/coding \
  --endpoint http://127.0.0.1:8000 \
  --model-id exact-model-id
```

Set `ENGINE_API_KEY` in the environment when the engine needs a key. It is not printed or put on a command line.

Each line is `ok`, `missing` (not there, or not given) or `failed` (there, but not usable). The exit status is 0 only when every line is `ok`. A stopped engine reports `failed` for `health`, `models` and `metrics`; that is expected before the first start.

## What it cannot tell

- Whether the controller can reach the machine. Check that from the controller: the machine's page in **Infrastructure → Machines & engines** shows it, using the same address, port, account and pinned host key that a start command would use.
- Which GPU the service uses, or whether the model revision is the approved one.
- Whether starting twice creates two processes, or stopping affects only that service.

## Capability table

Fill in one row per machine and engine. Remove addresses, account names and keys from anything you attach. A row stays **Not tested** until it was checked on that machine; results from tests, mocks or browser fixtures do not count.

| Machine model | Engine and version | Driver | SSH and port | Service unit | Wrappers | Model files | Idle metrics | Rollback | Date | Result |
|---|---|---|---|---|---|---|---|---|---|---|
| DGX Spark / GB10 | | | | | | | | | | Not tested |
| Linux with a discrete NVIDIA GPU | | | | | | | | | | Not tested |

## Test the script

In a disposable Linux environment, as an ordinary user: `bash check-prerequisites_test.sh`. It uses stand-ins for `nvidia-smi`, `systemctl` and `curl`.
