# Workers in Drones: a worker is a place you chat in

Status: **built and checked end to end** (slices 1–5; see section 6). Terms: **ant-drones** is the GUI, **ant-worker** runs Codex on an
edge machine, **ant-queen** is this gateway. Builds on `worker-codex.md` and `worker-jobs.md`.

## 1. What is hard today

The Workers page is a second, smaller chat beside Drones' own:

- **Finding and starting**: open the Workers page, type a folder into a box, press Start session, and only then
  chat. Nothing is remembered: closing the page loses the session, and there is no list of past chats on a worker.
- **Chatting** (before this work): the worker's chat has none of the normal chat's parts (threads in the sidebar, history, the model
  picker, attachments, the work log, the side panel). It looks and behaves like a different app.
- **Jobs**: making, listing, running and reading jobs are all stacked under the worker list on the same page.

## 2. The idea

A worker is a **place**, like a project folder. It sits in the sidebar with the projects, its chats are listed under
it, and choosing one opens the **same chat** Drones has for a folder on this computer: the same messages, approvals,
work log and model picker. Only where the agent runs differs, and the header says so.

```
┌ Sidebar ───────────────────┐  ┌ Chat ────────────────────────────────────────────┐
│ Projects                   │  │ edge-jetson · /home/edge/ant-worker  ● Online    │
│  ▸ ant-queen               │  │ Runs on the worker, under your company's policy  │
│  ▾ ant                     │  │──────────────────────────────────────────────────│
│     Fix the build          │  │  (the normal chat: messages, approvals, log)     │
│ Workers                    │  │                                                  │
│  ▾ ⛁ edge-jetson  ● Online │  │                                                  │
│     Check the GPU temps    │  │                                                  │
│     Nightly report         │  │  ┌──────────────────────────────────────────┐   │
│     + New chat             │  │  │ What should the worker do?          Send │   │
│ ─────────────              │  │  └──────────────────────────────────────────┘   │
│ ⏱ Jobs                     │  └──────────────────────────────────────────────────┘
└────────────────────────────┘
```

- **Workers** is a section of the sidebar, listing the workers queen lets the person drive, each with its state
  (online, offline). Opening one shows its chats; **New chat** starts one in the worker's own folder (a folder on the
  worker can be chosen later, from the chat's header).
- A worker's chats are the threads in the person's Codex home on that worker, listed when the worker is opened, so
  they come back after Drones restarts.
- **Jobs** becomes a page of its own in the sidebar (beside Connectors and Schedules): all of the person's jobs on
  all their workers, with a job's runs and answers on its own panel, and the form in a dialog.
- The Workers page goes away.

What was built differs from the sketch in two small ways: the jobs entry is named **Worker jobs** (so it is not
mistaken for the Scheduled page, which runs tasks on this computer), and a worker's chat offers no folder picker.

## 3. Decisions proposed

| # | Question | Proposal |
|---|---|---|
| 1 | How does the chat reach a worker? | Drones' chat client (`lib/codex.ts`) is given a **transport**: this computer's Codex, or a session on a worker through queen. One client per place; the chat views do not change. |
| 2 | What may a worker session do? | The allow-list (`ant_codex::policy`, `WORKER_METHODS`) adds `thread/list`, `thread/read` and `thread/resume`, so past chats can be listed and opened, and `thread/name/set` and `thread/archive` so a chat can be renamed and put away (and `account/read`). `thread/resume` opens a thread, so the policy is applied and checked on it as on `thread/start`. Nothing that runs outside a thread (`command/exec`, `fs/*`, `config/*`) is added. |
| 3 | When is a worker session opened? | When a worker's chat is opened, and kept while Drones runs; one session per worker, its threads opened in it as needed. Closed when Drones quits or the person signs out. |
| 4 | Offline worker | It stays in the sidebar, greyed, with its chats from the last time; opening one says the worker is offline. |
| 5 | What the header says | The worker, the folder, online or not, and "runs on the worker, under your company's policy", so nobody mistakes it for this computer. |
| 6 | Features of the normal chat that need this computer | Opening a file, the terminal panel, Git changes, skills from this computer and Codex features settings are hidden for a worker's chat, not shown and broken. |

## 4. Slices

1. **Transport**: `lib/codex.ts` takes a transport; the local one is today's behaviour (a refactor, tests unchanged).
2. **Worker transport**: a Tauri command that sends any allowed request to a worker session and the worker's
   notifications as the client's events; the allow-list gains the three thread methods.
3. **Sidebar and chat**: the Workers section, a worker's chats, New chat, the header, hidden local-only features.
4. **Jobs page**: its own page, list, runs panel and form dialog; the Workers page removed.
5. **End to end** with the edge machine.

## 5. Open questions, and what was assumed

1. **Folder:** a worker's chat always uses the worker's own folder (no picker). A picker can be added when someone
   needs it; the worker's folder is the one place it is told to work in.
2. **Session lifetime:** one session per worker, kept while Drones runs. Revisit if the worker's 16-session limit is
   ever reached in practice.

## 6. What was checked

- **Slices 1–4:** type check, unit tests (the transport's notice routing, the places, the schedule form, the job
  draft) and Rust tests of the worker link; clippy clean. The chat and the Worker jobs page were tried in Drones
  against production.
- **Edge machine:** `edge-jetson` runs a worker built with the wider allow-list; a chat on it answered a whole turn
  from the sidebar.
- **Found on the way:** a worker session the chat opened could not answer an approval (the answer looked for a
  thread the chat's session never has); fixed with a test, and the Workers page's own commands were removed.
- **End to end (slice 5), tried in Drones against production:** a job made on the Worker jobs page and run with Run
  now ran on `edge-jetson` and completed with the agent's answer and its thread recorded; a worker's chat was
  renamed and archived from the sidebar.
