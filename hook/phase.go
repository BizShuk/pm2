package hook

// Phase names one lifecycle point. A subtask uses the same phases as a
// task; Event.Scope tells them apart.
type Phase string

const (
	// PhaseStart: a child was spawned, or a run of a task with subtasks
	// claimed its slot.
	PhaseStart Phase = "start"
	// PhaseSuccess: the run exited 0 (every subtask succeeded).
	PhaseSuccess Phase = "success"
	// PhaseFailed: non-zero exit, signal, timeout, or a launch that
	// produced no child. Always followed by PhaseEnd.
	PhaseFailed Phase = "failed"
	// PhaseSkipped: a cron fire dropped because the previous run was
	// still in flight. It produces no run, so no PhaseEnd follows.
	PhaseSkipped Phase = "skipped"
	// PhaseEnd: every finished run, after PhaseSuccess / PhaseFailed,
	// including one a stop cancelled.
	PhaseEnd Phase = "end"
	// PhaseRestarting: a supervised process exited on its own and is
	// about to be restarted.
	PhaseRestarting Phase = "restarting"
	// PhaseErrored: a supervised process used up max_restarts.
	PhaseErrored Phase = "errored"
	// PhaseAlert: a running task raised an alert about itself (package
	// alert). It is not a run outcome: no PhaseEnd follows, and it says
	// nothing about whether the run will succeed.
	PhaseAlert Phase = "alert"

	// Operator phases — emitted for built-in handlers only.
	PhaseRegistered Phase = "registered"
	PhasePaused     Phase = "paused"
	PhaseResumed    Phase = "resumed"
	PhaseDeleted    Phase = "deleted"

	// Daemon phases — emitted for built-in handlers only.
	PhaseDaemonStart Phase = "daemon_start"
	PhaseDaemonStop  Phase = "daemon_stop"
)

// UserPhases are the phases an ecosystem file may attach a command to.
// Operator and daemon phases are left out on purpose: a hook that runs
// on delete or daemon_stop would race the very teardown that fired it.
var UserPhases = []Phase{
	PhaseStart, PhaseSuccess, PhaseFailed, PhaseSkipped,
	PhaseEnd, PhaseRestarting, PhaseErrored, PhaseAlert,
}

// IsUserPhase reports whether p may carry a user command.
func IsUserPhase(p Phase) bool {
	for _, u := range UserPhases {
		if u == p {
			return true
		}
	}
	return false
}
