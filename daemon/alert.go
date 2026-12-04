package daemon

import (
	"log/slog"
	"strings"

	"github.com/bizshuk/pm2/alert"
	"github.com/bizshuk/pm2/hook"
)

// RaiseAlert accepts an alert a task raised about itself and puts it on
// the hook bus as PhaseAlert. Every forwarder — Slack, Alertmanager,
// Loki, metrics, the task's own `hooks: { alert }` — is a handler there,
// so this is the whole of the daemon's part: validate, attribute, emit.
//
// It returns as soon as the event is queued. Forwarding is best-effort
// on the handlers' goroutines, like every other hook: a task must never
// block, or fail, because Slack is slow.
//
// The task named need not be one the daemon holds. A service pm2 does
// not supervise may raise an alert under its own name; it is forwarded
// all the same, with no kind and no run.
//
// Satisfies network.Alerter (CmdAlert).
func (pm *ProcessManager) RaiseAlert(a alert.Alert) error {
	a, err := a.Normalize()
	if err != nil {
		return err
	}
	ev := hook.Event{
		Phase:    hook.PhaseAlert,
		Scope:    hook.ScopeTask,
		Task:     a.Task,
		RunID:    a.RunID,
		Severity: string(a.Severity),
		Title:    a.Title,
		Message:  a.Message,
	}
	switch {
	case strings.Contains(a.Task, "/"):
		ev.Scope, ev.Kind = hook.ScopeSubtask, hook.KindSubtasks
	case pm.workflows != nil && pm.workflows.HasKey(a.Task):
		ev.Kind = hook.KindSubtasks
	default:
		// runID is stamped once, under the write lock that publishes the
		// entry, and never reassigned — so reading it off the pointer
		// Get returned is race-free.
		if mp, ok := pm.reg.Get(a.Task); ok {
			ev.Kind = hook.KindScript
			if ev.RunID == "" {
				ev.RunID = mp.runID
			}
		}
	}
	slog.Info("task alert", "task", ev.Task, "severity", ev.Severity, "title", ev.Title, "run_id", ev.RunID)
	pm.emit(ev)
	return nil
}
