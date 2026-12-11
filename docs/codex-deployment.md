# Deploying the Drones policy to machines (for IT)

Two files: `requirements.toml` (below) makes Codex refuse anything looser than the Drones policy; `queen.toml` (last
section) tells ant-drones and ant-worker where Ant Queen is.

Drones applies the published Drones policy each time it starts Codex. Someone who runs Codex by hand on the same
machine bypasses Drones. A machine-level `requirements.toml` closes that gap: Codex itself refuses any sandbox,
approval policy, web search mode or command that the file does not allow, whoever starts it. It is tier 2 in
`docs/codex-policy.md`, section 6.

## Get the file

An Owner opens **Settings → Drones Policy → Export for IT** and selects **Build requirements.toml**. The section
appears once a Drones policy is published. The same file is served at `GET /admin/api/settings/codex-requirements`
(Owner only, JSON with `toml` and `requirements`). Export again after every publish: the file is built from the
release that is active now.

What it holds:

| Key | Value |
|---|---|
| `allowed_sandbox_modes` | `read-only`, plus `workspace-write` when the company or a role that gives tools uses it |
| `allowed_approval_policies` | The release's approval policy (in v1 every role uses the company's) |
| `allowed_web_search_modes` | Every mode up to the loosest that anyone's effective policy uses |
| `[rules] prefix_rules` | The company's `forbidden` and `prompt` command rules |

What it cannot hold is listed in the file's comments: writable folders, the network switch, whether commands are
on, instructions, `allow` rules (Codex refuses `allow` in requirements), and a role's own command rules (they bind
only that role's people). Drones keeps setting those at launch.

## Deploy it

| System | Path |
|---|---|
| Windows | `%ProgramData%\OpenAI\Codex\requirements.toml` |
| Linux, macOS | `/etc/codex/requirements.toml` |

Codex reads one machine file. If the machine already has one (for example with company hooks), merge the exported
keys into it instead of replacing it, so its hooks stay. Where both files set a key, keep the stricter value and
check it still allows the Drones policy (next section).

Deploy it with your device management, writable only by administrators. A `requirements.toml` in a person's own
Codex home is not enforced (`docs/codex-policy.md`, Step 0 QC record).

## Check it

Before any thread, Drones reads the machine's requirements. If they do not allow the policy's approval policy,
Drones refuses to start and names the allowed values. If the machine makes a thread stricter than Queen asked (a
read-only sandbox, no network), Drones proceeds and says so in the chat. If it makes it looser, Drones stops. So a
machine file that is stricter than the export is safe; one that does not allow the published approval policy stops
Drones on that machine until IT or the Owner changes one of them.

## Where Ant Queen is: queen.toml

ant-drones and ant-worker read Ant Queen's address from a machine file, so a new domain, or another company's
Ant Queen, needs no new build of ant-drones and no new enrollment of a worker. An Owner selects **Build queen.toml**
under **Export for IT** (also `GET /admin/api/settings/queen-file`, Owner only). It holds one key, Ant Queen's
`public_url`:

```toml
url = "https://ant-queen.example"
```

| System | Path |
|---|---|
| Windows | `%ProgramData%\Ant\queen.toml` |
| macOS | `/Library/Application Support/Ant/queen.toml` |
| Linux | `/etc/ant/queen.toml` |

- **ant-drones** uses it instead of the address it was built with (`ANT_COMPANY_GATEWAY` in `scripts/company.env`),
  which stays the fallback for a machine without the file. A variable `ANT_COMPANY_GATEWAY` set when it runs still
  wins, for development. A file that cannot be used stops it with the reason, rather than falling back to the
  built-in address, which may be the old one.
- **ant-worker** reaches Ant Queen there instead of the address it enrolled with, and keeps its identity.
  `ant-worker enroll` takes the address from the file when `--server` is not given.
- The address must be the one machines reach Ant Queen at, with HTTPS: Ant Queen names its sign-in endpoints on
  `public_url`, and ant-drones refuses ones on another host.

Deploy it writable only by administrators: whoever can change it decides which Ant Queen people sign in to.
