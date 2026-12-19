---
name: pm2
description: Use when managing background processes, daemon lifecycle, cron schedules, ecosystem files, logs, saved process state, PM2 application configuration, or raising a task alert (`pm2 alert`, Go `alert.Send`, Node `@bizshuk/pm2-alert`) through the pm2 command-line tool.
metadata:
    source: https://github.com/BizShuk/pm2
---

# pm2 Commands

## Overview

A reference guide for the Go-based `pm2` command-line utility in this project.
Its command tree differs from the Node.js PM2 CLI, so use the commands and
fields documented here instead of assuming upstream PM2 compatibility.

## When to Use

- Spawning, stopping, killing, or checking the status of the `pm2` daemon.
- Registering, starting, stopping, restarting, pausing, resuming, or deleting processes.
- Tailing or viewing application logs.
- Saving the registered process list or resurrecting it after daemon startup.
- Inspecting or updating layered PM2 application settings with `pm2 config`.
- Designing ecosystem files interactively or installing planner agents.
- Declaring a task that runs subtasks by their dependencies (a pipeline),
  restarting it or one of its subtasks, or reading its run history.
- Reading a task's trigger history: when it fired, what it exited with.
- Running a command when a task fails / succeeds (`hooks:`), or pushing pm2
  metrics and task-failure alerts to Grafana / Alertmanager.
- Making a task (bash / Go / Node.js) send its own alert — "disk 95%",
  "upstream down" — to Slack / Alertmanager / Grafana without failing the run.

When NOT to use:

- Modifying the internal Go codebase of the daemon or executor.

## Command Reference

### Root Short Aliases

| Canonical command | Short alias |
| ----------------- | ----------- |
| `pm2 wizard`      | `pm2 w`     |
| `pm2 save`        | `pm2 s`     |
| `pm2 resurrect`   | `pm2 r`     |
| `pm2 task`        | `pm2 t`     |
| `pm2 daemon`      | `pm2 d`     |
| `pm2 monitor`     | `pm2 m`     |
| `pm2 list`        | `pm2 l`     |

`pm2 web` has no short alias — the alias table above is
the product's, not a pattern to extend.

Root help renders these as dedicated command, alias, and description columns.
Namespace aliases retain their subcommands, such as `pm2 t pause` and
`pm2 d status`.

`pm2 start` and `pm2 apply` are separate, explicit root aliases:

- `pm2 start` is equivalent to `pm2 daemon start`.
- `pm2 apply [target]` is equivalent to `pm2 task start [target]`.

Task lifecycle verbs have no other root aliases. Use `pm2 task restart`, not
`pm2 restart`; the same rule applies to `stop`, `pause`, `resume`, and
`delete`.

A `<target>` is a name, `namespace:name`, a numeric ID (script tasks only), a
namespace, `all` (every task of both kinds), or a subtask by its full name
`namespace:task/subtask` (nested: `ci:Build - Daily/test/unit`). Keys are
unique across both kinds of task; a bare name both kinds answer to is refused.

| Command                                          | Purpose                                          | Usage / Key Flags                                                                |
| ------------------------------------------------ | ------------------------------------------------ | -------------------------------------------------------------------------------- |
| `pm2 start` / `pm2 daemon start`                 | Spawn the daemon process                         | `--foreground` to run blocking in foreground                                     |
| `pm2 task start [target]` / `pm2 apply [target]` | Apply apps from an ecosystem file or GitHub repo | Defaults to `./ecosystem.config.js`; accepts `--all`, `--with`, `--follow-optional`, `--single`       |
| `pm2 task restart <target> [--wait]`             | Restart a task, or re-run a subtask + downstream | Script task: re-spawn. With subtasks: new run; `--wait` exits non-zero on failure |
| `pm2 task stop <target>`                         | Stop a task gracefully                           | `SIGTERM` escalated to `SIGKILL` after 5 seconds; a run is cancelled             |
| `pm2 task pause <target>`                        | Suspend a task and its cron schedule             | Removes scheduler entries; a paused subtask stays `pending`                      |
| `pm2 task resume <target>`                       | Resume a paused task or subtask                  | Re-registers cron and launches the process                                       |
| `pm2 task delete <target>`                       | Remove a task from the registry                  | Stops it first; a subtask cannot be deleted                                      |
| `pm2 task runs [task] [--limit N]`               | Past runs of tasks with subtasks                 | Reads the journal; no daemon needed                                              |
| `pm2 task show <run-id> [--logs]`                | One run, its subtasks, its run log               | Reads the journal; no daemon needed                                              |
| `pm2 list` / `pm2 l` / `pm2 ls` / `pm2 status`   | Print a non-interactive task table               | Process table, then one row per task with subtasks; `--no-color`                 |
| `pm2 logs [name\|id\|namespace]`                 | Stream logs to stdout/stderr                     | Continues until Ctrl+C; output includes datetime and app name                    |
| `pm2 save`                                       | Persist current app configs                      | Saves to `~/.config/pm2/dump.json`                                                      |
| `pm2 resurrect`                                  | Restore saved app configs                        | Loads from `~/.config/pm2/dump.json`                                                    |
| `pm2 monitor` / `pm2 m`                          | Launch Bubbletea terminal dashboard              | `--sort name\|namespace\|cpu\|memory\|status`; no `-d` flag                      |
| `pm2 taskmanager` / `pm2 tm`                      | System activity monitor: host, tree, ports       | `a` toggles pm2 tasks / all processes; `s` cycles sort; works without a daemon   |
| `pm2 taskmanager emit`                         | Emit a full system snapshot on a fixed period    | `--interval`, `--count`, `--out`, `--format json\|text`; never auto-starts daemon |
| `pm2 logs monitor` / `pm2 logs m`                | Open the split Tree and log Viewer               | Enter focuses right Viewer; focused-pane navigation; Tree-file delete uses `y/N` |
| `pm2 startup`                                    | Generate OS boot startup scripts                 | Creates `plist` on macOS, systemd unit on Linux                                  |
| `pm2 config`                                     | Inspect or mutate layered application settings   | `--source`, `--update`, `--delete`, `--file`, `--local`                          |
| `pm2 daemon kill`                                | Gracefully exit all apps and daemon              | CLI commands can still auto-start the daemon                                     |
| `pm2 daemon stop`                                | Shutdown all apps, daemon and block auto-start   | Writes a stop marker to suppress auto-respawn                                    |
| `pm2 daemon status`                              | Read-only daemon status check                    | Works whether or not the daemon is running                                       |
| `pm2 wizard`                                     | Interactively build ecosystem config             | `--format`, `--output`, `--force`, `--no-merge`, `--yes`                         |
| `pm2 wizard install <script> [prompt]`           | Register a pre-configured planner agent          | Requires exactly one of `--system-planner`, `--business-planner`                 |

### `pm2 wizard` prompt flow

The interactive wizard asks for each app in this order:

1. Namespace — choose `Agent`, `Backup`, `Cloud`, `Local`, `Service`, or `AutoP`
2. Project — one Capital Case word, the task name's Project
3. Purpose — Capital Case words become the task name's Purpose
4. Script
5. Args
6. Instances
7. Watch mode
8. Environment variables
9. Cron schedule — blank skips; `r` chooses one daily time from 02:00 through
   08:00; any other value is kept as the custom cron expression
10. Cron restart — blank skips; `r` and custom cron expressions follow the same
   rules as the cron schedule
11. Max restarts — defaults to `15`
12. CWD — blank uses the ecosystem file directory
13. Optional — option 1 registers the app paused; option 2 makes it required
14. Add another app
15. Write to file

Blank namespace input selects `Agent`. Blank optional input selects option 1,
so the generated app has `optional: true` and is registered paused by
`pm2 task start`.

The wizard does not prompt for log paths, because there are none to set: every
task writes to `~/.config/<cwd-last-folder>/logs/<task-name>.log` and
`<task-name>.err` (falling back to `~/.config/pm2/tasks/logs/` when `cwd` is
empty or `/`), derived from the task's `cwd` and normalized name. `config_dir`,
`log_file`, `out_file`, and `error_file` no longer exist as ecosystem fields
and are ignored if present.

The wizard asks for a `Project` and a `Purpose` instead of a name and
generates the `name` field as `<Project> <Purpose> - <Frequency>` (see
below), with `Frequency` derived from the cron schedule. For example,
project `pm2`, purpose `daily sync`, and cron `0 6 * * *` produce
`Pm2 Daily Sync - Daily`.

### Task naming convention

Task `name` values follow `<Project> <Purpose> - <Frequency>`. Project is
the first Capital Case word. Purpose is the remaining Capital Case words.
Frequency is derived from the schedule — `Hourly`, `Daily`, `Weekly`,
`Monthly`, `Always` for long-running services, `On Demand` for optional
or manually triggered tasks, or a period such as `5h` or `10m`.

| Example                      | Project | Purpose      | Frequency |
| ---------------------------- | ------- | ------------ | --------- |
| `Pm2 Classify Photo - Daily` | Pm2     | Classify Photo | Daily   |
| `Local Clean Cache - Weekly` | Local   | Clean Cache  | Weekly    |
| `Service LLM Proxy - Always` | Service | LLM Proxy    | Always    |

The format is enforced: `pm2 apply` / `pm2 task start` reject an ecosystem
file with any app name outside it, and `pm2 wizard` / `pm2 wizard install`
refuse to write one (including names merged from an existing file).

The rule covers both kinds of top-level task. Subtask names are free-form
(`subtask-N` by default). No name may contain `/`, which joins a subtask to its
parent in a full name.

Names contain spaces, so quote them on the command line
(`pm2 logs "Clean Cache - Weekly"`, `pm2 task restart "ci:Build - Daily/test"`).

## Key Differences

### `pm2 task stop` vs `pm2 daemon kill` vs `pm2 daemon stop`

- `pm2 task stop` terminates a single managed process. The daemon keeps running.
- `pm2 daemon kill` terminates all managed processes, then gracefully exits the daemon itself. Subsequent CLI commands can still auto-respawn it.
- `pm2 daemon stop` terminates all managed processes, exits the daemon, and writes a stop marker that blocks silent auto-spawning from other CLI commands. Use `pm2 daemon start` to clear the marker and allow auto-spawning again.

### `pm2 task pause` vs `pm2 task stop`

- Both commands stop a running child and remove its active cron schedule.
- `pm2 task stop` leaves the task in `stopped` state. `pm2 task resume` is a
  no-op for it; use `pm2 task restart` or re-apply its ecosystem config.
- `pm2 task pause` records the reversible `paused` state. `pm2 task resume`
  re-registers the schedule and launches regular processes again.

### `pm2 config` vs ecosystem configuration

- `pm2 config` manages the application's layered gosdk settings. With no
  mutation flags it prints the merged settings; writes target
  `~/.config/pm2/settings.local.json` by default.
- `ecosystem.config.js` and `ecosystem.config.json` define managed tasks. Apply
  them with `pm2 task start` or `pm2 apply`.
- `pm2 config` does not register, start, or modify ecosystem tasks.

## Ecosystem Configurations

`ecosystem.config.js` / `ecosystem.config.json` declare one `apps:` list; every
entry is a task — a **script task** (`script`) or a **task with subtasks**
(`subtasks`). The full format — the field matrix for script task, task with
subtasks, and subtask; usage patterns; dependency rules; and the three-line
subtask layout — is in
[references/ecosystem-format.md](references/ecosystem-format.md).

## Tasks with subtasks

A task with subtasks is a pure container: it runs its subtasks as a
dependency graph, each **exactly once** — exit 0 is success, anything else is a
failure. A subtask is never supervised: no auto-restart, no `cron`, no
`cron_restart`, no `watch`, no `instances` (each is a load error on a subtask).
Only a top-level script task can stay `online`. A subtask holds a `script` or
further `subtasks` (a group); `depends_on` names siblings only.

One run carries one run ID for the whole tree. The run is done when nothing is
running and nothing pending can start, and is `success` only when every
subtask succeeded — a subtask left `pending` because it is paused makes the run
`failed`. A subtask never appears in the process table; `pm2 monitor` shows it
on its task's `◆` row, `pm2 task show` after the run finished.

### Verbs

| Verb | On the task | On a subtask (`namespace:task/subtask`) |
| --- | --- | --- |
| `restart` | Stop the run in flight, start a new run of every subtask | Stop the run in flight, start a new run: the subtask and its downstream run, other successes are carried over |
| `stop` | Stop the run in flight | Stop the run it belongs to |
| `pause` | Disarm `cron` + `watch`, stop the run in flight | Hold it `pending` (in the run in flight too); its downstream waits |
| `resume` | Re-arm (starts no run) | Release it; a run in flight picks it up |
| `delete` | Stop the run, unregister | Refused |

There is **no retry verb**: restarting the subtask that failed is the retry.
`--wait` on `restart` blocks until the run finishes and exits non-zero unless
it succeeded. Pause state belongs to the daemon — re-applying the file never
resumes a paused task or subtask. A subtask carried over by a restart shows
`success` with no new log; `pm2 task show` names the run it came from.

`pm2 monitor` lists a task with subtasks in its namespace, after the script
tasks, marked `◆`. On that row `r` restarts, `p` pauses/resumes, `d` deletes;
`⏎` enters the subtask list, where `r` restarts the selected subtask with its
downstream and `p` pauses/resumes it. The right pane lists every subtask by
full name with its status and dependencies above the run log.

Every failed subtask sends its own Slack message, exactly as a failed task
does, named `<namespace:task>/<subtask>` with the run ID, command, trigger,
exit reason, the subtasks not started yet, and the last 10 log lines.

### Loops

A subtask script may call `pm2 task restart`. The run's ancestry travels
through `PM2_WORKFLOW_CHAIN`, so restarting its own task, or a task that
restarts this one back, is refused as a cycle — even fire-and-forget. A
dependency cycle among siblings fails `pm2 apply`. A task has one run in flight
at a time: a cron fire that lands on a running task is recorded `skipped`, so
the task runs late rather than being truncated.

### File format

Fields, dependency rules, and the required subtask layout:
[references/ecosystem-format.md](references/ecosystem-format.md#tasks-with-subtasks).

## Web dashboard

`pm2 web` prints and opens the dashboard the daemon serves on `0.0.0.0:8502`.
It is **read-only** and **unauthenticated**: anyone on the LAN who can reach
the port can read every task's configuration, history, and logs, and nothing
over HTTP can start, restart, stop, or delete a task. There is no webhook.
Requests carrying a browser `Origin` that does not match the address are
refused.

```
GET  /                                            dashboard
GET  /healthz
GET  /api/status                                  daemon info
GET  /api/tasks                                   live task table
GET  /api/tasks/runs?name=&limit=&status=         task trigger history
GET  /api/workflows                               tasks with subtasks
GET  /api/workflows/runs?limit=                   their runs, in flight first
GET  /api/workflows/runs/{runID}                  one run and its subtasks
GET  /api/workflows/runs/{runID}/logs/{subtask}   one subtask's output (full name)
```

Port `8502` (internal admin segment) and host `0.0.0.0` are the defaults; override with `--web-host` /
`--web-port`, or the flat env vars `APP_WEB_HOST` / `APP_WEB_PORT`. Nested
config keys such as `web.port` are silently ignored — always use the flat form.

## Hooks, metrics, and alerts

Every task run emits phases: `start`, `success`, `failed`, `skipped`, `end`,
`restarting`, `errored`, plus `alert` when the task raises one (a subtask the
same, under its full name). Three
optional consumers:

| Consumer | Turn on | What it does |
| --- | --- | --- |
| `hooks:` on a task | ecosystem field | runs shell commands per phase, event JSON on stdin (see [references/ecosystem-format.md](references/ecosystem-format.md)) |
| metrics | `pm2 config --update metrics_url=https://victoriametrics.local:8428/opentelemetry/v1/metrics` | OTLP push every 10 s, `service="pm2"`, `host=<short hostname>`: `task_*` for scheduled runs, `pm2_tasks`, `pm2_daemon_*` |
| alerts | `pm2 config --update alertmanager_url=https://alertmanager.local:9093` | each `failed` posts `PM2TaskFailed` with the log tail; the next `success` resolves it |
| failed-run log | `pm2 config --update loki_url=https://loki.local:3100` | each `failed` pushes one Loki line `{service="pm2", host, event="task_failed"}` with task, reason, exit code, log tail; shown in the `Failed runs` table on `pm2 · Overview` |

### Task alerts (`pm2 alert`)

A running task raises an alert about itself — not a failure; the run goes on.
pm2 sets `PM2_TASK`, `PM2_SOCKET` (and `PM2_RUN_ID` on a subtask) on everything
it spawns, so no task names itself:

| Language | Call |
| --- | --- |
| bash | `pm2 alert [-s info\|warning\|critical] [-t title] [--task NS:name] message...` (message from stdin when no args) |
| Go | `alert.Send(ctx, alert.Alert{Severity: alert.Critical, Title: "...", Message: "..."})` — `github.com/bizshuk/pm2/alert`, stdlib only |
| Node.js | `require("@bizshuk/pm2-alert").warning("msg", {title})` — `alert/node` in the pm2 repo, no deps |

The daemon forwards it to Slack directly (`SLACK_*`), Alertmanager as
`PM2TaskAlert{task, severity, title}` (1 h expiry), Loki `event="task_alert"`
(the `告警紀錄 (Task alerts)` table on `pm2 · Overview`), the metric
`pm2_task_alerts_total{task,severity}`, and `hooks: { alert: [...] }`.

| Field | Rule |
| --- | --- |
| `severity` | `info` / `warning` (default) / `critical`; Alertmanager drops `info` (pm2 already posted it to Slack) |
| `title` | default: the message's first line; capped at 200 characters; an Alertmanager label, so the same title inside 1 h stays one alert |
| `message` | required, capped at 4 KiB; from stdin when `pm2 alert` gets no args |
| `task` | default `$PM2_TASK`; `--task` for a service pm2 does not supervise |

Wire contract for any other language: connect to `$PM2_SOCKET`, write one line
`{"command":"alert","payload":{"task","severity","title","message","run_id"}}`,
read one line `{"ok":true}` / `{"ok":false,"error":"..."}`.

```javascript
// ecosystem.config.js — react to the task's own alerts
{
    name: "Sync Orders - Hourly",           // pulls orders from the shop API
    script: "./sync.sh",                    // calls: pm2 alert -s critical -t "api down" "..."
    cron: "0 * * * *",
    hooks: { alert: ["./page-oncall.sh"] }, // PM2_HOOK_SEVERITY / PM2_HOOK_TITLE set
}
```

Both URLs are read at daemon start: run `pm2 daemon stop && pm2 daemon start`
after changing them. The Slack notification is separate; with Slack and
Alertmanager both configured, a failure reaches Slack twice.

## Run history

Both journals are append-only JSONL under the state directory. A script task
writes one line per **finished** run; a task with subtasks writes one
`subtask` line per finished subtask, then one `workflow` summary line, all in
the day file of the run's start (`pm2 task runs` / `show` fold them back):

```
~/.config/pm2/tasks/runs/YYYY-MM-DD.jsonl        script task runs
~/.config/pm2/workflows/runs/YYYY-MM-DD.jsonl    runs of tasks with subtasks
~/.config/pm2/workflows/logs/<task>.<runID>.log           the run log
~/.config/pm2/workflows/logs/<task>.<runID>.<a>.<b>.log   subtask a/b
```

A run in flight is not in the journal — the daemon reports what is running, the
journal reports what finished. Files older than 30 days are pruned.

`exit_code` is `null`, not `0`, when there is no exit code to report — a launch
that never produced a child, or a process killed by a signal (whose `signal`
field carries the name). A cron task's `last_cron_status` is `ok` only when it
actually exited 0; `running` means launched with the outcome not yet known.

```bash
jq -c 'select(.status=="failed")' ~/.config/pm2/tasks/runs/$(date +%F).jsonl
```

## Workflow Examples

### Run all required apps from an ecosystem file

```bash
pm2 task start              # defaults to ./ecosystem.config.js
pm2 apply                   # explicit root alias; same default
pm2 apply --single          # choose and apply exactly one app
```

Re-applying keeps every already-registered task's paused or active state and
updates all other fields from the file, so a `pm2 task pause` survives the
next `pm2 apply`. `--with <name>` / `--all` only affect new optional apps;
`pm2 apply --follow-optional` discards current states and re-applies every
app's `optional` setting.

`--single` cannot be combined with `--all` or `--with`. It sends only the
chosen app, starts it even when `optional: true`, and leaves every other
registered app untouched.

### Suspend a cron task temporarily

```bash
pm2 task pause "Disk Analysis - Daily"
# ... later ...
pm2 task resume "Disk Analysis - Daily"
```

### Check what is running

```bash
pm2 list              # one-shot table
pm2 monitor           # interactive TUI dashboard
pm2 monitor --sort cpu
```

### Check what the machine is doing

```bash
pm2 taskmanager                          # host resources + process tree + ports (alias: pm2 tm)
pm2 taskmanager emit --count 1 | jq .system  # one machine-readable snapshot
pm2 taskmanager emit --interval 1m --format text --out ~/.config/pm2/logs/dashboard.log
```

`pm2 taskmanager` is the system activity monitor: CPU / memory / network /
disk on top, pm2 tasks (or every OS process, with `a`) below, and the
selection's sub-processes and listening ports on the right. It runs
without a daemon; only the task list needs one.

The monitor detail pane shows the executor-resolved effective `cwd`. For a
legacy saved task with no recorded `cwd`, it displays the directory containing
that task's `config_file` as a compatibility inference.

### Inspect or update application settings

```bash
pm2 config
pm2 config --source
pm2 config --update server.port=8080
pm2 config --delete server.host
pm2 config --local --update server.host=127.0.0.1
```

Mutation flags write `settings.local.json` under `~/.config/pm2/` unless
`--file` chooses another supported layer or `--local` targets the current
working directory.

### Persist and restore across reboots

```bash
pm2 save              # write ~/.config/pm2/dump.json
pm2 startup           # generate launchd/systemd service
# After reboot:
pm2 resurrect         # reload saved processes
```

### Stream, browse, and manage logs

```bash
pm2 logs             # continuously stream every managed application
pm2 logs "LLM Proxy - Always" # continuously stream one application
```

Streamed stdout stays on command stdout and streamed stderr stays on command
stderr. Each line renders as `[YYYY-MM-DD HH:MM:SS] app_name | log` until
`Ctrl+C`.

```bash
pm2 logs monitor             # interactive Tree Explorer
pm2 logs m "LLM Proxy - Always"       # same mode through the logs child alias
```

The application/log-file Tree stays on the left and the selected log stays on
the right. Application rows begin with `[<id>]`, and `🔶` marks each current
file. Use Right to expand an application or load a file. Enter on a file loads
it and focuses the right Viewer; `↑`/`↓` or `j`/`k` controls the focused pane,
Left returns focus to the Tree, and PageUp/PageDown moves a Viewer page.
Pressing `d` on a Tree file row opens confirmation; only `y` deletes it
(`n` / `Esc` cancels). Delete is unavailable while the Viewer has focus.

Managed stdout/stderr lines begin with `[YYYY-MM-DD HH:MM:SS]`. Current
`daemon.log` / `daemon.err` keep the latest date; prior leading date blocks
rotate beside them as `daemon.<YYYY-MM-DD>.log` / `.err`.

### Completely shut down

```bash
pm2 daemon kill        # stop all + exit daemon (auto-respawn OK)
pm2 daemon stop        # stop all + exit daemon + block auto-respawn
```

### Optional apps

An app may set `optional: true` to become opt-in. `pm2 task start` registers it in
the `paused` state and prints the command to resume it; everything else in the
file starts. This is useful when a repo ships both mandatory tasks (a daily
report) and tasks a given machine may not want (a planner agent).

```javascript
module.exports = {
    apps: [
        // Daily report generator running at 09:00.
        { name: "Daily Report - Daily", script: "./report.sh", cron: "0 9 * * *" },
        // Optional AI planner agent registered paused by default.
        { name: "Agent Planner - On Demand", script: "./planner.sh", optional: true }
    ]
};
```

- `pm2 task start ./ecosystem.config.js` — starts `Daily Report - Daily` and registers `Agent Planner - On Demand` paused
- `pm2 task start ./ecosystem.config.js --with planner` — also starts `planner`
- `pm2 task start ./ecosystem.config.js --all` — starts every app
- `pm2 apply --single` — choose one app from `./ecosystem.config.js`; leave every other app untouched

`--with` is repeatable or comma-separated and matches `name` or
`namespace:name`. A name that matches no app is an error, so a typo does not
silently leave the app unstarted. The same rules apply to remote installs
(`pm2 task start owner/repo`).

`--single` is interactive, starts an explicitly selected optional app as
active, and cannot be combined with `--all` or `--with`.

## Common Mistakes

- Omitting the required one-line comment explaining the purpose of each task defined under `apps:` in an ecosystem file.
- Using `pm2 start ecosystem.config.js`. Root `pm2 start` starts the daemon;
  use `pm2 task start` or `pm2 apply` for ecosystem files.
- Calling removed root task verbs such as `pm2 restart` or `pm2 pause`. Put
  lifecycle actions under `pm2 task`.
- Confusing `pm2 task stop` with `pm2 daemon kill` or `pm2 daemon stop`. Always double check if you want to stop a single process or the entire daemon.
- Expecting `pm2 task resume` to reactivate a task that was stopped rather than
  paused.
- Starting a script with a duplicate name but different code. Use `pm2 task delete` first to remove the old entry.
- Using `cron` when you mean `cron_restart` (or vice versa). `cron` = one-shot scheduled run; `cron_restart` = restart an already-running process on schedule.
- Copying Node.js PM2's unsupported `autorestart` field into an ecosystem file.
- Using `pm2 config` to change process definitions; it manages application
  settings, not ecosystem tasks.
- Forgetting that relative `script` paths resolve against the config file's directory, not the shell's CWD when running `pm2 task start`.
- Writing a `workflows:` block or `pm2 workflow ...`. Both are gone: declare
  the task in `apps:` with `subtasks`, and use the `pm2 task` verbs.
- Putting `cron`, `cron_restart`, `max_restarts`, `instances`, or `watch` on a
  subtask, or `script` / `max_restarts` on a task with subtasks. Each is a load
  error, not a silent no-op.
- Looking for a retry command. Restart the subtask that failed: it and its
  downstream run again, every other success is carried over.
- Expecting a subtask to appear in the process table of `pm2 list`. Subtasks
  are one-shot executions and never enter the registry; use `pm2 monitor` or
  `pm2 task show`.
- Setting `web.port` in the config file. Nested keys are silently ignored — use
  the flat `web_port` / `APP_WEB_PORT`.
- Using `pm2 alert` to report that the task failed. Exit non-zero instead;
  failures already reach Slack / `PM2TaskFailed` / the Failed runs table. An
  alert is for something worth attention while the run carries on.
- Passing `--task` from inside a pm2 task. `PM2_TASK` is already set, and the
  explicit name loses the subtask / run attribution.
- Calling `pm2 alert` in a tight loop. Each call posts to Slack directly; only
  Alertmanager de-duplicates (same title within 1 h).
- Expecting an alert when the daemon is down: the call fails with
  `pm2 daemon not reachable`. Handle the error; the task keeps running.
- Assuming the dashboard is private because its port number is in the internal
  segment. The number says "admin console"; the bind is LAN-wide and there is
  no credential check — it exposes every task's configuration and logs.
