// Package views contains the stateless renderers that turn a ViewContext
// into the strings displayed by `pm2 monitor`.
//
// Views in this package are pure functions: they consume a ViewContext
// and return a string. They never mutate state and never reach into the
// controller (tui.Model). All styling is sourced from the tui/theme
// palette, so swapping the colour scheme is a single-file change.
package views

import (
	"time"

	"github.com/bizshuk/pm2/process"
	"github.com/bizshuk/pm2/workflow"
)

// ViewContext encapsulates every piece of state that the view layer
// needs to draw the next frame. The controller builds this from its
// internal model and passes it to RenderLayout; views never touch the
// controller directly.
//
// SortBy is passed as a string ("name" / "namespace" / "cpu" /
// "memory" / "status") rather than as a typed enum so this package
// stays decoupled from tui.SortField. The controller converts once per
// frame.
type ViewContext struct {
	Width      int                   // total terminal width
	Height     int                   // total terminal height
	Selected   int                   // index of the highlighted row
	Procs      []process.ProcessInfo // current process snapshot (already filtered by namespace)
	Namespaces []string              // ["All"] + namespaces of processes and workflows
	NsCursor   int                   // index into Namespaces for the active chip
	// Workflows are the namespace's workflows, listed after Procs:
	// Selected indexes Procs ++ Workflows, so a Selected of len(Procs)
	// or more is a workflow row.
	Workflows []workflow.Status
	// StageFocus is a workflow row's second layer: the keys act on the
	// stage at StageSelected, and the log tail is that stage's.
	StageFocus    bool
	StageSelected int
	Logs          []string  // tail of LogPath
	LogPath       string    // the file Logs belong to; "" when there is none
	Updated       time.Time // last successful refresh
	HostCPU       float64   // host CPU % (latest sample)
	HostMem       float64   // host memory % (latest sample)
	SortBy        string    // active sort label for the footer
	Err           error     // last refresh / RPC error
	Notice        string    // transient action failure notice
	Detail        bool      // two-pane (true) vs wide-table (false)
	LogFocus      bool      // hide detail block; show only log tail at full height
	Searching     bool      // `/` prompt is open; the query edits on each key
	Search        string    // subsequence filter; empty means the full namespace list
	// Folded projects draw as one summary row. Empty means every project
	// is open.
	Folded map[string]bool
}

// SelectedProc returns the process row under the cursor, if it is one.
func (ctx ViewContext) SelectedProc() (process.ProcessInfo, bool) {
	if ctx.Selected >= 0 && ctx.Selected < len(ctx.Procs) {
		return ctx.Procs[ctx.Selected], true
	}
	return process.ProcessInfo{}, false
}

// SelectedWorkflow returns the workflow row under the cursor, if it is one.
func (ctx ViewContext) SelectedWorkflow() (workflow.Status, bool) {
	i := ctx.Selected - len(ctx.Procs)
	if i >= 0 && i < len(ctx.Workflows) {
		return ctx.Workflows[i], true
	}
	return workflow.Status{}, false
}
