// Hello world as a task with subtasks.
//
//   pm2 apply hello-world-dag.config.js
//   pm2 task restart "local:Hello World - Daily" --wait
//
// It also runs on its own every day at 17:00 (cron "0 17 * * *").
//
// Graph (arrow = "must finish before"; a box is a group):
//
//   ┌ greet ─────────────────────┐
//   │ hello ──┐                  │
//   │         ├──> compose       │ ──┬──> decorate ──> print
//   │ world ──┘                  │   │      ^
//   └────────────────────────────┘   │      ┊ continue_on_error: ["spellcheck"]
//   spellcheck (fails) ┄┄┄┄┄┄┄┄┄┄┄┄┄┄┼┄┄┄┄┄┄┘
//        │                           │
//        └──> proofread              └──> upload ──> announce
//             (no tolerance,              (fails)    (stays pending)
//              stays pending)
//
//   lucky-number           (independent root)
//
// A dependency on the group "greet" is a dependency on every subtask inside
// it: decorate and upload wait for hello, world AND compose.
//
// continue_on_error is declared on the DEPENDENT subtask, as a list of its own
// dependencies whose failure it can live with. "spellcheck" fails once, and
// its two consumers decide differently: "decorate" goes on, "proofread" waits
// forever.
//
// Expected result (pm2 task show <run-id>):
//
//   subtask        status    why
//   greet/hello    success   root of the group; the group itself is a root
//   greet/world    success   root of the group
//   greet/compose  success   >1 dependency: waits for hello AND world
//   spellcheck     failed    exits 1
//   lucky-number   success   root, unrelated to every other branch
//   decorate       success   greet succeeded; spellcheck failed but is tolerated
//   print          success   no depends_on → waits for the sibling declared before it (decorate)
//   proofread      pending   spellcheck failed and proofread does not tolerate it
//   upload         failed    exits 2
//   announce       pending   its dependency upload failed, so it is never started
//
//   run status: failed (any failed or never-run subtask means the run is not a success)
//   run error:  subtask 4 ("spellcheck") exited 1; subtask 9 ("upload") exited 2; not run: proofread, announce

const DIR = "/tmp/pm2-hello-world-dag";

module.exports = {
    apps: [
        // Demo pipeline: greet in a group, tolerate one failure, block on another.
        {
            name: "Hello World - Daily",
            namespace: "Local",
            cron: "0 17 * * *", // every day at 17:00
            timeout: "1m",
            env: { DIR },
            subtasks: [
                // Group: depends_on: [] makes it start with the run; its own
                // roots start as soon as the group may.
                { name: "greet", script: "", subtasks: [
                    { name: "hello", script: 'mkdir -p "$DIR" && sleep 1 && echo hello > "$DIR/hello" && echo "wrote hello"', subtasks: [],
                      args: [], env: {}, cwd: "", timeout: "",
                      depends_on: [], continue_on_error: [], paused: false },
                    { name: "world", script: 'mkdir -p "$DIR" && sleep 2 && echo world > "$DIR/world" && echo "wrote world"', subtasks: [],
                      args: [], env: {}, cwd: "", timeout: "",
                      depends_on: [], continue_on_error: [], paused: false },
                    // Join with >1 dependency: starts only after BOTH hello (1 s)
                    // and world (2 s) succeeded.
                    { name: "compose", script: 'echo "$(cat "$DIR/hello") $(cat "$DIR/world")" > "$DIR/greeting" && cat "$DIR/greeting"', subtasks: [],
                      args: [], env: {}, cwd: "", timeout: "",
                      depends_on: ["hello", "world"], continue_on_error: [], paused: false }
                  ],
                  args: [], env: {}, cwd: "", timeout: "",
                  depends_on: [], continue_on_error: [], paused: false },
                // Fails. Whether that matters is up to each subtask that waits on it.
                { name: "spellcheck", script: 'echo "spellcheck: dictionary missing" >&2; exit 1', subtasks: [],
                  args: [], env: {}, cwd: "", timeout: "",
                  depends_on: [], continue_on_error: [], paused: false },
                // An unrelated root: runs alongside everything above and is not
                // affected by any failure elsewhere in the graph.
                { name: "lucky-number", script: 'echo "lucky number: $((RANDOM % 100))"', subtasks: [],
                  args: [], env: {}, cwd: "", timeout: "",
                  depends_on: [], continue_on_error: [], paused: false },
                // Join that tolerates one of its dependencies: the whole greet
                // group must succeed, spellcheck may fail.
                { name: "decorate", script: 'echo "*** $(cat "$DIR/greeting") ***" > "$DIR/banner" && cat "$DIR/banner"', subtasks: [],
                  args: [], env: {}, cwd: "", timeout: "",
                  depends_on: ["greet", "spellcheck"], continue_on_error: ["spellcheck"], paused: false },
                // No depends_on: implicitly waits for the sibling declared just
                // before it — "decorate".
                { name: "print", script: 'cat "$DIR/banner"', subtasks: [],
                  args: [], env: {}, cwd: "", timeout: "",
                  depends_on: undefined /* omitted → previous sibling */, continue_on_error: [], paused: false },
                // Same failed dependency, opposite decision: without
                // continue_on_error, a failed spellcheck keeps this pending.
                { name: "proofread", script: 'echo "proofread: spelling is clean"', subtasks: [],
                  args: [], env: {}, cwd: "", timeout: "",
                  depends_on: ["spellcheck"], continue_on_error: [], paused: false },
                // Failed: a hard failure with no tolerant dependent.
                { name: "upload", script: 'echo "uploading greeting..."; echo "upload: connection refused" >&2; exit 2', subtasks: [],
                  args: [], env: {}, cwd: "", timeout: "",
                  depends_on: ["greet"], continue_on_error: [], paused: false },
                // Blocked: upload failed, so this stays `pending` for the whole
                // run and is listed under "not run".
                { name: "announce", script: 'echo "greeting published"', subtasks: [],
                  args: [], env: {}, cwd: "", timeout: "",
                  depends_on: ["upload"], continue_on_error: [], paused: false },
            ],
        },
    ],
};
