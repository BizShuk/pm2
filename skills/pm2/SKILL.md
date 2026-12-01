---
name: pm2
description: Use when managing background processes, daemon lifecycle, cron schedules, ecosystem files, logs, saved process state, or PM2 application configuration through the pm2 command-line tool.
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
- Chaining several tasks into an ordered workflow, running one, or reading a
  workflow's run history.
- Triggering a workflow from an external system through the HTTP webhook.
- Reading a task's trigger history: when it fired, what it exited with.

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

`pm2 workflow` and `pm2 web` have no short alias — the alias table above is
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

| Command                                          | Purpose                                          | Usage / Key Flags                                                                |
| ------------------------------------------------ | ------------------------------------------------ | -------------------------------------------------------------------------------- |
| `pm2 start` / `pm2 daemon start`                 | Spawn the daemon process                         | `--foreground` to run blocking in foreground                                     |
| `pm2 task start [target]` / `pm2 apply [target]` | Apply apps from an ecosystem file or GitHub repo | Defaults to `./ecosystem.config.js`; accepts `--all`, `--with`, `--follow-optional`, `--single`       |
| `pm2 task restart <name\|id\|all>`               | Restart a task                                   | Closes, re-spawns, and re-registers scheduler                                    |
| `pm2 task stop <target>`                         | Stop a task gracefully                           | `SIGTERM` escalated to `SIGKILL` after 5 seconds                                 |
| `pm2 task pause <target>`                        | Suspend a task and its cron schedule             | Removes scheduler entries; status becomes `paused`                               |
| `pm2 task resume <target>`                       | Resume a paused task                             | Re-registers cron and launches the process                                       |
| `pm2 task delete <target>`                       | Remove a task from the registry                  | Removes configuration and stops process                                          |
| `pm2 list` / `pm2 l` / `pm2 ls` / `pm2 status`   | Print a non-interactive process table            | Bordered snapshot; `--no-color` for plain output                                 |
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
2. Purpose — Capital Case words become the task name's Purpose
3. Script
4. Args
5. Instances
6. Watch mode
7. Environment variables
8. Cron schedule — blank skips; `r` chooses one daily time from 02:00 through
   08:00; any other value is kept as the custom cron expression
9. Cron restart — blank skips; `r` and custom cron expressions follow the same
   rules as the cron schedule
10. Max restarts — defaults to `15`
11. CWD — blank uses the ecosystem file directory
12. Optional — option 1 registers the app paused; option 2 makes it required
13. Add another app
14. Write to file

Blank namespace input selects `Agent`. Blank optional input selects option 1,
so the generated app has `optional: true` and is registered paused by
`pm2 task start`.

The wizard does not prompt for log paths, because there are none to set: every
task writes to `~/.config/pm2/tasks/logs/<task-name>.log` and `<task-name>.err`,
derived from the task name. `config_dir`, `log_file`, `out_file`, and
`error_file` no longer exist as ecosystem fields and are ignored if present.

The wizard asks for a `Purpose` instead of a name and generates the `name`
field as `<Purpose> - <Frequency>` (see below), with `Frequency` derived from
the cron schedule. For example, purpose `daily sync` and cron `0 6 * * *`
produce `Daily Sync - Daily`.

### Task naming convention

Task `name` values follow `<Purpose> - <Frequency>`, every term Capital Case.
Purpose says what the task does (name the tool in it when it helps, e.g.
`Vidnote Fetch`); Frequency is derived from the schedule — `Hourly`, `Daily`,
`Weekly`, `Monthly`, `Always` for long-running services, `On Demand` for
optional or manually triggered tasks.

| Example                  | Purpose        | Frequency |
| ------------------------ | -------------- | --------- |
| `Classify Photo - Daily` | Classify Photo | Daily     |
| `Clean Cache - Weekly`   | Clean Cache    | Weekly    |
| `LLM Proxy - Always`     | LLM Proxy      | Always    |

The format is enforced: `pm2 apply` / `pm2 task start` reject an ecosystem
file with any app name outside it, and `pm2 wizard` / `pm2 wizard install`
refuse to write one (including names merged from an existing file).

Names contain spaces, so quote them on the command line
(`pm2 logs "Clean Cache - Weekly"`) and in `task:` stage references.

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

Ecosystem files (`ecosystem.config.js` or `ecosystem.config.json`) define one
or more applications. Relative `script` paths resolve against the config
file's directory. When `cwd` is omitted, that directory also becomes the
task's working directory.

### Task Documentation Convention

Every task declared under `apps:` MUST include a one-line comment directly above
its object declaration explaining its purpose or what it does (e.g.
`// Long-running LLM proxy service routing incoming requests.`). When authoring,
modifying, or generating ecosystem configurations, ensure each task has this
one-line explanation.

### User-Facing AppConfig Fields

| Field          | Type     | Default                           | Description                                           |
| -------------- | -------- | --------------------------------- | ----------------------------------------------------- |
| `name`         | string   | script filename without extension | Process name shown in `pm2 list`                      |
| `namespace`    | string   | `"default"`                       | Group label for organising processes                  |
| `script`       | string   | —                                 | Path or `$PATH`-resolvable command (required)         |
| `args`         | string[] | `[]`                              | Arguments passed to the script                        |
| `instances`    | int      | `1`                               | Number of process copies to spawn                     |
| `env`          | object   | `{}`                              | Environment variables as key-value pairs              |
| `cron`         | string   | `""`                              | 5-field cron expression for a one-shot scheduled task |
| `cron_restart` | string   | `""`                              | 5-field cron expression that restarts a running task  |
| `watch`        | bool     | `false`                           | Restart on script file changes via fsnotify           |
| `max_restarts` | int      | `15`                              | Non-zero-exit restart ceiling                         |
| `cwd`          | string   | ecosystem file directory          | Effective working directory for the child             |
| `optional`     | bool     | `false`                           | Register paused unless selected by start flags        |

This implementation does not define an `autorestart` field. A clean exit stays
stopped; a non-zero exit restarts up to `max_restarts`. Copying
`autorestart` from Node.js PM2 examples has no effect here.

`version`, `config_file`, `base_env`, and `paused` are runtime-managed fields,
not ecosystem choices. The wizard neither prompts for nor emits them.

### `cron` vs `cron_restart`

- `cron`: fires the script once per schedule; the process exits naturally after each run. Use for one-shot tasks (data sync, cleanup, audit).
- `cron_restart`: restarts a long-running process on schedule (e.g., daily memory reset). The process stays online between restarts.

### Usage Patterns

#### Pattern 1 — Long-running daemon (always-on service)

```javascript
// Long-running LLM proxy service routing incoming requests.
{
    name: "LLM Proxy - Always",
    namespace: "Service",
    script: "proxy",
    instances: 1,
    env: { PORT: "8080" }
}
```

Start and forget. pm2 auto-restarts on crash up to `max_restarts`.

#### Pattern 2 — One-shot cron task (daily scan)

```javascript
// Daily disk usage analysis scan executed at 06:00.
{
    name: "Disk Analysis - Daily",
    namespace: "Local",
    script: "dux",
    args: ["scan"],
    cron: "0 6 * * *"
}
```

Runs once at 06:00 daily, exits, waits for the next schedule. Use `pm2 task pause` to suspend, `pm2 task resume` to reactivate.

#### Pattern 3 — Shell script with weekly schedule

```javascript
// Weekly launch audit script executed every Friday at 05:00.
{
    name: "Launch Audit - Weekly",
    namespace: "Local",
    script: "./bin/mac/launch_audit-mac.sh",
    cron: "0 5 * * 5"
}
```

Relative paths resolve against the ecosystem config file's directory, not the CWD.

#### Pattern 4 — AI agent planner on a schedule

```javascript
// Scheduled AI system-planner agent running hourly from 00:00 to 09:00.
{
    name: "System Planner - Hourly",
    script: "agy",
    args: ["--add-dir", "/Users/me/projects/example", "-p", "run /system-planner for current workspace"],
    namespace: "planner",
    instances: 1,
    cron: "10 0-9 * * *",
    watch: false
}
```

Paths must be written literally or relative to the config file (goja provides no `__dirname`).
The task remains idle between `cron` fires.

#### Pattern 5 — CLI tool with arguments (Go binary via `$PATH`)

```javascript
// Weekly Go build cache cleanup running every Friday at 10:00.
{
    name: "Clean Cache - Weekly",
    namespace: "Local",
    script: "go",
    args: ["clean", "-cache"],
    cron: "0 10 * * 5"
}
```

Bare command names are resolved via `$PATH`. No path prefix needed for globally-installed tools.

#### Pattern 6 — Always-on service with arguments

```javascript
// Local Ollama LLM server instance running as a background service.
{
    name: "Ollama Server - Always",
    script: "ollama",
    namespace: "Agent",
    args: ["serve"],
    instances: 1
}
```

Background services that accept subcommands. Grouped under the `Agent` namespace.

#### Pattern 7 — Node.js app with env + `cron_restart`

```javascript
// Node.js API server cluster running 3 instances with daily 04:00 memory-reset restart.
{
    name: "API Server - Always",
    namespace: "Service",
    script: "./server.js",
    instances: 3,
    cron_restart: "0 4 * * *",
    env: { PORT: "3000", NODE_ENV: "production" }
}
```

`cron_restart` differs from `cron`: the process stays online and gets restarted at 04:00 daily (e.g., to reclaim leaked memory).

#### Pattern 8 — File watcher (restart on source changes)

```javascript
// Local development server with auto-restart on file changes.
{
    name: "Dev Server - Always",
    namespace: "Local",
    script: "./main.go",
    watch: true,
    env: { DEBUG: "true" }
}
```

`watch: true` enables fsnotify-based restart whenever the script file changes. Useful during development.

#### Pattern 9 — Custom working directory

```javascript
// Scheduled AI system-planner agent running hourly in a custom working directory.
{
    name: "Gosdk System Planner - Hourly",
    script: "agy",
    args: ["--add-dir", "/Users/shuk/projects/tmp/gosdk", "-p", "'run /system-planner'"],
    namespace: "planner",
    cwd: "/Users/shuk/projects/tmp/gosdk",
    instances: 1,
    cron: "40 0-9 * * *"
}
```

`cwd` sets the working directory for the spawned process. Script paths are still resolved against the config file's directory.

#### Pattern 10 — Multiple cron tasks in the same repo

```javascript
{
    apps: [
        // Clean Go build cache every Friday at 10:00.
        {
            name: "Clean Cache - Weekly",
            namespace: "Local",
            script: "go",
            args: ["clean", "-cache"],
            cron: "0 10 * * 5"
        },
        // Clean Go module download cache every Friday at 10:00.
        {
            name: "Clean ModCache - Weekly",
            namespace: "Local",
            script: "go",
            args: ["clean", "-modcache"],
            cron: "0 10 * * 5"
        }
    ];
}
```

Multiple apps in one config file. Each gets its own name, schedule, and lifecycle.

## Workflows

A workflow is a dependency graph of stages. It is declared in the same
`ecosystem.config.js`, under a new top-level `workflows:` key beside `apps:`.

A stage runs **exactly once**. Success means exit code 0 and nothing else. None
of pm2's supervision behaviour applies to a stage — no auto-restart, no
`cron_restart`, no `watch`, no `instances`. A stage is an execution, not a
registration, so it never appears in `pm2 list`; use `pm2 workflow list` for a
run in flight and `pm2 workflow show` for one that finished.

### Commands

| Command | What it does | Needs the daemon |
| --- | --- | --- |
| `pm2 workflow list` | Declared workflows and their latest outcome | yes |
| `pm2 workflow run <ref> [--wait]` | Trigger one run | yes |
| `pm2 workflow restart <ref> [--stage s] [--wait]` | Re-run everything, or one stage + its downstream | yes |
| `pm2 workflow retry <ref> [--wait]` | Re-run only what the last run did not finish | yes |
| `pm2 workflow pause <ref> [--stage s]` | Disarm cron + stop the run, or hold one stage `pending` | yes |
| `pm2 workflow resume <ref> [--stage s]` | Re-arm cron, or release a held stage | yes |
| `pm2 workflow runs [ref] [--limit N]` | Run history, read from disk | no |
| `pm2 workflow show <run-id> [--logs]` | One run, its stages, its output | no |
| `pm2 web [--no-open]` | Print and open the dashboard URL | yes |

`runs` and `show` read the journal directly, so history survives the daemon
being down and outlives a workflow you deleted. Only the verbs that change
something may auto-start a daemon.

### Two layers of operations

A workflow is a set of task runs, so it gets the task operations on two
layers — the whole workflow, or one stage of it (`--stage`, or the stage list
in `pm2 monitor`):

| Verb | Workflow layer | Stage layer (`--stage <name>`) |
| --- | --- | --- |
| `restart` | Stop the run in flight, run every stage again | Run that stage and everything downstream of it; other stages keep their last successful result |
| `retry` | Run only what the last run did not finish successfully (failed, cancelled, pending); successes are carried over | — (run-wide) |
| `pause` | Disarm the cron schedule and stop the run in flight | The stage stays `pending` in later runs, and so does its downstream |
| `resume` | Re-arm the schedule (starts no run) | Let the stage run again |
| `delete` | Unregister the workflow | — (stages live in the ecosystem file) |

Pause state belongs to the daemon: re-applying the file never resumes a paused
workflow or stage. Pausing silences the schedule only — `run`, the webhook,
and a nested call still start the workflow. A stage carried over by `retry` or
a stage restart shows `success` with no new log; `pm2 workflow show` names the
run it came from.

`pm2 monitor` lists workflows in their namespace, after its processes, marked
`◆` with their state where a process shows its uptime. On a workflow row: `r`
restart, `t` retry, `p` pause/resume, `d` delete; the right pane shows the
workflow's fields and stages above the run log — every stage's output in
order, each line prefixed `[stage]`. `⏎` enters the stage list, where `↑↓`
picks a stage, `r` restarts it with its downstream, `p` pauses/resumes it, and
the log becomes that stage's own; `esc` returns to the run log. Each stage
shows its status in the run in flight, or in the last run.

Every failed script or task stage sends its own Slack message, exactly as a
failed task does (same credentials, same `PM2 Task Failed` format). The task
is shown as `<workflow>/<stage>`, with the workflow, run ID, stage position,
trigger, exit reason, the stages not started yet, and the stage log's last 10
lines. A `workflow:` stage is not reported itself: its child's stages
already were.

`<ref>` is `namespace:name`, or a bare `name` when it is unambiguous.

### Workflow fields

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `name` | string | — | Required; no filename to derive one from |
| `namespace` | string | `"default"` | Same namespace space as apps; the monitor lists the workflow under it |
| `stages` | object[] | — | At least one; started as their `depends_on` allow |
| `cron` | string | `""` | Schedule; a fire while a run is in flight is recorded `skipped` |
| `cron_restart` | string | `""` | Schedule that stops the run in flight and runs everything again |
| `watch` | bool | `false` | Restart when a script stage's file (`./x`) changes; inline commands are not watched |
| `max_restarts` | int | `0` | Auto-retry a failed run (failed stages only) after 30 s, up to N times in a row |
| `optional` | bool | `false` | Register paused unless `--all` or `--with <name>` |
| `env` | object | `{}` | Merged into every script stage, under the stage's own `env` |
| `cwd` | string | ecosystem file directory | Default working directory for stages |
| `timeout` | string | `""` | Go duration (`30m`); default ceiling for each stage |

A workflow takes every task field that can apply to a graph of stages. Three
cannot: `script` and `args` (the stages are the command) and `instances` (a
workflow runs one run at a time). `max_restarts` defaults to `0`, not the
task's `15`: a failed run was already reported, and retrying repeats its
stages' side effects.

### Stage fields

Exactly one of `script`, `task`, or `workflow` per stage. Declaring none or
several is a load error naming what it actually found.

| Field | Applies to | Description |
| --- | --- | --- |
| `name` | all | Defaults to `stage-N` |
| `script` + `args` + `env` + `cwd` | script stage | An inline command |
| `task` | task stage | Run a registered task's command once |
| `workflow` | workflow stage | Run another workflow inline and wait for it |
| `timeout` | all | Overrides the workflow's |
| `depends_on` | all | Stage names that must finish first. Absent = the previous stage; `[]` = root |
| `continue_on_error` | all | List of this stage's dependencies whose failure it tolerates (it still runs) |

`args`, `env`, and `cwd` on a task or workflow stage are a **load error**, not
a field that quietly does nothing: a task stage runs the referenced task's own
command and environment.

A `task:` stage ignores `instances`, `cron`, `cron_restart`, `watch`,
`max_restarts`, `paused`, and `optional` — those describe how a task is
supervised, which has no meaning for a single execution. Pairing
`optional: true` with a `task:` stage is the intended way to declare a task
that only ever runs as part of a workflow.

### Dependencies and stage status

After every stage ends, a check round starts each `pending` stage whose
dependencies are all satisfied: `success`, or `failed` when the waiting stage
lists that dependency in its `continue_on_error`. Stages with nothing left to
wait for run concurrently.

| Status | Meaning | Releases dependents |
| --- | --- | --- |
| `pending` | Not started; blocked by a failed dependency stays here | — |
| `running` | In flight (live view only) | — |
| `success` | Exited 0 (finished) | yes |
| `failed` | Non-zero exit, signal, timeout, launch error | only dependents listing it in `continue_on_error` |
| `cancelled` | Stopped with its run | no |

```text
A -> B          A success → B runs;  A failed → B stays pending
A -> B <- C     A, C start together; B starts only after both finished
A -> B, A -> D  A failed; B has continue_on_error: ["A"] → B runs, D stays pending
```

- No `depends_on` anywhere = the old linear behaviour: stop at first failure.
- A failure blocks only its own downstream branch; unrelated stages carry on.
- The decision is the dependent's: `continue_on_error` sits on the waiting
  stage and names only its own dependencies (anything else is a load error).
- The run is `success` only when every stage is `success`; a tolerated failure
  still makes the run `failed`, and still sends that stage's Slack message.
- Unknown name, self-dependency, repeated name, or a cycle is a load error.
- Two concurrent stages calling the same child `workflow:` collide on single
  flight; the second fails.

A runnable demo (two-way join, one failure tolerated by one dependent and
blocking another, a hard failure blocking its branch, an independent root, and
the implicit previous-stage dependency) is
[references/hello-world-dag.config.js](references/hello-world-dag.config.js):
`pm2 apply` it, then `pm2 workflow run local:hello-world --wait` (it also runs daily at 17:00).

### Example

Put a flow diagram comment above every workflow you write: `depends_on`,
implicit previous-stage edges, and `continue_on_error` are hard to see in a
flat stage list. Draw an arrow for "must finish before", mark a tolerated
dependency with a dotted edge plus its `continue_on_error`, and note a nested
`workflow:` stage by its key.

```javascript
module.exports = {
    apps: [
        // Run unit test suite once on demand as a workflow stage.
        { name: "Unit Tests - On Demand", script: "./scripts/test.sh", optional: true }
    ],
    workflows: [
        // ci:nightly  (cron 02:00; arrow = "must finish before")
        //
        //   pull ──> test ──┐
        //                   ├──> ship ══> workflow ci:deploy (push)
        //   lint ┄┄┄┄┄┄┄┄┄┄┄┘
        //          ┄ continue_on_error: ["lint"] → a failed lint does not block ship
        {
            name: "nightly",
            namespace: "ci",
            cron: "0 2 * * *",
            timeout: "30m",
            env: { CI: "1" },
            stages: [
                // Inline command to fast-forward pull the latest code
                { name: "pull", script: "./scripts/pull.sh", args: ["--ff-only"] },
                // No depends_on: waits for the previous stage ("pull")
                { name: "test", task: "Unit Tests - On Demand" },
                // depends_on: [] → root, runs alongside "pull"
                { name: "lint", script: "make lint", depends_on: [] },
                // Join: run deployment workflow after "test" and "lint" ended;
                // "ship" decides a failed "lint" does not stop it
                { name: "ship", workflow: "ci:deploy", depends_on: ["test", "lint"], continue_on_error: ["lint"] }
            ]
        },
        // ci:deploy:  push
        {
            name: "deploy",
            namespace: "ci",
            stages: [
                // Deploy application release artifacts
                { name: "push", script: "./scripts/push.sh" }
            ]
        }
    ]
};
```

### Workflows calling workflows

A `workflow:` stage runs the child inline and waits for it; the child's outcome
is the stage's outcome. Four guards stop a loop:

1. A cycle among declared `workflow:` stages fails the whole `pm2 apply`,
   naming the path (`ci:a -> ci:b -> ci:a`).
2. A nested call to a workflow already on the current chain fails that stage.
   Nesting is capped at 8 deep.
3. A stage script calling `pm2 workflow run` / `restart` / `retry` inherits
   the chain through `PM2_WORKFLOW_CHAIN`; re-triggering a workflow it
   descends from is refused as a cycle, even fire-and-forget.
4. **A workflow can only have one run in flight.** The webhook carries no
   chain, so this is what bounds a loop through it.

A cron fire that lands on a running workflow is recorded `skipped` and dropped
— the workflow runs late rather than being truncated and restarted. An explicit
trigger gets an error instead, because somebody is waiting for the answer.

## Webhook

`pm2 daemon start` also starts an HTTP server. `pm2 web` prints and opens
its URL; `pm2 daemon status` shows the address.

```bash
curl -X POST http://<host>:8502/api/webhooks/ci:nightly \
     -H 'Content-Type: application/json' \
     -d '{"params": {"DATE": "2026-08-28"}}'
# → 202 {"run_id":"20260828T030012-a1b2c3","workflow":"ci:nightly","status":"queued"}
```

`This endpoint is reachable from the local network and checks no credential.`
There is no tunnel and no internet exposure — the LAN is the boundary. Anyone
on it who can reach port 8502 can trigger a workflow, and a workflow stage runs
a shell command; treat reachability as equivalent to shell access on the
machine. Restrict it with `pm2 daemon start --web-host 127.0.0.1`, or disable
the server entirely with `--web-port 0`.

A request carrying a browser `Origin` that does not match the address it was
sent to is refused with `403` — that is what stops a page on another site
triggering a workflow from a visitor's browser. A client sending no `Origin`
(curl, CI, a script) is unaffected.

`Content-Type: application/json` is required. This is content negotiation, but
it also means a cross-origin POST from a page in someone's browser has to clear
a CORS preflight that pm2 never answers.

| Response | Meaning |
| --- | --- |
| `202` | Run started. `Location` points at it; poll rather than waiting on the connection |
| `400` | Malformed body, unknown field, or an invalid param name |
| `404` | No such workflow (the error does not list the known ones) |
| `409` | A run of this workflow is already in flight, with its run id |
| `415` | Missing or wrong `Content-Type` |
| `403` | A browser `Origin` that does not match the address requested |
| `429` | More than 10 triggers for this workflow in a minute |
| `503` | Too many workflow runs in flight |

The 202 does not echo `params` back.

### HTTP endpoints

Everything else is read-only. `There is no task-mutating endpoint` — nothing
over HTTP can restart, stop, or delete a task.

```
GET  /                                            dashboard
GET  /healthz
GET  /api/status                                  daemon info
GET  /api/tasks                                   live task table
GET  /api/tasks/runs?name=&limit=&status=         task trigger history
GET  /api/workflows                               declared workflows
GET  /api/workflows/runs?limit=                   runs, in flight first
GET  /api/workflows/runs/{runID}                  one run and its stages
GET  /api/workflows/runs/{runID}/logs/{stage}     stage output (text/plain)
POST /api/webhooks/{workflow}                     trigger a run
```

Port `8502` (internal admin segment) and host `0.0.0.0` are the defaults; override with `--web-host` /
`--web-port`, or the flat env vars `APP_WEB_HOST` / `APP_WEB_PORT`. Nested
config keys such as `web.port` are silently ignored — always use the flat form.

## Run history

Both journals are append-only JSONL under the state directory, one line per
**finished** run:

```
~/.config/pm2/tasks/runs/YYYY-MM-DD.jsonl        task runs
~/.config/pm2/workflows/runs/YYYY-MM-DD.jsonl    workflow runs
~/.config/pm2/workflows/logs/<wf>.<runID>.<stage>.log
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
        { name: "Planner - On Demand", script: "./planner.sh", optional: true }
    ]
};
```

- `pm2 task start ./ecosystem.config.js` — starts `Daily Report - Daily` and registers `Planner - On Demand` paused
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
- Putting `args`, `env`, or `cwd` on a `task:` or `workflow:` stage. Those apply
  only to a `script` stage and are rejected at load rather than ignored.
- Expecting a workflow stage to appear in `pm2 list`. Stages are one-shot
  executions and never enter the registry; use `pm2 workflow list` / `show`.
- Expecting a failing stage to be retried. `max_restarts` does not apply to a
  stage; exit non-zero and the run stops there.
- Setting `web.port` in the config file. Nested keys are silently ignored — use
  the flat `web_port` / `APP_WEB_PORT`.
- Assuming the webhook is protected because its port number is in the internal
  segment. The number says "admin console"; the bind is LAN-wide and there is
  no credential check.
