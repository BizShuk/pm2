# ecosystem.config.js Format

The file format `pm2 apply` reads: one `apps:` list, where every entry is a task —
a script task (`script`) or a task with subtasks (`subtasks`).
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
| `namespace`    | string   | `"Default"` (Capital Case)                       | Group label for organising processes                  |
| `script`       | string   | —                                 | Path or `$PATH`-resolvable command (required)         |
| `args`         | string[] | `[]`                              | Arguments passed to the script                        |
| `instances`    | int      | `1`                               | Number of process copies to spawn                     |
| `env`          | object   | `{}`                              | Non-secret variables; saved in `dump.json`. Keep credentials in the shell profile or `~/.config/<app>/.env` |
| `cron`         | string   | `""`                              | 5-field cron expression for a one-shot scheduled task |
| `cron_restart` | string   | `""`                              | 5-field cron expression that restarts a running task  |
| `watch`        | bool     | `false`                           | Restart on script file changes via fsnotify           |
| `max_restarts` | int      | `15`                              | Non-zero-exit restart ceiling                         |
| `cwd`          | string   | ecosystem file directory          | Effective working directory for the child             |
| `optional`     | bool     | `false`                           | Register paused unless selected by start flags        |
| `hooks`        | object   | `{}`                              | Phase → shell commands run by the daemon (see below)  |

This implementation does not define an `autorestart` field. A clean exit stays
stopped; a non-zero exit restarts up to `max_restarts`. Copying
`autorestart` from Node.js PM2 examples has no effect here.

`version`, `config_file`, `base_env`, and `paused` are runtime-managed fields,
not ecosystem choices. The wizard neither prompts for nor emits them.

### `hooks`

Phase → list of shell commands, run by the daemon when the task reaches that
phase. Allowed phases: `start`, `success`, `failed`, `skipped`, `end`,
`restarting`, `errored`, `alert` (the task raised one with `pm2 alert`);
anything else is a load error.

```javascript
hooks: {
    failed:  ["./notify-me.sh"],                          // event JSON on stdin
    success: ["curl -fsS https://hc-ping.example/abc"],   // dead-man's switch
},
```

Each command runs via `bash -c` in the task's `cwd` and environment, gets the
event as JSON on stdin plus `PM2_HOOK_PHASE` / `PM2_HOOK_TASK` /
`PM2_HOOK_SCOPE` / `PM2_HOOK_RUN_ID` / `PM2_HOOK_STATUS` /
`PM2_HOOK_EXIT_CODE`, is killed after 30 s, and never affects the run. A
subtask's events (`scope: "subtask"`, full name in `task`) reach its task's
hooks; a subtask cannot declare its own.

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
    namespace: "Planner",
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
    namespace: "Planner",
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

## Tasks with subtasks

An `apps:` entry with `subtasks` instead of `script` is a task with subtasks: a
pure container that runs its subtasks by their dependencies, each exactly once.
A subtask holds a `script` or further `subtasks` (a group). The old
`workflows:` block is a load error.

### Field matrix

A ✗ is a load error where it appears — the field could not take effect there,
so it is never silently ignored.

| Field | Script task | Task with subtasks | Subtask |
| --- | --- | --- | --- |
| `name` | required; `<Project> <Purpose> - <Frequency>` | required; `<Project> <Purpose> - <Frequency>` | default `subtask-N`; unique among siblings |
| `namespace` | default `"Default"` (Capital Case) | default `"Default"` (Capital Case) | ✗ |
| `script` | required | ✗ | required unless `subtasks` |
| `subtasks` | — (makes it the other kind) | required, ≥ 1 | makes it a group; excludes `script` |
| `args` | `[]` | ✗ | script subtask only |
| `env` | merged over the inherited env | applied to every subtask | script subtask only; over the task's |
| `cwd` | ecosystem file directory | ecosystem file directory | script subtask only; `""` = the task's |
| `timeout` | ✗ | default ceiling per subtask | script subtask only; overrides the task's |
| `depends_on` | ✗ | ✗ | sibling names; absent = previous sibling, `[]` = starts with its parent |
| `continue_on_error` | ✗ | ✗ | its own dependencies whose failure it tolerates |
| `paused` | runtime state | runtime state | runtime state; `false` when written |
| `cron` | starts the script | starts a run | ✗ |
| `watch` | restart on script change | restart when a script subtask's `./` file changes | ✗ |
| `optional` | register paused unless selected | register paused unless selected | ✗ |
| `hooks` | phase → commands | phase → commands; also gets its subtasks' events | ✗ |
| `instances` | `1` | ✗ | ✗ |
| `cron_restart` | restarts the running process | ✗ | ✗ |
| `max_restarts` | `15` | ✗ | ✗ |

Only a top-level script task is supervised. A subtask is a one-shot execution:
no auto-restart, no schedule, no instances. No name may contain `/` — it joins
a subtask to its parent in a full name (`ci:Build - Daily/test/unit`), which is
how every `pm2 task` verb addresses a subtask. Keys are unique across both
kinds of task.

### Dependencies and subtask status

After every subtask ends, a check round starts each `pending` subtask whose
dependencies are all satisfied: `success`, or `failed` when the waiting
subtask lists that dependency in its `continue_on_error`. Subtasks with nothing
left to wait for run concurrently. The run ends when nothing is running and
nothing pending can start.

| Status | Meaning | Releases dependents |
| --- | --- | --- |
| `pending` | Not started; blocked by a dependency, or paused | — |
| `running` | In flight (live view only) | — |
| `success` | Exited 0 (finished) | yes |
| `failed` | Non-zero exit, signal, timeout, launch error | only dependents listing it in `continue_on_error` |
| `cancelled` | Stopped with its run | no |

```text
A -> B          A success → B runs;  A failed → B stays pending
A -> B <- C     A, C start together; B starts only after both finished
A -> B, A -> D  A failed; B has continue_on_error: ["A"] → B runs, D stays pending
G{x, y} -> B    group G: B starts after x AND y; G's roots start when G's deps allow
```

- No `depends_on` anywhere = linear: each subtask waits for the one before it.
- A failure blocks only its own downstream branch; unrelated subtasks carry on.
- The decision is the dependent's: `continue_on_error` sits on the waiting
  subtask and names only its own dependencies (anything else is a load error).
  Naming a group tolerates a failure of any subtask in it; one inside it that
  never ran still blocks.
- The run is `success` only when every subtask is `success`. A tolerated
  failure, or a subtask left `pending` because it (or a dependency) is paused,
  makes the run `failed`. Each failed subtask sends its own Slack message.
- Unknown name, self-dependency, repeated name, or a cycle among siblings is a
  load error naming the subtask by full path.

A runnable demo (a group joining two roots, one failure tolerated by one
dependent and blocking another, a hard failure blocking its branch, an
independent root, and the implicit previous-sibling dependency) is
[hello-world-dag.config.js](hello-world-dag.config.js): `pm2 apply` it, then
`pm2 task restart "local:Hello World - Daily" --wait` (it also runs daily at 17:00).

### Example

Put a flow diagram comment above every task with subtasks: `depends_on`,
implicit previous-sibling edges, groups, and `continue_on_error` are hard to
see in a flat list. Draw an arrow for "must finish before", box a group, and
mark a tolerated dependency with a dotted edge plus its `continue_on_error`.

Write every subtask in exactly three lines, listing **every** subtask field
even when it is empty or does not apply, so each reads as a complete record:

1. `name`, `script`, `subtasks` — what runs; exactly one of `script` (a
   command) or `subtasks` (a group) is non-empty
2. `args`, `env`, `cwd`, `timeout` — how it runs; `[]` / `{}` / `""` when
   unset, and always empty on a group (non-empty is a load error); `cwd: ""`
   inherits the task's
3. `depends_on`, `continue_on_error`, `paused` — when it runs;
   `depends_on: []` = starts with its parent, `depends_on: undefined` = the
   previous sibling (only when that default is the point)

A group's own `subtasks` list nests inside its first line; its children
follow the same three-line layout, indented one level.

```javascript
module.exports = {
    apps: [
        // Nightly build: pull, test in parallel, ship even if lint fails.
        //
        //   pull ──> ┌ test ─────────┐ ──> ship
        //            │ unit   lint   │      ┊ continue_on_error: ["test"]
        //            └───────────────┘      → a failure inside test does not block ship
        {
            name: "Nightly Build - Daily",
            namespace: "CI",
            cron: "0 2 * * *",
            timeout: "30m",
            env: { CI: "1" },
            subtasks: [
                // Fast-forward pull the latest code
                { name: "pull", script: "./scripts/pull.sh", subtasks: [],
                  args: ["--ff-only"], env: {}, cwd: "", timeout: "",
                  depends_on: [], continue_on_error: [], paused: false },
                // Group: unit and lint run side by side after pull
                { name: "test", script: "", subtasks: [
                    // Unit test suite
                    { name: "unit", script: "go test ./...", subtasks: [],
                      args: [], env: {}, cwd: "", timeout: "",
                      depends_on: [], continue_on_error: [], paused: false },
                    // Static analysis
                    { name: "lint", script: "make lint", subtasks: [],
                      args: [], env: {}, cwd: "", timeout: "",
                      depends_on: [], continue_on_error: [], paused: false }
                  ],
                  args: [], env: {}, cwd: "", timeout: "",
                  depends_on: ["pull"], continue_on_error: [], paused: false },
                // Push the release once the whole test group ended
                { name: "ship", script: "./scripts/push.sh", subtasks: [],
                  args: [], env: {}, cwd: "", timeout: "10m",
                  depends_on: ["test"], continue_on_error: ["test"], paused: false }
            ]
        }
    ]
};
```
