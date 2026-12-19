// ecosystem.config.js — Comprehensive reference for pm2
//
// Place this file at the repo root. pm2 resolves relative `script`
// paths against the directory of this config file, not the CWD.
//
// Supported formats: .js (module.exports = {...}) and .json.
// The .js format is preferred because it supports comments.
//
// The .js file is evaluated by goja, NOT by Node. There is no `require`,
// no `__dirname`, and no `process` — paths must be written literally.
// Relative paths are resolved against this file's directory anyway, so
// __dirname was never needed.
//
// ─── AppConfig fields ──────────────────────────────────────────────
//
//   name          string   Process name (default: script filename)
//   namespace     string   Group label shown in `pm2 list` (default: "Default"; Capital Case)
//   script        string   Path or $PATH-resolvable command (required)
//   args          []string Arguments passed to the script
//   instances     int      Number of process copies (default: 1)
//   env           {}       Environment variables as key-value pairs
//   cron          string   5-field cron expression — one-shot scheduled task
//   cron_restart  string   5-field cron expression — restarts a running process
//   watch         bool     Restart on file changes via fsnotify (default: false)
//   max_restarts  int      Crash-restart ceiling (default: 15)
//   cwd           string   Working directory (default: ecosystem file directory)
//   optional      bool     Register paused unless selected (default: false)
//
// Runtime-managed fields version, config_file, base_env, and paused are
// intentionally excluded. This Go implementation does not support the
// Node.js PM2 `autorestart` field.
//
// Log paths are NOT configurable. Every task writes to
// ~/.config/<cwd-last-folder>/logs/<normalised-name>.log and .err
// (falling back to ~/.config/pm2/tasks/logs/ when cwd is empty or "/"),
// derived from the task's cwd and normalised name. The former
// config_dir / log_file / out_file / error_file fields were removed.
//
// ─── Task with subtasks: an apps entry with `subtasks` ──────────────
//
//   name          string   Required; <Purpose> - <Frequency>
//   namespace     string   Same namespace space as script tasks (default: "Default"; Capital Case)
//   subtasks      []       At least one; started as depends_on allows
//   cron          string   Schedule that starts a run (only a top-level task has one)
//   watch         bool     Restart when a script subtask's file changes
//   optional      bool     Register paused unless --all / --with
//   env           {}       Merged into every script subtask
//   cwd           string   Default working directory (default: this file's dir)
//   timeout       string   Go duration, e.g. "30m" — per-subtask ceiling
//   (script, args, instances, cron_restart, max_restarts: load error)
//
// Subtask layout: exactly 3 lines per subtask, every field written even
// when empty or unused:
//
//   { name: "<sub>", script: "<cmd>", subtasks: [],                  // 1: what runs
//     args: [], env: {}, cwd: "", timeout: "",                       // 2: how it runs
//     depends_on: [], continue_on_error: [], paused: false },       // 3: when it runs
//
//   depends_on: [] = starts with its parent; undefined = previous sibling.
//   A group sets script: "" and nests its subtasks on line 1; its line 2
//   stays empty. cwd "" inherits the task's.
//
// Each subtask sets EXACTLY ONE of:
//
//   script  + args/env/cwd/timeout   a command, run once (exit 0 = success)
//   subtasks                         a group, done when its whole subtree is
//
// cron, cron_restart, max_restarts, instances, watch on a subtask are a
// load error, not silently ignored fields. Address a subtask by full
// name: pm2 task restart "ci:Nightly Build - Daily/test/unit".
//
// ─── Conventions ───────────────────────────────────────────────────
//
//   - One ecosystem.config.js per repo root.
//   - Each task under `apps` MUST have a one-line comment explaining its purpose.
//   - Use `namespace` to group by concern: "Service", "Local", "Agent", "Planner".
//   - For one-shot cron tasks: set `cron` (not `cron_restart`).
//   - For long-running daemons that restart on a schedule: set `cron_restart`.
//   - Log paths are derived from the task name; they are not configurable.
//   - A workflow stage runs exactly once. Auto-restart, cron_restart,
//     watch and instances do not apply to it.
//

module.exports = {
    apps: [
        // ──────────────────────────────────────────────────────────
        // Pattern 1: Long-running daemon (always-on service)
        // ──────────────────────────────────────────────────────────
        // Long-running LLM proxy service routing incoming requests.
        {
            name: "LLM Proxy - Always",
            namespace: "Service",
            script: "proxy",
            instances: 1,
            env: {
                PORT: "8080",
                LOG_LEVEL: "info"
            }
        },

        // ──────────────────────────────────────────────────────────
        // Pattern 2: One-shot cron task (daily scan)
        // ──────────────────────────────────────────────────────────
        // `cron` fires the script once per schedule; the process
        // exits naturally after each run.
        // Daily disk usage analysis scan executed at 06:00.
        {
            name: "Disk Analysis - Daily",
            namespace: "Local",
            script: "dux",
            args: ["scan"],
            cron: "0 6 * * *"
        },

        // ──────────────────────────────────────────────────────────
        // Pattern 3: Shell script with weekly schedule
        // ──────────────────────────────────────────────────────────
        // Relative paths resolve against this config file's directory.
        // Weekly launch audit script executed every Friday at 05:00.
        {
            name: "Launch Audit - Weekly",
            namespace: "Local",
            script: "./bin/mac/launch_audit-mac.sh",
            cron: "0 5 * * 5"
        },

        // ──────────────────────────────────────────────────────────
        // Pattern 4: AI agent planner on a schedule
        // ──────────────────────────────────────────────────────────
        // Note the literal path: goja provides no __dirname.
        // Scheduled AI system-planner agent running hourly from 00:00 to 09:00.
        {
            name: "System Planner - Hourly",
            script: "agy",
            args: [
                "--add-dir",
                "/Users/me/projects/example",
                "-p",
                "run /system-planner for current workspace"
            ],
            namespace: "Planner",
            instances: 1,
            cron: "10 0-9 * * *",
            watch: false
        },

        // ──────────────────────────────────────────────────────────
        // Pattern 5: CLI tool with arguments (Go binary)
        // ──────────────────────────────────────────────────────────
        // Bare command names are resolved via $PATH.
        // Weekly Go build cache cleanup running every Friday at 10:00.
        {
            name: "Clean Cache - Weekly",
            namespace: "Local",
            script: "go",
            args: ["clean", "-cache"],
            cron: "0 10 * * 5"
        },

        // ──────────────────────────────────────────────────────────
        // Pattern 6: Always-on service with custom working directory
        // ──────────────────────────────────────────────────────────
        // Local Ollama LLM server instance running as a background service.
        {
            name: "Ollama Server - Always",
            script: "ollama",
            namespace: "Agent",
            args: ["serve"],
            instances: 1
        },

        // ──────────────────────────────────────────────────────────
        // Pattern 7: Node.js app with env + cron_restart
        // ──────────────────────────────────────────────────────────
        // `cron_restart` restarts a long-running process on schedule
        // (e.g., daily memory reset). The process stays online
        // between restarts.
        // Node.js API server cluster running 3 instances with daily 04:00 memory-reset restart.
        {
            name: "API Server - Always",
            namespace: "Service",
            script: "./server.js",
            instances: 3,
            cron_restart: "0 4 * * *",
            env: {
                PORT: "3000",
                NODE_ENV: "production"
            }
        },

        // ──────────────────────────────────────────────────────────
        // Pattern 8: File watcher (restart on source changes)
        // ──────────────────────────────────────────────────────────
        // Local development server with auto-restart on source file changes.
        {
            name: "Dev Server - Always",
            namespace: "Local",
            script: "./main.go",
            watch: true,
            env: {
                DEBUG: "true"
            }
        },

        // ─── Tasks with subtasks ───────────────────────────────────
        //
        // An apps entry with `subtasks` runs them by their dependencies,
        // each exactly once. Success is exit code 0 and nothing else; a
        // subtask never enters the process table of `pm2 list`.

        // ──────────────────────────────────────────────────────────
        // Pattern A: nightly pipeline with a group and a tolerated failure
        // ──────────────────────────────────────────────────────────
        // Flow (arrow = "must finish before"; a box is a group):
        //
        //   pull ──> ┌ test ───────────┐ ──> ship ──> ┌ deploy ────────────┐
        //            │ unit    lint    │      ┊       │ build ──> release  │
        //            └─────────────────┘      ┊       └────────────────────┘
        //                    ┊ continue_on_error: ["test"] → a failed lint does not block ship
        // Nightly CI: pull, test in parallel, ship and deploy.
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
                // Group: unit and lint run side by side once pull finished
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
                // Package the release; tolerates a failure inside the test group
                { name: "ship", script: "./scripts/package.sh", subtasks: [],
                  args: [], env: {}, cwd: "", timeout: "",
                  depends_on: ["test"], continue_on_error: ["test"], paused: false },
                // Group: build then release, after ship
                { name: "deploy", script: "", subtasks: [
                    // Build application assets with a 10-minute ceiling
                    { name: "build", script: "./scripts/build.sh", subtasks: [],
                      args: [], env: {}, cwd: "/srv/app", timeout: "10m",
                      depends_on: [], continue_on_error: [], paused: false },
                    // Deploy application release artifacts
                    { name: "release", script: "./scripts/release.sh", subtasks: [],
                      args: [], env: {}, cwd: "/srv/app", timeout: "",
                      depends_on: ["build"], continue_on_error: [], paused: false }
                  ],
                  args: [], env: {}, cwd: "", timeout: "",
                  depends_on: ["ship"], continue_on_error: [], paused: false }
            ]
        },

        // ──────────────────────────────────────────────────────────
        // Pattern B: an on-demand task with subtasks
        // ──────────────────────────────────────────────────────────
        // No cron: it runs when someone restarts it —
        //   pm2 task restart "ci:Rollback - On Demand" --wait
        //
        // Flow:  snapshot ──> restore
        // Roll production back to the previous release on demand.
        {
            name: "Ci Rollback - On Demand",
            namespace: "CI",
            optional: true,
            cwd: "/srv/app",
            subtasks: [
                // Snapshot the current state before touching anything
                { name: "snapshot", script: "./scripts/snapshot.sh", subtasks: [],
                  args: [], env: {}, cwd: "", timeout: "5m",
                  depends_on: [], continue_on_error: [], paused: false },
                // Restore the previous release
                { name: "restore", script: "./scripts/restore.sh", subtasks: [],
                  args: ["--previous"], env: {}, cwd: "", timeout: "",
                  depends_on: undefined /* omitted → previous sibling */, continue_on_error: [], paused: false }
            ]
        }
    ]
};
