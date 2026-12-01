// Hello world as a stage dependency graph.
//
//   pm2 apply hello-world-dag.config.js
//   pm2 workflow run local:hello-world --wait
//
// It also runs on its own every day at 17:00 (cron "0 17 * * *").
//
// Graph (arrow = "must finish before"):
//
//   hello ──┐
//           ├──> compose ──┬──> decorate ──> print
//   world ──┘              │      ^
//                          │      ┊ continue_on_error: ["spellcheck"]
//   spellcheck (fails) ┄┄┄┄┼┄┄┄┄┄┄┘
//        │                 │
//        └──> proofread    └──> upload ──> announce
//             (no tolerance,     (fails)   (stays pending)
//              stays pending)
//
//   lucky-number           (independent root)
//
// continue_on_error is declared on the DEPENDENT stage, as a list of its own
// dependencies whose failure it can live with. "spellcheck" fails once, and
// its two consumers decide differently: "decorate" goes on, "proofread" waits
// forever.
//
// Expected result:
//
//   stage          status    why
//   hello          success   root
//   world          success   root
//   spellcheck     failed    exits 1
//   lucky-number   success   root, unrelated to every other branch
//   compose        success   >1 dependency: waits for hello AND world
//   decorate       success   compose succeeded; spellcheck failed but is tolerated
//   print          success   no depends_on → waits for the stage declared before it (decorate)
//   proofread      pending   spellcheck failed and proofread does not tolerate it
//   upload         failed    exits 2
//   announce       pending   its dependency upload failed, so it is never started
//
//   run status: failed (any failed stage means the run is not a success)
//   run error:  stage 3 ("spellcheck") exited 1; stage 9 ("upload") exited 2; not run: proofread, announce

const DIR = "/tmp/pm2-hello-world-dag";

module.exports = {
    apps: [],
    workflows: [
        {
            name: "hello-world",
            namespace: "local",
            cron: "0 17 * * *", // every day at 17:00
            timeout: "1m",
            env: { DIR },
            stages: [
                // Roots: depends_on: [] means "start with the run". The first
                // stage is a root anyway; the explicit [] is for readability.
                { name: "hello", script: 'mkdir -p "$DIR" && sleep 1 && echo hello > "$DIR/hello" && echo "wrote hello"', task: "", workflow: "",
                  args: [], env: {}, cwd: "", timeout: "",
                  depends_on: [], continue_on_error: [], paused: false },
                { name: "world", script: 'mkdir -p "$DIR" && sleep 2 && echo world > "$DIR/world" && echo "wrote world"', task: "", workflow: "",
                  args: [], env: {}, cwd: "", timeout: "",
                  depends_on: [], continue_on_error: [], paused: false },
                // Fails. Whether that matters is up to each stage that waits on it.
                { name: "spellcheck", script: 'echo "spellcheck: dictionary missing" >&2; exit 1', task: "", workflow: "",
                  args: [], env: {}, cwd: "", timeout: "",
                  depends_on: [], continue_on_error: [], paused: false },
                // An unrelated root: runs alongside everything above and is not
                // affected by any failure elsewhere in the graph.
                { name: "lucky-number", script: 'echo "lucky number: $((RANDOM % 100))"', task: "", workflow: "",
                  args: [], env: {}, cwd: "", timeout: "",
                  depends_on: [], continue_on_error: [], paused: false },
                // Join with >1 dependency: starts only after BOTH hello (1 s)
                // and world (2 s) succeeded.
                { name: "compose", script: 'mkdir -p "$DIR" && echo "$(cat "$DIR/hello") $(cat "$DIR/world")" > "$DIR/greeting" && cat "$DIR/greeting"', task: "", workflow: "",
                  args: [], env: {}, cwd: "", timeout: "",
                  depends_on: ["hello", "world"], continue_on_error: [], paused: false },
                // Join that tolerates one of its dependencies: compose must
                // succeed, spellcheck may fail.
                { name: "decorate", script: 'mkdir -p "$DIR" && echo "*** $(cat "$DIR/greeting") ***" > "$DIR/banner" && cat "$DIR/banner"', task: "", workflow: "",
                  args: [], env: {}, cwd: "", timeout: "",
                  depends_on: ["compose", "spellcheck"], continue_on_error: ["spellcheck"], paused: false },
                // No depends_on: implicitly waits for the stage declared just
                // before it — "decorate".
                { name: "print", script: 'cat "$DIR/banner"', task: "", workflow: "",
                  args: [], env: {}, cwd: "", timeout: "",
                  depends_on: undefined /* omitted → previous stage */, continue_on_error: [], paused: false },
                // Same failed dependency, opposite decision: without
                // continue_on_error, a failed spellcheck keeps this pending.
                { name: "proofread", script: 'echo "proofread: spelling is clean"', task: "", workflow: "",
                  args: [], env: {}, cwd: "", timeout: "",
                  depends_on: ["spellcheck"], continue_on_error: [], paused: false },
                // Failed: a hard failure with no tolerant dependent.
                { name: "upload", script: 'echo "uploading greeting..."; echo "upload: connection refused" >&2; exit 2', task: "", workflow: "",
                  args: [], env: {}, cwd: "", timeout: "",
                  depends_on: ["compose"], continue_on_error: [], paused: false },
                // Blocked: upload failed, so this stays `pending` for the whole
                // run and is listed under "not run".
                { name: "announce", script: 'echo "greeting published"', task: "", workflow: "",
                  args: [], env: {}, cwd: "", timeout: "",
                  depends_on: ["upload"], continue_on_error: [], paused: false },
            ],
        },
    ],
};
