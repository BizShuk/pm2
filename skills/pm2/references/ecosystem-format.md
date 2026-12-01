# ecosystem.config.js Format

The file format `pm2 apply` reads: `apps:` (tasks) and `workflows:` (stage graphs).
Commands and behaviour live in [../SKILL.md](../SKILL.md); annotated full examples are
[ecosystem.config.js](ecosystem.config.js) and [hello-world-dag.config.js](hello-world-dag.config.js).

## Apps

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
[references/hello-world-dag.config.js](hello-world-dag.config.js):
`pm2 apply` it, then `pm2 workflow run local:hello-world --wait` (it also runs daily at 17:00).

### Example

Put a flow diagram comment above every workflow you write: `depends_on`,
implicit previous-stage edges, and `continue_on_error` are hard to see in a
flat stage list. Draw an arrow for "must finish before", mark a tolerated
dependency with a dotted edge plus its `continue_on_error`, and note a nested
`workflow:` stage by its key.

Write every stage in exactly three lines, listing **every** stage field even
when it is empty or does not apply, so each stage reads as a complete record:

1. `name`, `script`, `task`, `workflow` — what runs; exactly one of the last
   three is non-empty (`""` for the other two)
2. `args`, `env`, `cwd`, `timeout` — how it runs; `[]` / `{}` / `""` when
   unset. `args` and `env` must stay empty on a `task:` / `workflow:` stage
   (non-empty is a load error); `cwd: ""` inherits the workflow's
3. `depends_on`, `continue_on_error`, `paused` — when it runs; `depends_on: []`
   = root, `depends_on: undefined` = the previous stage (only when that
   default is the point)

```javascript
module.exports = {
    apps: [
        // Run unit test suite once on demand as a workflow stage.
        { name: "Unit Tests - On Demand", script: "./scripts/test.sh", task: "", workflow: "",
          args: [], env: {}, cwd: "", timeout: "",
          depends_on: [], continue_on_error: [], paused: false }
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
                { name: "pull", script: "./scripts/pull.sh", task: "", workflow: "",
                  args: ["--ff-only"], env: {}, cwd: "", timeout: "",
                  depends_on: [], continue_on_error: [], paused: false },
                // Run the registered task once
                { name: "test", script: "", task: "Unit Tests - On Demand", workflow: "",
                  args: [], env: {}, cwd: "", timeout: "",
                  depends_on: ["pull"], continue_on_error: [], paused: false },
                // Root, runs alongside "pull"
                { name: "lint", script: "make lint", task: "", workflow: "",
                  args: [], env: {}, cwd: "", timeout: "",
                  depends_on: [], continue_on_error: [], paused: false },
                // Join: run deployment workflow after "test" and "lint" ended;
                // "ship" decides a failed "lint" does not stop it
                { name: "ship", script: "", task: "", workflow: "ci:deploy",
                  args: [], env: {}, cwd: "", timeout: "",
                  depends_on: ["test", "lint"], continue_on_error: ["lint"], paused: false }
            ]
        },
        // ci:deploy:  push
        {
            name: "deploy",
            namespace: "ci",
            stages: [
                // Deploy application release artifacts
                { name: "push", script: "./scripts/push.sh", task: "", workflow: "",
                  args: [], env: {}, cwd: "", timeout: "",
                  depends_on: [], continue_on_error: [], paused: false }
            ]
        }
    ]
};
```
