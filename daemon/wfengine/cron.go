package wfengine

import (
	"fmt"
	"log/slog"

	"github.com/bizshuk/pm2/runhistory"
	"github.com/bizshuk/pm2/workflow"
)

// armAll re-arms every trigger the daemon owns — cron and watch — from
// scratch and returns warnings for what could not be armed.
//
// Register is remove-then-add, so re-arming the whole set is idempotent
// and avoids having to diff the old definitions against the new. A bad
// cron expression is a warning, not a failure, matching how a bad cron
// on a script task is logged rather than failing the launch. A paused
// task is disarmed entirely.
func (e *Engine) armAll(defs map[string]workflow.Config) []string {
	var warnings []string
	for _, key := range workflow.Keys(defs) {
		cfg := defs[key]
		if cfg.Paused {
			e.disarm(key)
			continue
		}
		warnings = append(warnings, e.armSchedule(key, cfg.Cron, e.cronFire(key))...)
		warnings = append(warnings, e.armWatch(cfg)...)
	}
	return warnings
}

// armSchedule registers one schedule entry, or removes it when expr is
// empty.
func (e *Engine) armSchedule(entry, expr string, fire func()) []string {
	if expr == "" {
		e.scheduler.Remove(entry)
		return nil
	}
	if err := e.scheduler.Register(entry, expr, fire); err != nil {
		slog.Info("task cron parse error", "entry", entry, "cron", expr, "err", err)
		return []string{fmt.Sprintf("task %q: cron %q rejected: %v", entry, expr, err)}
	}
	return nil
}

// disarm removes every trigger of one task.
func (e *Engine) disarm(key string) {
	e.scheduler.Remove(key)
	e.watchMu.Lock()
	closeAll(e.watchers[key])
	delete(e.watchers, key)
	e.watchMu.Unlock()
}

// restartFire is the watch trigger: stop the run in flight and run the
// whole task — what watch does to a script task.
func (e *Engine) restartFire(key, trigger string) func() {
	return func() {
		if e.isPaused(key) {
			return
		}
		cfg, err := e.resolve(key)
		if err != nil {
			return
		}
		e.stopInflight(key)
		if _, err := e.start(cfg, trigger, false, nil, nil); err != nil {
			slog.Info("restart trigger dropped", "task", key, "trigger", trigger, "err", err)
		}
	}
}

func (e *Engine) isPaused(key string) bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.defs[key].Paused
}

// cronFire is the scheduled trigger. It treats a run already in flight
// as normal and records a skip, exactly as a cron task's overlap guard
// does: a task that runs longer than its interval should run late,
// never be truncated and restarted from its first subtask.
func (e *Engine) cronFire(key string) func() {
	return func() {
		// Pause removes the entry, but a fire already dispatched by the
		// scheduler can land just after; it must not start a run.
		if e.isPaused(key) {
			return
		}
		if _, err := e.Run(key, runhistory.TriggerCron, false); err != nil {
			slog.Info("cron fire skipped", "task", key, "err", err)
			e.recordSkip(key, err)
			e.emitSkip(key, e.cronOf(key), err)
		}
	}
}

// recordSkip journals a fire that produced no run. Without it, "the
// schedule fired and was dropped" and "the schedule never fired" leave
// identical traces.
func (e *Engine) recordSkip(key string, cause error) {
	if e.history == nil {
		return
	}
	namespace, name := workflow.ParseKey(key)
	now := timeNow()
	rec := runhistory.WorkflowRecord{
		RunID:      runhistory.NewRunID(now),
		Workflow:   key,
		Namespace:  namespace,
		Name:       name,
		Trigger:    runhistory.TriggerCron,
		StartedAt:  now,
		FinishedAt: now,
		Status:     runhistory.StatusSkipped,
		Error:      cause.Error(),
	}
	if err := e.history.AppendWorkflow(rec); err != nil {
		e.persistFailed()
		slog.Error("skip record failed", "task", key, "err", err)
	}
}

// cronOf returns the registered schedule of key, "" when it has none.
func (e *Engine) cronOf(key string) string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.defs[key].Cron
}
