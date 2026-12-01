// Package wfengine runs the tasks that have subtasks: it holds their
// definitions, arms their schedules, and runs each one's subtask tree by
// its dependencies.
//
// # Subtasks bypass the supervised path
//
// A subtask is spawned with executor.BuildCommand and waited on
// directly, never through executor.Start and the process registry. A
// subtask is a one-shot execution: exit 0 is success and anything else
// is a failure its dependents decide about, so the crash-restart loop a
// supervised task gets would turn every legitimate failure into
// MaxRestarts retries. Only a top-level task without subtasks is ever
// supervised.
//
// # One run, one ID, one flat list
//
// The engine executes Config.Flatten(): the script subtasks of the whole
// tree, each with explicit full-name dependencies. Every subtask of a
// run shares the run's ID, journals its own line when it finishes, and
// is addressed by its full name ("ci:build/test/unit"). A run is done
// when nothing is running and nothing pending can start; it is a
// success only when every subtask is.
//
// # Cycle guards
//
// Subtasks are declared inline, so the tree cannot loop and a subtask
// cannot reference anything outside its siblings. Three guards remain:
//
//   - The sibling dependency graph is checked acyclic at validation.
//   - Every subtask process inherits its run's ancestry as
//     workflow.ChainEnv, and `pm2 task restart` sends it back, so a
//     subtask script restarting its own task, or a task that restarts
//     this one back, is refused by workflow.CheckChain. It is the only
//     guard for a fire-and-forget loop, whose runs never overlap.
//   - Per-task single flight rejects a second run of a task that is
//     already running.
//
// # Imports
//
// This package never imports daemon. The one thing it needs from the
// process registry — whether a key is already taken by a script task —
// arrives through the TaskKeys interface, mirroring how daemon/network
// depends only on network.Manager.
package wfengine
