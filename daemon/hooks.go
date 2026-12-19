package daemon

import (
	"strings"
	"time"

	"github.com/bizshuk/pm2/daemon/executor"
	"github.com/bizshuk/pm2/hook"
	"github.com/bizshuk/pm2/logfile"
	"github.com/bizshuk/pm2/process"
)

// This file is the only place a script task's lifecycle becomes a
// hook.Event. The call sites sit beside the run journal's (history.go):
// both describe the same facts, one for the disk, one for whoever is
// listening. Every emit happens after the registry lock is released.

// Hooks returns the daemon's event bus, so the server can register
// handlers on it.
func (pm *ProcessManager) Hooks() *hook.Bus { return pm.hooks }

// hookHost is the machine's short name, the `host` every event and
// metric carries: "liva", not "liva.local".
func hookHost() string {
	return strings.TrimSuffix(localHostname(), ".local")
}

func (pm *ProcessManager) emit(ev hook.Event) {
	pm.hooks.Emit(ev)
}

func scriptEvent(phase hook.Phase, info process.ProcessInfo) hook.Event {
	ns := info.Namespace
	if ns == "" {
		ns = process.DefaultNamespace
	}
	return hook.Event{
		Phase: phase,
		Scope: hook.ScopeTask,
		Task:  cronKey(ns, info.Name),
		Kind:  hook.KindScript,
		Cron:  info.Cron,
	}
}

// emitRunStart reports a spawned child.
func (pm *ProcessManager) emitRunStart(info process.ProcessInfo, runID, trigger string) {
	ev := scriptEvent(hook.PhaseStart, info)
	ev.RunID, ev.Trigger, ev.PID = runID, trigger, info.PID
	pm.emit(ev)
}

// exitOutcome is what onProcessExit learned about one exit, captured
// under the registry lock.
type exitOutcome struct {
	stopping   bool
	restarting bool
	errored    bool
}

// emitRunExit reports a finished run: success or failed, then end, then
// — for a supervised process that exited on its own — restarting or
// errored.
func (pm *ProcessManager) emitRunExit(info process.ProcessInfo, runID, trigger string, exit executor.ExitInfo, out exitOutcome) {
	base := scriptEvent("", info)
	base.RunID, base.Trigger, base.PID = runID, trigger, info.PID
	base.ExitCode = hook.ExitCodeOf(exit.Code, exit.Known)
	base.Signal = exit.Signal
	base.Restarts, base.MaxRestarts = info.Restarts, info.MaxRestarts
	if !info.StartedAt.IsZero() {
		base.Duration = time.Since(info.StartedAt).Seconds()
	}

	status := hook.StatusSuccess
	switch {
	case exit.Success():
		ev := base
		ev.Phase = hook.PhaseSuccess
		pm.emit(ev)
	case out.stopping:
		status = hook.StatusCancelled
	default:
		status = hook.StatusFailure
		ev := base
		ev.Phase = hook.PhaseFailed
		ev.Reason = hook.ReasonExit
		if exit.Signal != "" {
			ev.Reason = hook.ReasonSignal
		}
		if exit.Err != nil {
			ev.Error = exit.Err.Error()
		}
		ev.LogTail = pm.scriptLogTail(info)
		pm.emit(ev)
	}

	end := base
	end.Phase, end.Status = hook.PhaseEnd, status
	pm.emit(end)

	switch {
	case out.restarting:
		ev := base
		ev.Phase = hook.PhaseRestarting
		pm.emit(ev)
	case out.errored:
		ev := base
		ev.Phase = hook.PhaseErrored
		pm.emit(ev)
	}
}

// emitSkip reports a cron fire dropped by the overlap guard.
func (pm *ProcessManager) emitSkip(info process.ProcessInfo, firedAt time.Time) {
	ev := scriptEvent(hook.PhaseSkipped, info)
	ev.Trigger, ev.Status, ev.Time = "cron", hook.StatusSkipped, firedAt
	pm.emit(ev)
}

// emitLaunchFailure reports a fire that produced no child: failed with
// reason launch and no exit code, then end.
func (pm *ProcessManager) emitLaunchFailure(namespace, name, trigger string, cause error) {
	info := process.ProcessInfo{AppConfig: process.AppConfig{Namespace: namespace, Name: name}}
	if snap, ok := pm.reg.SnapshotOne(cronKey(namespace, name)); ok {
		info = snap
	}
	ev := scriptEvent(hook.PhaseFailed, info)
	ev.Trigger, ev.Reason = trigger, hook.ReasonLaunch
	if cause != nil {
		ev.Error = cause.Error()
	}
	ev.LogTail = pm.scriptLogTail(info)
	pm.emit(ev)

	end := scriptEvent(hook.PhaseEnd, info)
	end.Trigger, end.Status = trigger, hook.StatusFailure
	pm.emit(end)
}

// emitOperator reports an operator verb on a target that succeeded.
func (pm *ProcessManager) emitOperator(phase hook.Phase, target string) {
	pm.emit(hook.Event{Phase: phase, Scope: hook.ScopeTask, Task: target})
}

// scriptLogTail is the last lines of the task's stdout then stderr — what
// a person reading an alert needs first.
func (pm *ProcessManager) scriptLogTail(info process.ProcessInfo) []string {
	logFile, errFile := info.LogFile, info.ErrorFile
	if logFile == "" && pm.homeDir != "" {
		logFile = process.TaskLogPath(pm.homeDir, info.CWD, info.ConfigFolder, info.Name)
	}
	if errFile == "" && pm.homeDir != "" {
		errFile = process.TaskErrPath(pm.homeDir, info.CWD, info.ConfigFolder, info.Name)
	}
	lines := logfile.TailLines(logFile, failureLogTailLines)
	for _, l := range logfile.TailLines(errFile, failureLogTailLines) {
		lines = append(lines, "stderr| "+l)
	}
	return lines
}

// hookCloseGrace bounds how long shutdown waits for queued events —
// the end of every run the kill just cancelled, and daemon_stop.
const hookCloseGrace = 3 * time.Second

// closeHooks emits daemon_stop and drains the bus. KillAll defers it
// until after WaitForExits, so the cancelled runs' end events are queued
// first.
func (pm *ProcessManager) closeHooks() {
	pm.emit(hook.Event{Phase: hook.PhaseDaemonStop, Scope: hook.ScopeDaemon})
	pm.hooks.Close(hookCloseGrace)
	if pm.shutdownTelemetry != nil {
		pm.shutdownTelemetry()
	}
}

// emitDaemonStart reports a daemon that has finished replaying its dump.
func (pm *ProcessManager) emitDaemonStart() {
	pm.emit(hook.Event{Phase: hook.PhaseDaemonStart, Scope: hook.ScopeDaemon, Count: pm.reg.Len()})
}
