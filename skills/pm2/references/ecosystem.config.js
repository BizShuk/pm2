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
//   namespace     string   Group label shown in `pm2 list` (default: "default")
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
// ~/.config/pm2/tasks/logs/<normalised-name>.log and .err, derived from
// the task name so no user-supplied string can steer a log file out of
// the directory pm2 owns. The former config_dir / log_file / out_file /
// error_file fields were removed.
//
// ─── WorkflowConfig fields ─────────────────────────────────────────
//
//   name       string   Required — there is no filename to derive one from
//   namespace     string   Same namespace space as apps (default: "default")
//   stages        []Stage  At least one; started as depends_on allows
//   cron          string   Schedule for the whole workflow
//   cron_restart  string   Schedule that stops the run in flight and reruns all
//   watch         bool     Restart when a script stage's file changes
//   max_restarts  int      Auto-retry a failed run up to N times (default: 0)
//   optional      bool     Register paused unless --all / --with
//   (script, args, instances do not apply: the stages are the command)
//   env        {}       Merged into every script stage
//   cwd        string   Default working directory (default: this file's dir)
//   timeout    string   Go duration, e.g. "30m" — per-stage ceiling
//
// Stage layout: exactly 3 lines per stage, every field written even
// when empty or unused:
//
//   { name: "<stage>", script: "<cmd>", task: "", workflow: "",       // 1: what runs
//     args: [], env: {}, cwd: "", timeout: "",                       // 2: how it runs
//     depends_on: [], continue_on_error: [], paused: false },       // 3: when it runs
//
//   depends_on: [] = root; undefined = previous stage. args/env stay
//   empty on a task / workflow stage. cwd "" inherits the workflow's.
//
// Each stage sets EXACTLY ONE of:
//
//   script  + args/env/cwd   an inline command
//   task    "<name>"         run a registered task's command once
//   workflow "<ref>"         run another workflow inline and wait
//
// args/env/cwd on a task or workflow stage is a load error, not a
// silently ignored field.
//
// ─── Conventions ───────────────────────────────────────────────────
//
//   - One ecosystem.config.js per repo root.
//   - Each task under `apps` MUST have a one-line comment explaining its purpose.
//   - Use `namespace` to group by concern: "Service", "Local", "Agent", "planner".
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
            namespace: "planner",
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
        }
    ],

    // ─── Workflows ─────────────────────────────────────────────────
    //
    // A workflow runs its stages in order and stops at the first
    // failure. Success is exit code 0 and nothing else; a stage runs
    // exactly once and never enters `pm2 list`.
    workflows: [
        // ──────────────────────────────────────────────────────────
        // Pattern A: nightly pipeline mixing all three stage kinds
        // ──────────────────────────────────────────────────────────
        // Flow (arrow = "must finish before"):
        //
        //   pull ──> test ──┐
        //                   ├──> ship ══> workflow ci:deploy (build ──> release)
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
                // Run registered task once without supervisor restart or schedule.
                { name: "test", script: "", task: "Disk Analysis - Daily", workflow: "",
                  args: [], env: {}, cwd: "", timeout: "",
                  depends_on: ["pull"], continue_on_error: [], paused: false },
                // Root, runs alongside "pull".
                { name: "lint", script: "make lint", task: "", workflow: "",
                  args: [], env: {}, cwd: "", timeout: "",
                  depends_on: [], continue_on_error: [], paused: false },
                // Join: run deployment workflow after "test" and "lint" ended.
                // continue_on_error lives on the dependent: "ship" tolerates a
                // failed "lint" but still needs "test" to succeed.
                { name: "ship", script: "", task: "", workflow: "ci:deploy",
                  args: [], env: {}, cwd: "", timeout: "",
                  depends_on: ["test", "lint"], continue_on_error: ["lint"], paused: false }
            ]
        },

        // ──────────────────────────────────────────────────────────
        // Pattern B: a workflow triggered only by webhook
        // ──────────────────────────────────────────────────────────
        // No cron: it runs when something POSTs
        //   /api/webhooks/ci:deploy
        // That endpoint is unauthenticated and reachable from the
        // network by default.
        //
        // Flow:  build ──> release
        {
            name: "deploy",
            namespace: "ci",
            cwd: "/srv/app",
            stages: [
                // Build application assets with a 10-minute timeout ceiling
                { name: "build", script: "./scripts/build.sh", task: "", workflow: "",
                  args: [], env: {}, cwd: "", timeout: "10m",
                  depends_on: [], continue_on_error: [], paused: false },
                // Deploy application release artifacts
                { name: "release", script: "./scripts/release.sh", task: "", workflow: "",
                  args: [], env: {}, cwd: "", timeout: "",
                  depends_on: ["build"], continue_on_error: [], paused: false }
            ]
        }
    ]
};
