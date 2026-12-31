# pm2

A PM2-inspired process manager written in Go. Manages long-running processes with automatic restart, cron-based scheduling, a live TUI dashboard, a system activity monitor, and OS startup integration.

## Install

```bash
git clone https://github.com/bizshuk/pm2
cd pm2
go build -o /usr/local/bin/pm2 .
```

State directory: `~/.config/pm2/` (created automatically on first run)

---

## Commands

### Root command short aliases

`pm2 gpu` and `pm2 web` have no short alias.

| Canonical command | Short alias |
| ----------------- | ----------- |
| `pm2 wizard` | `pm2 w` |
| `pm2 save` | `pm2 s` |
| `pm2 resurrect` | `pm2 r` |
| `pm2 task` | `pm2 t` |
| `pm2 daemon` | `pm2 d` |
| `pm2 monitor` | `pm2 m` |
| `pm2 list` | `pm2 l` |

Namespace aliases retain their subcommands: for example, `pm2 t restart api`
is the short form of `pm2 task restart api`, and `pm2 d status` is the short
form of `pm2 daemon status`.

### `pm2 config`

Inspect the merged application configuration or update one of the configuration files managed by `gosdk/cmd`.

```bash
pm2 config
pm2 config --source
pm2 config --update server.host=0.0.0.0
pm2 config --delete server.host
pm2 config --file config.yaml --update server.port=8080
```

Writes target `~/.config/pm2/` by default; use `--local` to target the current working directory. The default mutation file is `settings.local.json`. This command manages application-level SDK configuration, while process definitions remain in `ecosystem.config.js` or `ecosystem.config.json`.

---

### `pm2 start` / `pm2 daemon start`

Start the PM2 daemon. The top-level command is the short form:

```bash
pm2 start                    # same as: pm2 daemon start
pm2 start --foreground       # same as: pm2 daemon start --foreground
```

### `pm2 task start` / `pm2 apply`

Run tasks from an ecosystem config file or remote GitHub repository. When no
target is given, `ecosystem.config.js` in the current directory is used.
`pm2 apply` is the explicitly supported short alias.

```bash
pm2 task start [ecosystem.config.js|ecosystem.config.json|owner/repo] [flags]
pm2 apply [ecosystem.config.js|ecosystem.config.json|owner/repo] [flags]

Flags:
      --all            run optional apps instead of registering them paused
      --delete         delete every task declared by the ecosystem file
      --single         choose and apply exactly one app
      --with strings   run named optional apps instead of registering them paused
      --follow-optional  ignore registered tasks' paused state and apply each app's optional setting
```

```bash
pm2 task start ./ecosystem.config.json
pm2 apply ./ecosystem.config.json
pm2 apply --single
pm2 task start ./ecosystem.config.js
pm2 task start owner/repo
```

`pm2 apply --single` reads the current `./ecosystem.config.js`, shows its apps,
and applies only the selected app. The selected app starts active even when it
has `optional: true`; all other apps are left untouched. `--single` cannot be
combined with `--all` or `--with`.

`--delete` is the teardown counterpart of the same command: it loads the same
ecosystem file (default `./ecosystem.config.js`) and deletes every task the file
declares, addressing each one by its exact `namespace:name` key so a same-named
task from another ecosystem file is never touched. Apps the daemon does not know
are reported as `skipped` and the sweep continues; the command fails only when
no declared task was registered at all. `--delete` cannot be combined with
`--all`, `--with`, or `--single`.

```bash
pm2 apply --delete                              # tear down ./ecosystem.config.js
pm2 task start ./ecosystem.config.json --delete # canonical form, explicit file
```

Process identity is `name + script path`. Re-starting with the same name and script replaces the existing process. Re-starting with the same name but a different script returns an error — use `pm2 task delete` first.

An ecosystem app with `optional: true` is always registered, but starts in
`paused` state by default. It has no child process or active cron schedule until
resumed. Use `--all` to start every optional app immediately, or `--with
<name>` to start selected optional apps:

```bash
pm2 task start ./ecosystem.config.js                 # optional apps register paused
pm2 task resume default:planner                      # activate one registered app
pm2 task start ./ecosystem.config.js --with planner # start one optional app now
pm2 task start ./ecosystem.config.js --all           # start every optional app now
```

Re-applying a file keeps each already-registered task's paused or active state
and updates everything else (script, args, env, cron, ...) from the file. A
task you paused stays paused, an optional task you resumed stays running.
`--all` and `--with` only decide how *new* optional apps register. Pass
`--follow-optional` to discard the current states and apply every app's
`optional` setting again (combinable with `--all` / `--with`):

```bash
pm2 apply --follow-optional   # required apps start, optional apps go back to paused
```

---

### `pm2 task` / `pm2 t`

The task namespace is the canonical home for task lifecycle commands:

| Canonical command | Short alias | Purpose |
| ----------------- | ----------- | ------- |
| `pm2 task start <config>` | `pm2 t start <config>`; `pm2 apply <config>` | Register and start tasks |
| `pm2 task restart <target>` | `pm2 t restart <target>` | Restart a task, or re-run a subtask and its downstream |
| `pm2 task stop <target>` | `pm2 t stop <target>` | Stop a task (or the run a subtask belongs to) |
| `pm2 task pause <target>` | `pm2 t pause <target>` | Pause a task and its cron schedule, or hold a subtask |
| `pm2 task resume <target>` | `pm2 t resume <target>` | Resume a paused task or subtask |
| `pm2 task delete <target>` | `pm2 t delete <target>` | Delete a task |
| `pm2 task runs [task]` | `pm2 t runs [task]` | Past runs of tasks with subtasks (reads the journal) |
| `pm2 task show <run-id>` | `pm2 t show <run-id>` | One run and its subtasks (reads the journal) |

`pm2 t` aliases the task namespace. Only `pm2 apply` is a standalone task
action alias registered at the root.

Every lifecycle verb takes any task. A `<target>` is a name, `namespace:name`,
a numeric ID (script tasks only), a namespace, `all` (every task of both
kinds), or a subtask by its full name `namespace:task/subtask` — nested
subtasks continue the path (`ci:Build - Daily/test/unit`). Task keys are
unique across both kinds, so a full name always addresses one thing; a bare
name that both kinds answer to is an error, never a guess.

---

### `pm2 task stop`

Stop a task by name or stop all.

```bash
pm2 task stop <name>
pm2 task stop all
```

Sends `SIGTERM`; escalates to `SIGKILL` after 5 seconds. A deliberately stopped process is never auto-restarted.

The daemon itself keeps running — to stop it, use `pm2 daemon kill` (see below).

---

### `pm2 daemon` / `pm2 d` — manage the daemon

The daemon is the long-running process that owns the socket, the registry, and the cron scheduler:

```bash
pm2 start                  # short form of pm2 daemon start
pm2 d start                # namespace short alias
pm2 daemon start           # spawn the daemon (background by default)
pm2 daemon start --foreground   # run in foreground (blocking; Ctrl+C stops it)
pm2 daemon kill            # gracefully stop every process, then exit the daemon
```

Bare `pm2 daemon` (no subcommand) errors out — pick a verb. The internal auto-start paths (`pm2 task start` on a fresh install) call `pm2 daemon start --foreground` via `exec`, so the verb is always present in argv.

#### `stop` vs `daemon kill` — which one do I want?

These two look similar but operate on different layers of the system:

| Aspect | `pm2 task stop <name\|id\|all>` | `pm2 daemon kill` |
| ------ | -------------------------- | ----------------- |
| Operates on | a managed process | the daemon itself |
| Daemon afterwards | still running, still accepting RPC | exited (process count drops to zero) |
| Signal path | `executor.Stop` → SIGTERM → 5 s → SIGKILL (same path) | same path, applied to every mp, then `os.Exit(0)` |
| Restartability | re-launchable with `pm2 task start` | requires `pm2 daemon start` to bring it back |
| When the daemon is unreachable | error: cannot dial socket | idempotent: prints "PM2 daemon is not running." and returns nil |

> **Removed in this revision:** the legacy top-level `pm2 kill` command has been deleted. It was always equivalent to `pm2 daemon kill` plus a `Deprecated:` marker; the canonical entry point is now exclusively under the `daemon` group. Scripts calling `pm2 kill` will see `Error: unknown command "kill" for "pm2"`.

---

### `pm2 task restart`

A script task stops and re-launches immediately, preserving all config
including `cron_restart`. A task with subtasks stops its run in flight and
starts a new run of every subtask. A subtask stops the run in flight (if any)
and starts a new run in which that subtask — every subtask inside it, for a
group — and everything downstream of it run again; every other subtask that
succeeded is carried over, and whatever else was left unfinished runs too.
There is no separate retry: restarting the subtask that failed is the retry.

```bash
pm2 task restart <name>
pm2 task restart all
pm2 task restart "ci:Build - Daily" --wait            # block, print the run, exit 1 unless it succeeded
pm2 task restart "ci:Build - Daily/test/unit"         # re-run one subtask and its downstream
```

`--wait` applies to a task with subtasks (or a subtask of one): it holds until
the run finishes and makes the exit code the run's outcome, which is what a CI
step keys off. A subtask restart of a paused subtask is refused — resume it
first.

---

### `pm2 task delete`

Stop and remove from the task list. A task with subtasks has its run in
flight stopped first. A subtask cannot be deleted — it is part of its task's
definition; delete the task, or remove the subtask from the file and apply.

```bash
pm2 task delete <name>
pm2 task delete all
```

Does not affect `~/.config/pm2/dump.json`.

---

### `pm2 list` / `pm2 l` / `pm2 ls` / `pm2 status`

Print one non-interactive process snapshot using the bordered, status-coloured
table formerly shown by the wide `pm2 m` view.

```bash
pm2 list
pm2 l                 # short alias
pm2 list --no-color   # plain output for logs and pipelines
```

The table keeps runtime columns such as ID, namespace, PID, uptime, restart
count, status, CPU, and memory. Optional metadata columns are removed on narrow
terminals. Tasks with subtasks follow in a second table: namespace, name,
subtask count, cron, state, and last run.

---

### `pm2 logs`

Continuously stream managed application logs. The optional target may be an
application name, ID, namespace, or `namespace:name`; without a target, all
managed applications are followed.

```bash
pm2 logs
pm2 logs api
pm2 logs production:api
```

Each emitted line uses this format:

```text
[YYYY-MM-DD HH:MM:SS] app_name | escaped_log
```

stdout log entries go to command stdout and stderr log entries go to command
stderr. Streaming starts at each current file's end, follows file replacement
or truncation, and continues until `Ctrl+C`. Managed output uses visible
Go-style escapes: for example newline is `\n`, tab is `\t`, and ANSI escape is
`\x1b`. PM2 owns the physical newline that separates stored log records.

External Go services can consume the same typed stream through
`logfile.Follow(ctx, sources)`, which returns receive-only `Entry` and error
channels. Each `Entry` includes `Time`, `AppName`, `Stream`, and `Message`;
`Entry.String()` produces the terminal format above.

Managed stdout and stderr lines use a `[YYYY-MM-DD HH:MM:SS]` prefix. Every
task writes to `~/.config/pm2/tasks/logs/<task-name>.log` and
`<task-name>.err`; older leading date blocks move to
`<task-name>.<YYYY-MM-DD>.log` and `<task-name>.<YYYY-MM-DD>.err` beside them.
The path is derived from the task name and cannot be overridden.

---

### `pm2 logs monitor` / `pm2 logs m`

Browse and delete every log file under `~/.config/pm2/tasks/logs`, whether or
not a task for it is registered with the daemon. Files are grouped by task
name, so `api.log`, `api.err` and `api.<YYYY-MM-DD>.log` appear as one entry.
The listing comes from the filesystem, so logs belonging to stopped, deleted,
or never-registered tasks are all included, and the browser works with the
daemon down.

The optional argument names a task; it starts selected and expanded.

```bash
pm2 logs monitor
pm2 logs m vidnote
```

```text
Tree Explorer (left) │ Log Viewer (right)
```

- Application rows show the directory name, file count, and total size; an
  application with no log files is omitted.
- Current log files use the `🔶` marker; dated archives are listed after them,
  newest first.
- With Tree focus, `↑` / `↓` or `j` / `k` moves through application/file rows.
- `→`: expand an application or load and focus its selected log file.
- `Enter`: load the selected Tree file and focus the right-hand Viewer.
- With Viewer focus, `↑` / `↓` or `j` / `k` moves through log lines.
- `←`: return focus to the Tree, or collapse the selected Tree branch.
- `PageUp` / `PageDown`: move one visible page in the Log Viewer.
- `d`: on a Tree file row, request deletion; only explicit `y` deletes it
  (`n` / `Esc` cancels).
- `q`: quit.

The loaded log remains visible when focus returns to the Tree. Deletion is
intentionally unavailable while the Log Viewer has focus.

---

### `pm2 monitor` / `pm2 m`

Open the interactive two-pane process detail and log dashboard. Refreshes every
2 seconds. `pm2 m` opens this view directly; there is no `-d` / `--detail`
flag.

```bash
pm2 m
```

```text
pm2 monitor  4 processes · 10:24:51
──────────────────────┬────────────────────────────────────────
 PROCESSES            │ DETAIL — api
                      │
 ● api         3d2h   │ script    /home/user/myapp/bin/server
 ● worker-0    1d4h   │ cwd       /home/user/myapp
 ◌ worker-1    0s     │ status    online
 ○ nightly     —      │ uptime    3 days  14:22:11
                      │ started   2026-06-09  19:31:04
                      │ restarts  0 / 15 max
                      │ cron      0 3 * * *  →  next 06-13 03:00
                      │ stdout    ~/.config/pm2/tasks/logs/api.log
                      │ stderr    ~/.config/pm2/tasks/logs/api.err
                      ├────────────────────────────────────────
                      │ LOGS — api
                      │ [2026-06-12 10:00:01] server listening on :8080
                      │ [2026-06-12 10:24:51] GET /api/health 200 4ms
──────────────────────┴────────────────────────────────────────
 ↑↓/jk navigate  │  r restart  │  s stop  │  d delete  │  q quit
```

---

### `pm2 taskmanager` (alias: `pm2 tm`)

Open the system activity monitor. Where `pm2 monitor` answers "what are my
managed applications doing", `pm2 taskmanager` answers "what is this machine
doing, and which part of it is mine".

The top panel is whole-machine: CPU (with user/system split and load
average), memory (used, available and swap), network throughput, and disk
I/O with filesystem capacity. Below it, a selectable list of pm2 tasks —
or, with `a`, every process on the machine. The right pane breaks the
selection down into the sub-processes it spawned and the ports its whole
tree listens on.

The daemon is optional: without one the machine panel and the process list
still work, and only the task list is empty.

```bash
pm2 taskmanager # short alias: pm2 tm
```

```text
 pm2 taskmanager  workstation · 10 cores · up 12h 6m · 737 procs (3 running) · 16:16:30
 cpu   ███████░░░░░░░░░░░  38.0%  user 15.0  sys 23.0  ·  load 4.25 6.80 8.22  ·  10 cores
 mem   ██████████████████  98.7%  15.8gb of 16.0gb  ·  3.1gb available  ·  swap 10.7gb / 12.0gb
 net                      ⇣ 1.2mb/s   ⇡ 0.4mb/s  on en0  ·  2.9gb in / 1.0gb out since boot
 disk                     ⇅ 43.3mb/s  4411 io/s  ·  / 11.7gb/228.3gb 5%
 PM2 TASKS (18)                       │ DETAIL — SERVICE:API
 ● api                  20.0%   4.0mb │ status           online
 ● worker               12.1%  88.2mb │ pid              1978
 ⏸ nightly               0.0%      0b │ uptime           3 days  14:22:11
                                      │ cpu              2.0%   tree 20.0%
                                      │ memory           1.0mb   tree 4.0mb
                                      │ SUB-PROCESSES (1)
                                      │   2001   18.0%     3.0mb  /bin/worker
                                      │ LISTENING PORTS (1)
                                      │ tcp   0.0.0.0:8080            pid 2001
 ↑↓ / jk navigate  │  a all processes  │  s sort: cpu  │  d stop task  │  q quit
```

Keys: `↑↓` / `jk` navigate, `PgUp` / `PgDn` page, `g` / `G` jump to
top / bottom, `a` toggle between pm2 tasks and every OS process, `s` cycle
the sort order (cpu → memory → name), `d` stop or kill the selected row,
`q` quit.

`d` asks before it acts — `y` confirms, `n` / `Esc` cancels — and what it
does follows the list you are looking at. On a pm2 task it asks the daemon
to stop it, so the auto-restart loop does not simply bring it back. On an
OS process it sends one `SIGTERM` to that PID. It refuses a task that is
not running, PID 1, and the taskmanager's own process, saying so on the
footer; the outcome of a real one appears there too until the list catches
up.

On macOS, memory "used" follows the platform's own definition — everything
that is not free or speculative — so a healthy Mac reads near 99%. The
available figure beside it is the headroom that actually exists.

---

### `pm2 taskmanager emit`

Write one complete detection per interval instead of drawing it: host
resources, filesystem usage, and every managed task with its sub-processes
and listening ports. Each record is self-contained, so a consumer that
misses one loses a sample rather than falling out of sync.

```bash
pm2 taskmanager emit --interval 30s                       # NDJSON on stdout
pm2 taskmanager emit --interval 1m --format text --out ~/.config/pm2/logs/dashboard.log
pm2 taskmanager emit --count 1 | jq '.system.cpu'         # one-shot probe
```

| Flag         | Default | Meaning                                            |
| ------------ | ------- | -------------------------------------------------- |
| `--interval` | `30s`   | Period between snapshots                           |
| `--count`    | `0`     | Stop after N snapshots; 0 runs until interrupted   |
| `--out`      | stdout  | Append to this file instead of stdout              |
| `--format`   | `json`  | `json` (newline-delimited) or `text` (key=value)   |

The first snapshot is written immediately, then one per interval. `json`
emits one object per line for `jq` or a log shipper; `text` emits
`[YYYY-MM-DD HH:MM:SS] scope=… key=value` lines matching the managed-log
prefix, so it reads naturally when tailed alongside application logs.

The daemon is never auto-started: a task list that cannot be read is
reported in the snapshot's `errors` field and the machine readings still
ship.

---

### `pm2 save` / `pm2 s`

Persist the current process list to `~/.config/pm2/dump.json`.

```bash
pm2 save
pm2 s
```

Every task operation saves automatically — `start` / `apply`, `restart`,
`stop`, `pause`, `resume`, `delete`, including `pm2 apply --delete`. `dump.json`
therefore already matches the last thing you did, so a daemon restart right
afterwards will not resurrect a deleted task, forget a newly added one, or
undo a pause. Running `pm2 save` by hand is now only needed to force a
checkpoint; the periodic auto-save (default every hour after the daemon
starts, `PM2_AUTO_SAVE_INTERVAL`) remains as a backstop.

Cron fires and file-watch restarts deliberately do not trigger a save: they
are not operations you issued and they change nothing that is persisted.

---

### `pm2 resurrect` / `pm2 r`

Restore the last saved process list from `~/.config/pm2/dump.json`.

```bash
pm2 resurrect
pm2 r
```

---

### `pm2 gpu` (macOS)

Adds a GPU row to `pm2 taskmanager`, a per-task `gpu` line in its detail
pane, and a `gpu` object plus per-task `gpu_percent` to
`pm2 taskmanager emit`. Off by default: macOS exposes GPU utilisation
only through `powermetrics`, which requires root, so a small privileged
agent samples the GPU and publishes each reading to a world-readable
file. The daemon, the dashboard and the emitter only ever read that file
— nothing else in pm2 needs root, and managed tasks keep running as you.

```bash
sudo pm2 gpu install   # register the agent as a LaunchDaemon, start it
pm2 gpu status         # what pm2 is currently seeing (no privileges needed)
```

`pm2 gpu status` reports one of four states:

| State | Meaning | Fix |
| --- | --- | --- |
| `publishing` | live reading, with its age | — |
| `no agent` | nothing has published | `sudo pm2 gpu install` |
| `stale` | agent stopped or wedged | `sudo launchctl kickstart -k system/com.shuk.pm2.gpu` |
| `unreadable` | export file corrupt | reinstall |

Per-process GPU time comes from the same sample (`--show-process-gpu`),
so a task's share and the machine's total always describe one instant.
The man page limits per-process attribution to "certain hardware";
`pm2 gpu status` reports `unsupported on this hardware` where it is
unavailable rather than showing zeros.

The agent samples every 30s by default. That is deliberately slower than
the dashboard's own refresh: attributing GPU time means walking the
whole process table, and this runs as root forever. Override with
`sudo pm2 gpu install --interval 10s`.

Readings older than three sampling intervals are discarded rather than
shown, so a dead agent leaves the GPU row empty instead of frozen.

Remove it again:

```bash
sudo launchctl bootout system/com.shuk.pm2.gpu
sudo rm /Library/LaunchDaemons/com.shuk.pm2.gpu.plist
```

`pm2 gpu agent` is the sampling loop itself; the LaunchDaemon runs it, and
you would only invoke it by hand (under `sudo`) to see its output.

---

### Tasks with subtasks

A task either runs one `script` or holds `subtasks`. A task with subtasks is a
pure container: it runs its subtasks as a dependency graph, each **exactly
once** — exit 0 is success, anything else is a failure. A subtask is never
supervised: no auto-restart, `cron`, `cron_restart`, `watch` or `instances`.
Only a top-level script task can run long-lived (`online`). See
[Subtasks in the ecosystem file](#subtasks-in-the-ecosystem-file) for the fields.

A subtask starts once every sibling it `depends_on` has finished; a subtask
without `depends_on` waits for the sibling declared before it, so a plain list
still runs in order. A failed dependency holds the waiting subtask `pending` —
unless it lists that dependency in its own `continue_on_error`. A subtask may
itself hold subtasks (a group): the group starts when its own dependencies
allow, and its dependents wait for its whole subtree.

One run carries one run ID for the whole tree. The run is done when nothing is
running and nothing pending can start; it is `success` only when every subtask
succeeded — a subtask left `pending` because it (or a dependency) is paused
makes the run `failed` too.

| Verb | On the task | On a subtask (`namespace:task/subtask`) |
| --- | --- | --- |
| `restart` | Stop the run in flight, start a new run of every subtask | Stop the run in flight, start a new run: the subtask and its downstream run, other successes are carried over |
| `stop` | Stop the run in flight | Stop the run it belongs to |
| `pause` | Disarm `cron` and `watch`, stop the run in flight | Hold it `pending` — in the run in flight and every later one; its downstream waits too |
| `resume` | Re-arm `cron` and `watch` (starts no run) | Let it start again; a run in flight picks it up at once |
| `delete` | Stop the run in flight, unregister | Refused |

```bash
pm2 task restart "ci:Build - Daily" --wait   # run everything, wait for the outcome
pm2 task pause "ci:Build - Daily/ship"       # hold one subtask
pm2 task runs "ci:Build - Daily" --limit 20  # history, read from disk
pm2 task show <run-id> --logs                # one run, its subtasks, its run log
```

`runs` and `show` read the run journal directly, so they work with the daemon
down and still find a deleted task's history. Pause state belongs to the
daemon: re-applying the file never resumes a paused task or subtask. A subtask
carried over by a restart shows `success` with no new log; `pm2 task show`
names the run it came from.

`pm2 monitor` lists a task with subtasks in its namespace, after the script
tasks, marked `◆` with its state where a script task shows its uptime. On that
row `r` restarts, `p` pauses/resumes, `d` deletes; the right pane shows the
task's fields and every subtask (full name, status, dependencies) above the run
log — every subtask's output in order, each line prefixed `[subtask]`. `⏎`
enters the subtask list, where `↑↓` picks one, `r` restarts it with its
downstream, `p` pauses/resumes it, and the log becomes that subtask's own;
`esc` returns to the run log.

Every failed subtask sends its own Slack message, exactly as a failed task does
(same credentials, same `PM2 Task Failed` format), named
`<namespace:task>/<subtask>` with the run ID, command, trigger, exit reason,
the subtasks not started yet, and the subtask log's last 10 lines.

A task with a run in flight refuses a second run. A *cron* fire in that state
is recorded `skipped` and dropped — the task runs late rather than being
truncated and restarted from its first subtask. A subtask script may call
`pm2 task restart`; the run's ancestry travels with it (`PM2_WORKFLOW_CHAIN`),
so restarting its own task, or a task that restarts this one back, is refused
as a cycle.

### `pm2 web`

Prints and opens the dashboard URL. The dashboard itself is served by the
daemon, not by this command.

```bash
pm2 web              # print the URL and open a browser
pm2 web --no-open    # print only
```

⚠️ The dashboard binds `0.0.0.0:8502`, so it opens from any machine on your
local network, and it **checks no credential**. There is no tunnel and no
internet exposure — the LAN is the boundary. Anyone on it who can reach that
port can read every task's configuration, run history, and logs. Restrict it
to this machine with `pm2 daemon start --web-host 127.0.0.1`, or turn the
server off with `--web-port 0`.

The server is read-only: there is no HTTP route that starts, restarts, stops,
or deletes a task. Requests carrying a browser `Origin` that does not match the
address they were sent to are refused, so a page on another site cannot read
it through a visitor's browser. A client that sends no `Origin` — curl, a
script — is unaffected.

### `pm2 startup`

Generate an OS startup script so the daemon launches on login/boot.

```bash
pm2 startup
```

- macOS → `~/Library/LaunchAgents/com.shuk.pm2.plist`
- Linux → `~/.config/systemd/user/pm2.service`

Activate (macOS):

```bash
launchctl load ~/Library/LaunchAgents/com.shuk.pm2.plist
pm2 save
```

---

## Ecosystem config

Two formats are supported. Relative `script` paths resolve relative to the config file's directory.

### `ecosystem.config.json` (recommended)

```json
{
    "apps": [
        {
            "name": "api",
            "script": "./bin/server",
            "args": ["--port", "8080"],
            "instances": 2,
            "env": {
                "NODE_ENV": "production",
                "PORT": "8080"
            },
            "cron_restart": "0 3 * * *",
            "max_restarts": 10
        }
    ]
}
```

### `ecosystem.config.js`

Parsed via an embedded JS runtime (ES2015+). No `require()` or Node.js built-ins.

```js
module.exports = {
    apps: [
        {
            name: "api",
            script: "./bin/server",
            instances: 2,
            env: { NODE_ENV: "production", PORT: "8080" },
            cron_restart: "0 3 * * *"
        }
    ]
};
```

### Config fields

Every entry of `apps:` is a task. An entry with `script` is a **script task**;
an entry with `subtasks` is a **task with subtasks** (a pure container). Each
entry of `subtasks` is a **subtask**, which holds either a `script` or further
`subtasks` (a group). A field marked ✗ is a load error where it appears — it
could not take effect there, so it is never silently ignored. (A script task
still ignores keys pm2 does not know at all, as it always has.)

| Field | Type | Script task | Task with subtasks | Subtask |
| --- | --- | --- | --- | --- |
| `name` | string | required; `<Project> <Purpose> - <Frequency>` | required; `<Project> <Purpose> - <Frequency>` | default `subtask-N`; unique among siblings |
| `namespace` | string | default `"Default"` (Capital Case) | default `"Default"` (Capital Case) | ✗ (the task's) |
| `script` | string | required | ✗ | required unless `subtasks` |
| `subtasks` | []subtask | — (its presence makes the other kind) | required, ≥ 1 | makes it a group; excludes `script` |
| `args` | []string | `[]` | ✗ | script subtask only |
| `env` | map | merged over the inherited environment | applied to every subtask | script subtask only; layered over the task's |
| `cwd` | string | ecosystem file directory | ecosystem file directory | script subtask only; default the task's |
| `timeout` | duration | ✗ | default ceiling per subtask (`30m`); none if blank | script subtask only; overrides the task's |
| `depends_on` | []string | ✗ | ✗ | sibling names; absent = previous sibling, `[]` = starts with its parent |
| `continue_on_error` | []string | ✗ | ✗ | dependencies whose failure it tolerates |
| `cron` | string | 5-field cron that starts the script | 5-field cron that starts a run | ✗ |
| `watch` | bool | restart when the script changes | restart when a script subtask's `./` file changes | ✗ |
| `optional` | bool | register paused unless selected | register paused unless selected | ✗ |
| `hooks` | map phase → []string | shell commands per phase (see Hooks) | same; also receives its subtasks' events | ✗ |
| `instances` | int | `1`; parallel copies `<name>-N` | ✗ | ✗ |
| `cron_restart` | string | cron that restarts the running process | ✗ | ✗ |
| `max_restarts` | int | `15`; crash auto-restart ceiling | ✗ | ✗ |
| `version` | string | probed from `package.json` | probed from `package.json` above `cwd` | ✗ |
| `config_file` | string | auto-set | auto-set | ✗ |

A task's name follows `<Project> <Purpose> - <Frequency>` (Project is the
first Capital Case word, Purpose is the rest, Frequency one of Hourly,
Daily, Weekly, Monthly, Always, On Demand, or a period like `5h`), and no
task or subtask name may contain `/` — it joins a subtask to its parent in a
full name. Two tasks of either kind may not share `namespace:name`.

---

### Subtasks in the ecosystem file

```javascript
module.exports = {
    apps: [
        { name: "Pm2 Api - Always", script: "./bin/api" },
        {
            name: "Ci Nightly - Daily",     // required; <Project> <Purpose> - <Frequency>
            namespace: "CI",                // default "Default", Capital Case
            cron: "0 2 * * *",              // optional schedule
            timeout: "30m",                 // default ceiling per subtask
            env: { CI: "1" },
            subtasks: [
                // no depends_on: the first is a root, later ones wait for the previous
                { name: "pull", script: "./scripts/pull.sh", args: ["--ff-only"] },
                // a group: starts after "pull", done when its whole subtree is
                { name: "test", subtasks: [
                    { name: "unit", script: "go test ./...", depends_on: [] },
                    { name: "lint", script: "make lint", depends_on: [] }
                ] },
                // starts after the whole "test" group; a failure inside it is tolerated
                { name: "ship", script: "./scripts/push.sh", continue_on_error: ["test"] }
            ]
        }
    ]
};
```

`depends_on` names siblings only. An unknown name, a subtask depending on
itself, a repeated name, or a dependency cycle is a load error that names the
subtask by full path. `continue_on_error` lists the subtask's own dependencies
whose failure it tolerates; naming a group tolerates a failure of any subtask
inside it, but a subtask inside it that never ran still blocks. Independent
subtasks run concurrently.

| Subtask status | Meaning | Releases dependents |
| --- | --- | --- |
| `pending` | Not started: blocked by a dependency, or paused | — |
| `running` | In flight (live runs only) | — |
| `success` | Exited 0 | yes |
| `failed` | Non-zero exit, signal, timeout, or launch error | only dependents listing it in `continue_on_error` |
| `cancelled` | Stopped with its run | no |

The old `workflows:` block is gone: a file that still has one fails to load
with a pointer to `apps:` + `subtasks`. Definitions the daemon saved in the
old shape are dropped at its next start (named in its log) — apply their files
again.

## Auto-restart behaviour

| Exit condition                 | Result                                       |
| ------------------------------ | -------------------------------------------- |
| Non-zero exit code (`errored`) | Auto-restart after 1 s, up to `max_restarts` |
| Zero exit code (`stopped`)     | No restart — treated as intentional          |
| `pm2 task stop` (any exit code)     | No restart — `stopping` flag suppresses it   |
| `cron_restart` fires           | Forced restart regardless of current status  |

### Environment and credentials

A task inherits the environment of your login shell, read each time the task
launches. Credentials are never copied into `dump.json`, so keep them in one of:

- your shell profile (`export API_KEY=...`), or
- the program's own configuration, such as `~/.config/<app>/.env`.

After changing one, run `pm2 task restart <task>`; wait 10 seconds if another
task has just launched. Values written in an ecosystem file's `env` are saved
in `dump.json` (mode `0600`), so do not put credentials there. A variable set
only in the terminal that runs `pm2 apply` does not reach the task.

### Slack failure notifications

When `SLACK_BOT_TOKEN` and `SLACK_CHANNEL_ID` (or `SLACK_WEBHOOK_URL` as a
fallback) are configured in `~/.config/pm2/.env` or the daemon environment,
every non-zero task exit that was not a deliberate stop sends a Slack message
with the host name, task key (`namespace:name`), exit reason, the last 10
stdout log lines, and the last 10 stderr error log lines. To switch channels,
update `SLACK_CHANNEL_ID` in `~/.config/pm2/.env` (or the daemon environment).

### Hooks, metrics and alerts

The daemon emits one event at every lifecycle point of a task run. Three
kinds of consumer listen; each is optional.

| Phase | When | Notes |
| --- | --- | --- |
| `start` | a child spawned; a run (or subtask) started | `trigger`: `manual`, `cron`, `watch`, `restart`, `autorestart`, ... |
| `success` | exit 0; every subtask succeeded | |
| `failed` | non-zero exit, signal, subtask `timeout`, or a launch with no child | `reason`: `exit` / `signal` / `timeout` / `launch`; last 10 log lines |
| `skipped` | a cron fire dropped because the previous run is still going | no `end` follows |
| `end` | every finished run, after `success` / `failed` | `status`: `success` / `failure` / `timeout` / `cancelled` (a stop) |
| `restarting` | a supervised process exited on its own and will restart | |
| `errored` | `max_restarts` used up | |
| `alert` | the running task raised one itself (see [Task alerts](#task-alerts)) | `severity`, `title`, `message`; no `end` follows |

A subtask emits the same phases under its full name (`NS:task/sub`) with
`scope: "subtask"`. `registered`, `paused`, `resumed`, `deleted`,
`daemon_start`, and `daemon_stop` exist too, for the built-in consumers only.

**User hooks** — `hooks:` on a top-level task, phase → commands:

```javascript
{
    name: "Pm2 Backup - Daily",
    script: "./backup.sh",
    cron: "0 3 * * *",
    hooks: {
        failed:  ["./notify-me.sh"],
        success: ["curl -fsS https://hc-ping.example/abc"],
    },
}
```

Each command runs through `bash -c` in the task's `cwd` and environment, with
the event as JSON on stdin and `PM2_HOOK_PHASE`, `PM2_HOOK_TASK`,
`PM2_HOOK_SCOPE`, `PM2_HOOK_RUN_ID`, `PM2_HOOK_STATUS`, `PM2_HOOK_EXIT_CODE`
(and on `alert`, `PM2_HOOK_SEVERITY`, `PM2_HOOK_TITLE`) set. It is never supervised: killed with its process group after 30 s, its
output (last 4 KiB) goes to the daemon log. A hook never blocks or changes the
run. Only the phases in the table above are allowed; a subtask cannot declare
`hooks` — its events reach its task's hooks.

**Metrics** — set `metrics_url` (`pm2 config --update metrics_url=...`, or env
`METRICS_URL`) to an OTLP HTTP endpoint,
e.g. `https://victoriametrics.local:8428/opentelemetry/v1/metrics`. Every 10 s
the daemon pushes, with `service="pm2"` and `host=<short hostname>`:

| Layer | Metrics |
| --- | --- |
| Daemon | `service_build_info`, `service_start_time_seconds`, `pm2_daemon_rpc_requests_total`, `pm2_daemon_rpc_duration_seconds`, `pm2_daemon_persist_failures_total{target}`, `pm2_daemon_hooks_total{handler,phase,status}`, `pm2_daemon_resurrected_tasks` |
| Task registry | `pm2_tasks{kind,status}`, `pm2_cron_schedules{kind}`, `pm2_registry_ops_total{op}` |
| Task | `task_runs_total{task,status,trigger}`, `task_run_duration_seconds`, `task_last_success_timestamp_seconds`, `task_interval_seconds`, `task_running`, `task_paused`, `pm2_task_restarts_total`, `pm2_task_alerts_total{task,severity}`, `pm2_task_cpu_ratio`, `pm2_task_memory_bytes` |

`task_*` covers scheduled script tasks, tasks with subtasks, and subtasks — a
long-running service is not a "run". A stopped (`cancelled`) run is not
counted. The `pm2 · Overview` dashboard lives in
`config/grafana/pm2/overview.json`; push it with `pnpm run run:grafana-dashboards`.

**Alerts** — set `alertmanager_url` (`pm2 config --update alertmanager_url=...`,
or env `ALERTMANAGER_URL`), e.g.
`https://alertmanager.local:9093`. Every `failed` posts an alert
`PM2TaskFailed{service, host, task}` with the reason and log tail; the task's
next `success` resolves it, otherwise it expires after 24 h. The Slack
notification above is independent: with both configured, a failure reaches
Slack twice.

**Failed-run log** — set `loki_url` (`pm2 config --update loki_url=...`, or env
`LOKI_URL`), e.g. `https://loki.local:3100`. Every `failed` task or subtask
pushes one line to stream `{service="pm2", host, event="task_failed"}` with
`task`, `reason`, `exit_code`, `run_id`, and `log` (stdout + stderr tail) as
JSON fields. The `失敗紀錄 (Failed runs)` table on `pm2 · Overview` lists them
as host / task / time / log. Only failures and task alerts are pushed; task
output stays in its log files. All three URLs are read when the daemon starts.

### Task alerts

A running task can raise an alert about itself — something a person should
see that is not a failed run ("disk at 95%", "upstream answered 503 for 10
minutes"). The run carries on; its outcome is reported separately.

pm2 sets `PM2_TASK` (`NS:name`, or `NS:task/sub` for a subtask),
`PM2_SOCKET`, and for a subtask `PM2_RUN_ID` on every process it spawns, so a
task never names itself:

```bash
# bash
pm2 alert "disk at 95% on /data"
pm2 alert -s critical -t "upstream down" "api.example.com answered 503 for 10 minutes"
df -h | pm2 alert -s info -t "nightly disk report"     # message from stdin
```

```go
// Go — github.com/bizshuk/pm2/alert, standard library only
import "github.com/bizshuk/pm2/alert"

err := alert.Send(ctx, alert.Alert{Severity: alert.Critical, Title: "upstream down", Message: body})
```

```javascript
// Node.js — alert/node, no dependencies (npm install <pm2 repo>/alert/node)
const alert = require("@bizshuk/pm2-alert");
await alert.warning("queue backlog 9000", { title: "backlog" });
```

`severity` is `info`, `warning` (default) or `critical`; `title` defaults to the
message's first line (capped at 200 characters, the message at 4 KiB). `--task`
/ `task:` names a task explicitly — a service pm2 does not supervise may raise
one too. The call returns once the daemon accepted the alert; forwarding is
best-effort and never blocks the task.

The daemon forwards each alert to every configured consumer:

| Consumer | Turn on | What it receives |
| --- | --- | --- |
| Slack (pm2 posts directly) | `SLACK_*` as in [Slack failure notifications](#slack-failure-notifications) | one message: severity, host, task, run, title, message |
| Alertmanager → Grafana alerting / Slack | `alertmanager_url` | `PM2TaskAlert{service, host, task, severity, title}`; expires after 1 h, so the same title repeated inside the hour stays one alert |
| Loki → `pm2 · Overview` | `loki_url` | one line on `{service="pm2", host, event="task_alert"}`; listed in the `告警紀錄 (Task alerts)` table, separate from failed runs |
| Metrics | `metrics_url` | `pm2_task_alerts_total{task, severity}`; the `任務告警 (Task Alerts)` row plots it |
| `hooks: { alert: [...] }` | ecosystem field | the event JSON on stdin |

With Slack and Alertmanager both configured, an alert reaches Slack twice — the
same trade-off failures make.

The wire contract, for any other language: connect to `$PM2_SOCKET`, write one
line `{"command":"alert","payload":{"task","severity","title","message","run_id"}}`,
read one line `{"ok":true}` or `{"ok":false,"error":"..."}`.

---

## Cron expression format

```bash
┌───── minute    (0–59)
│ ┌─── hour      (0–23)
│ │ ┌─ day       (1–31)
│ │ │ ┌ month    (1–12)
│ │ │ │ ┌ weekday (0–6, Sunday = 0)
│ │ │ │ │
* * * * *
```

| Expression    | Meaning               |
| ------------- | --------------------- |
| `*/5 * * * *` | Every 5 minutes       |
| `0 * * * *`   | Every hour            |
| `0 0 * * *`   | Daily at midnight     |
| `0 2 * * 0`   | Every Sunday at 02:00 |

---

## Typical workflow

```bash
# 1. Write config
cat > ecosystem.config.json << 'EOF'
{
  "apps": [{ "name": "api", "script": "./bin/server",
             "env": {"PORT": "8080"}, "cron_restart": "0 3 * * *" }]
}
EOF

# 2. Run tasks
pm2 task start ecosystem.config.json

# 3. Monitor
pm2 monitor

# 4. Deploy new build
pm2 task restart api

# 5. Persist + enable on boot
pm2 save
pm2 startup
launchctl load ~/Library/LaunchAgents/com.shuk.pm2.plist   # macOS
```

---

## State files

```tree
~/.config/pm2/
├── run/pm2.sock        Unix socket — CLI ↔ daemon RPC (daemon.lock beside it)
├── dump.json           saved process list (pm2 save / resurrect)
├── daemon.stopped      marker written by pm2 daemon stop
├── logs/               the daemon's own log, not the tasks'
│   ├── daemon.log
│   ├── daemon.<YYYY-MM-DD>.log
│   └── daemon-err.log          raw stderr the supervisor redirects
├── tasks/
│   ├── logs/           one flat directory for every managed task
│   │   ├── <task-name>.log                 current stdout
│   │   ├── <task-name>.err                 current stderr
│   │   ├── <task-name>.<YYYY-MM-DD>.log    rotated stdout
│   │   └── <task-name>.<YYYY-MM-DD>.err    rotated stderr
│   └── runs/           one JSONL line per finished task run
│       └── <YYYY-MM-DD>.jsonl
└── workflows/          tasks with subtasks
    ├── dump.json       registered definitions
    ├── runs/           per run: one JSONL line per finished subtask, then one summary line
    │   └── <YYYY-MM-DD>.jsonl      (the day the run started)
    └── logs/
        ├── <task>.<run-id>.log             the run log: every subtask's output in order
        └── <task>.<run-id>.<a>.<b>.log     one subtask's log; its path a/b joined with "."
```

The run journals hold **finished** runs and subtasks only — the daemon reports
what is running, the journal reports what finished. Files older than 30 days are
pruned. `exit_code` is `null`, not `0`, when there is none to report: a launch
that never produced a child, or a process killed by a signal (whose `signal`
field carries the name).

```bash
jq -c 'select(.status=="failed")' ~/.config/pm2/tasks/runs/$(date +%F).jsonl
```

---

## License

This project is licensed under the GPLv3 License - see the [LICENSE](LICENSE) file for details.
