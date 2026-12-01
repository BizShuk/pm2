package wfengine

import (
	"log/slog"
	"time"

	"github.com/bizshuk/pm2/runhistory"
	"github.com/bizshuk/pm2/workflow"
)

// scheduleAutoRetry is max_restarts: a failed run is retried after
// RestartDelay, up to MaxRestarts times in a row — the crash-restart
// loop of a task, with a retry in place of a restart so the stages that
// already succeeded are not repeated.
//
// Only a failure counts. A cancelled run was stopped by someone, and a
// skip never ran. The definition is re-read at fire time, so a pause,
// a delete, or a new max_restarts in between is honoured, and disarm
// cancels the pending timer outright.
func (e *Engine) scheduleAutoRetry(key string, run workflow.Run, inherited []string) {
	if run.Status != runhistory.StatusFailed {
		return
	}
	e.mu.Lock()
	cfg, ok := e.defs[key]
	if !ok || cfg.Paused || e.restarts[key] >= cfg.MaxRestarts {
		e.mu.Unlock()
		return
	}
	e.restarts[key]++
	attempt := e.restarts[key]
	var timer *time.Timer
	timer = time.AfterFunc(e.RestartDelay, func() {
		e.mu.Lock()
		current := e.retryTimers[key] == timer
		if current {
			delete(e.retryTimers, key)
		}
		e.mu.Unlock()
		if !current {
			return // disarmed: paused, deleted, or the engine closed
		}
		cfg, err := e.resolve(key)
		if err != nil || cfg.Paused {
			return
		}
		// The retry inherits the failed run's ancestry: a run a stage
		// started is still that stage's descendant when it is retried.
		if _, err := e.retry(cfg, runhistory.TriggerAutoRestart, false, inherited); err != nil {
			slog.Info("workflow auto retry dropped", "workflow", key, "attempt", attempt, "err", err)
		}
	})
	e.retryTimers[key] = timer
	e.mu.Unlock()
}
