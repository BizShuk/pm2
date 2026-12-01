package wfengine

import (
	"path/filepath"

	"github.com/bizshuk/pm2/hook"
	"github.com/bizshuk/pm2/logfile"
	"github.com/bizshuk/pm2/runhistory"
	"github.com/bizshuk/pm2/workflow"
)

// failureLogTailLines matches the daemon's: an alert carries the last
// ten lines of the subtask that failed.
const failureLogTailLines = 10

// The run and each subtask emit the same phases a script task does; the
// scope tells them apart. Every emit happens from the run's own
// goroutine, outside the engine lock.

func runEvent(phase hook.Phase, cfg workflow.Config, run workflow.Run) hook.Event {
	return hook.Event{
		Phase:   phase,
		Scope:   hook.ScopeTask,
		Task:    cfg.Key(),
		Kind:    hook.KindSubtasks,
		RunID:   run.ID,
		Trigger: run.Trigger,
		Cron:    cfg.Cron,
	}
}

func (e *Engine) emitRunStart(cfg workflow.Config, run workflow.Run) {
	e.hooks.Emit(runEvent(hook.PhaseStart, cfg, run))
}

func (e *Engine) emitStageStart(cfg workflow.Config, run workflow.Run, name string) {
	ev := runEvent(hook.PhaseStart, cfg, run)
	ev.Scope, ev.Task = hook.ScopeSubtask, cfg.Key()+"/"+name
	e.hooks.Emit(ev)
}

// emitStageEnd reports one finished subtask: success or failed, then end.
// A cancelled subtask only ends.
func (e *Engine) emitStageEnd(cfg workflow.Config, run workflow.Run, st workflow.StageRun) {
	base := runEvent("", cfg, run)
	base.Scope, base.Task = hook.ScopeSubtask, cfg.Key()+"/"+st.Name
	base.ExitCode = hook.ExitCodeOf(st.ExitCode, st.ExitKnown)
	base.Signal, base.PID, base.Error = st.Signal, st.PID, st.Error
	if !st.StartedAt.IsZero() && !st.EndedAt.IsZero() {
		base.Duration = st.EndedAt.Sub(st.StartedAt).Seconds()
	}

	status := hook.StatusSuccess
	switch st.Status {
	case runhistory.StatusSuccess:
		ev := base
		ev.Phase = hook.PhaseSuccess
		e.hooks.Emit(ev)
	case runhistory.StatusFailed:
		status = hook.StatusFailure
		ev := base
		ev.Phase, ev.Reason = hook.PhaseFailed, hook.ReasonExit
		switch {
		case st.TimedOut:
			status, ev.Reason = hook.StatusTimeout, hook.ReasonTimeout
		case st.Signal != "":
			ev.Reason = hook.ReasonSignal
		case !st.ExitKnown:
			ev.Reason = hook.ReasonLaunch
		}
		if st.LogName != "" && e.homeDir != "" {
			ev.LogTail = logfile.TailLines(filepath.Join(runhistory.WorkflowLogsDir(e.homeDir), st.LogName), failureLogTailLines)
		}
		e.hooks.Emit(ev)
	default:
		status = hook.StatusCancelled
	}

	end := base
	end.Phase, end.Status = hook.PhaseEnd, status
	e.hooks.Emit(end)
}

// emitRunEnd reports the run's summary once every subtask is settled.
func (e *Engine) emitRunEnd(cfg workflow.Config, run workflow.Run) {
	base := runEvent("", cfg, run)
	base.Error = run.Error
	if !run.StartedAt.IsZero() && !run.EndedAt.IsZero() {
		base.Duration = run.EndedAt.Sub(run.StartedAt).Seconds()
	}

	status := hook.StatusSuccess
	switch run.Status {
	case runhistory.StatusSuccess:
		ev := base
		ev.Phase = hook.PhaseSuccess
		e.hooks.Emit(ev)
	case runhistory.StatusCancelled:
		status = hook.StatusCancelled
	default:
		status = hook.StatusFailure
		ev := base
		ev.Phase, ev.Reason = hook.PhaseFailed, hook.ReasonExit
		e.hooks.Emit(ev)
	}

	end := base
	end.Phase, end.Status = hook.PhaseEnd, status
	e.hooks.Emit(end)
}

// emitSkip reports a cron fire that produced no run.
func (e *Engine) emitSkip(key, cron string, cause error) {
	ev := hook.Event{
		Phase:   hook.PhaseSkipped,
		Scope:   hook.ScopeTask,
		Task:    key,
		Kind:    hook.KindSubtasks,
		Trigger: runhistory.TriggerCron,
		Status:  hook.StatusSkipped,
		Cron:    cron,
	}
	if cause != nil {
		ev.Error = cause.Error()
	}
	e.hooks.Emit(ev)
}
