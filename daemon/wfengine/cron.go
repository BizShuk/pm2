package wfengine

import (
	"fmt"
	"log/slog"

	"github.com/bizshuk/pm2/runhistory"
	"github.com/bizshuk/pm2/workflow"
)

// cronRestartSuffix keys a workflow's cron_restart entry beside its
// cron entry in the engine's own scheduler.
const cronRestartSuffix = "#cron_restart"

// armAll re-arms every trigger the daemon owns — cron, cron_restart, and
// watch — from scratch and returns warnings for what could not be armed.
//
// Register is remove-then-add, so re-arming the whole set is idempotent
// and avoids having to diff the old definitions against the new. A bad
// cron expression is a warning, not a failure, matching how a bad
// cron_restart on an app is logged rather than failing the launch. A
// paused workflow is disarmed entirely.
func (e *Engine) armAll(defs map[string]workflow.Config) []string {
	var warnings []string

	for _, key := range workflow.Keys(defs) {
		cfg := defs[key]
		if cfg.Paused {
			e.disarm(key)
			continue
		}
		warnings = append(warnings, e.armSchedule(key, cfg.Cron, e.cronFire(key))...)
		warnings = append(warnings, e.armSchedule(key+cronRestartSuffix, cfg.CronRestart, e.restartFire(key, runhistory.TriggerCronRestart))...)
		warnings = append(warnings, e.armWatch(cfg)...)
	}

	for _, ref := range workflow.DanglingRefs(defs) {
		warnings = append(warnings, fmt.Sprintf(
			"workflow %q stage %d references %q, which is not registered yet",
			ref.Workflow, ref.Stage, ref.Target))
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
		slog.Info("workflow cron parse error", "entry", entry, "cron", expr, "err", err)
		return []string{fmt.Sprintf("workflow %q: cron %q rejected: %v", entry, expr, err)}
	}
	return nil
}

// disarm removes every trigger of one workflow, a pending automatic
// retry included.
func (e *Engine) disarm(key string) {
	e.mu.Lock()
	if t := e.retryTimers[key]; t != nil {
		t.Stop()
		delete(e.retryTimers, key)
	}
	e.mu.Unlock()
	e.scheduler.Remove(key)
	e.scheduler.Remove(key + cronRestartSuffix)
	e.watchMu.Lock()
	closeAll(e.watchers[key])
	delete(e.watchers, key)
	e.watchMu.Unlock()
}

// restartFire is the trigger of cron_restart and watch: stop the run in
// flight and run the whole workflow — what both do to a task.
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
			slog.Info("workflow restart trigger dropped", "workflow", key, "trigger", trigger, "err", err)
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
// does: a workflow that runs longer than its interval should run late,
// never be truncated and restarted from its first stage.
//
// An explicit trigger — the CLI or the webhook — gets the error instead,
// because somebody is waiting for an answer.
func (e *Engine) cronFire(key string) func() {
	return func() {
		// Pause removes the entry, but a fire already dispatched by the
		// scheduler can land just after; it must not start a run.
		if e.isPaused(key) {
			return
		}
		if _, err := e.Run(key, runhistory.TriggerCron, false); err != nil {
			slog.Info("workflow cron fire skipped", "workflow", key, "err", err)
			e.recordSkip(key, err)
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
		slog.Error("workflow skip record failed", "workflow", key, "err", err)
	}
}
