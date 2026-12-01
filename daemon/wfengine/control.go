package wfengine

import (
	"context"
	"errors"
	"fmt"

	"github.com/bizshuk/pm2/runhistory"
	"github.com/bizshuk/pm2/workflow"
)

// ErrNothingToRetry reports a retry whose previous run already succeeded.
var ErrNothingToRetry = errors.New("nothing to retry")

// retryScanLimit bounds how far back Retry looks for the previous run.
// Cron skip records carry no stages and are passed over; a workflow
// skipped more often than this in a row has nothing worth resuming.
const retryScanLimit = 50

// resolve returns the registered definition a reference names.
func (e *Engine) resolve(ref string) (workflow.Config, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	key, ok := workflow.Resolve(e.defs, ref)
	if !ok {
		if candidates := workflow.AmbiguousRef(e.defs, ref); len(candidates) > 1 {
			return workflow.Config{}, fmt.Errorf("workflow %q is ambiguous: %v", ref, candidates)
		}
		return workflow.Config{}, fmt.Errorf("%w: %s", ErrUnknownWorkflow, ref)
	}
	return e.defs[key], nil
}

// stopInflight cancels the workflow's run in flight, if any, and waits
// for it to journal.
func (e *Engine) stopInflight(key string) {
	e.mu.RLock()
	ar := e.inflight[key]
	e.mu.RUnlock()
	if ar != nil {
		ar.cancel()
		<-ar.done
	}
}

// Restart stops the run in flight, if any, and starts the whole workflow
// again from its roots — the `r` of a task, applied to a workflow.
func (e *Engine) Restart(ref string, wait bool, chain ...string) (workflow.Run, error) {
	cfg, err := e.resolve(ref)
	if err != nil {
		return workflow.Run{}, err
	}
	// Checked before stopping anything: a stage restarting its own
	// ancestor would otherwise cancel the very run it belongs to.
	if err := workflow.CheckChain(chain, cfg.Key()); err != nil {
		return workflow.Run{}, err
	}
	e.stopInflight(cfg.Key())
	return e.start(cfg, runhistory.TriggerRestart, wait, chain, nil)
}

// Retry starts a run that executes only what the previous run did not
// finish successfully: failed, cancelled, and never-started stages run
// again, and stages that succeeded are carried over as success without
// running. Stages are matched by name, so a stage added since then runs
// and one removed is forgotten.
//
// A run in flight is an error rather than something to stop: retrying
// a run that has not finished has no defined "what failed" yet.
func (e *Engine) Retry(ref string, wait bool, chain ...string) (workflow.Run, error) {
	cfg, err := e.resolve(ref)
	if err != nil {
		return workflow.Run{}, err
	}
	return e.retry(cfg, runhistory.TriggerRetry, wait, chain)
}

func (e *Engine) retry(cfg workflow.Config, trigger string, wait bool, chain []string) (workflow.Run, error) {
	if err := workflow.CheckChain(chain, cfg.Key()); err != nil {
		return workflow.Run{}, err
	}
	prev, ok := e.latestRecord(cfg.Key(), true)
	if !ok {
		return workflow.Run{}, fmt.Errorf("%w: %s has never run", ErrNothingToRetry, cfg.Key())
	}
	if prev.Status == runhistory.StatusSuccess {
		return workflow.Run{}, fmt.Errorf("%w: last run %s of %s succeeded", ErrNothingToRetry, prev.RunID, cfg.Key())
	}
	return e.rerun(cfg, trigger, wait, chain, prev, nil)
}

// RestartStage runs one stage again together with everything downstream
// of it — the stages whose input it produces. Every other stage keeps
// the outcome of the previous run when that was a success, and runs
// again otherwise, exactly as Retry would. It is the stage layer of
// Restart: a task restart re-runs that task, and a stage restart
// re-runs that stage and what depends on it.
func (e *Engine) RestartStage(ref, stage string, wait bool, chain ...string) (workflow.Run, error) {
	cfg, err := e.resolve(ref)
	if err != nil {
		return workflow.Run{}, err
	}
	idx, ok := cfg.StageIndex(stage)
	if !ok {
		return workflow.Run{}, fmt.Errorf("workflow %s has no stage %q", cfg.Key(), stage)
	}
	if cfg.Stages[idx].Paused {
		return workflow.Run{}, fmt.Errorf("stage %q of %s is paused; resume it first", stage, cfg.Key())
	}
	prev, _ := e.latestRecord(cfg.Key(), true)
	return e.rerun(cfg, runhistory.TriggerRestart, wait, chain, prev, cfg.Downstream(idx))
}

// rerun starts a run seeded from prev: a stage that succeeded there is
// carried over, unless force names it. A nil prev carries nothing.
func (e *Engine) rerun(cfg workflow.Config, trigger string, wait bool, chain []string, prev runhistory.WorkflowRecord, force map[string]bool) (workflow.Run, error) {
	carried := make(map[string]string)
	for _, st := range prev.Stages {
		if st.Status != runhistory.StatusSuccess || force[st.Name] {
			continue
		}
		from := st.CarriedFrom
		if from == "" {
			from = prev.RunID
		}
		carried[st.Name] = from
	}
	basedOn := prev.RunID
	return e.start(cfg, trigger, wait, chain, func(run *workflow.Run) {
		run.BasedOn = basedOn
		for i := range run.Stages {
			if from, ok := carried[run.Stages[i].Name]; ok {
				run.Stages[i].Status = runhistory.StatusSuccess
				run.Stages[i].ExitKnown = true
				run.Stages[i].CarriedFrom = from
			}
		}
	})
}

// latestRecord returns the most recent journaled run of key. With
// withStages, cron skip records — which carry no stages — are passed
// over, because they say nothing about which stage did what.
func (e *Engine) latestRecord(key string, withStages bool) (runhistory.WorkflowRecord, bool) {
	if e.history == nil {
		return runhistory.WorkflowRecord{}, false
	}
	limit := 1
	if withStages {
		limit = retryScanLimit
	}
	recs, err := e.history.RecentWorkflows(runhistory.Query{Name: key, Limit: limit})
	if err != nil {
		return runhistory.WorkflowRecord{}, false
	}
	for _, rec := range recs {
		if !withStages || len(rec.Stages) > 0 {
			return rec, true
		}
	}
	return runhistory.WorkflowRecord{}, false
}

// start refuses a run its chain would loop through, claims the slot,
// applies seed before any stage can start, and executes.
func (e *Engine) start(cfg workflow.Config, trigger string, wait bool, chain []string, seed func(*workflow.Run)) (workflow.Run, error) {
	if err := workflow.CheckChain(chain, cfg.Key()); err != nil {
		return workflow.Run{}, err
	}
	ar, err := e.claim(context.Background(), cfg, trigger, nil, chain)
	if err != nil {
		return workflow.Run{}, err
	}
	if seed != nil {
		ar.update(seed)
	}
	if trigger != runhistory.TriggerAutoRestart {
		e.mu.Lock()
		delete(e.restarts, cfg.Key())
		e.mu.Unlock()
	}
	go func() {
		e.execute(cfg, ar)
		e.scheduleAutoRetry(cfg.Key(), ar.snapshot(), chain)
	}()
	if !wait {
		return ar.snapshot(), nil
	}
	<-ar.done
	return ar.snapshot(), nil
}

// Pause disarms the workflow's triggers — cron, cron_restart, watch, and
// a pending automatic retry — and stops its run in flight: what
// `pm2 task pause` does to a cron task. An explicit run, a webhook,
// or a nested call still works: pausing silences the schedule, not the
// workflow.
func (e *Engine) Pause(ref string) error {
	key, err := e.setPaused(ref, true)
	if err != nil {
		return err
	}
	e.disarm(key)
	e.stopInflight(key)
	return nil
}

// Resume re-arms the triggers. Like resuming a cron task, it does not
// start a run; the next fire does.
func (e *Engine) Resume(ref string) error {
	if _, err := e.setPaused(ref, false); err != nil {
		return err
	}
	e.mu.RLock()
	defs := e.snapshotDefsLocked()
	e.mu.RUnlock()
	e.armAll(defs)
	return nil
}

// PauseStage keeps one stage from starting in future runs. It and its
// downstream stay pending; a run already past it is not touched.
func (e *Engine) PauseStage(ref, stage string) error { return e.setStagePaused(ref, stage, true) }

// ResumeStage lets a paused stage run again from the next run on.
func (e *Engine) ResumeStage(ref, stage string) error { return e.setStagePaused(ref, stage, false) }

func (e *Engine) setStagePaused(ref, stage string, paused bool) error {
	e.mu.Lock()
	key, ok := workflow.Resolve(e.defs, ref)
	if !ok {
		e.mu.Unlock()
		return fmt.Errorf("%w: %s", ErrUnknownWorkflow, ref)
	}
	cfg := e.defs[key]
	idx, ok := cfg.StageIndex(stage)
	if !ok {
		e.mu.Unlock()
		return fmt.Errorf("workflow %s has no stage %q", key, stage)
	}
	// Copy the slice: a run in flight holds the old one by value.
	cfg.Stages = append([]workflow.Stage{}, cfg.Stages...)
	cfg.Stages[idx].Paused = paused
	e.defs[key] = cfg
	defs := e.snapshotDefsLocked()
	e.mu.Unlock()
	return e.persist(defs)
}

func (e *Engine) setPaused(ref string, paused bool) (string, error) {
	e.mu.Lock()
	key, ok := workflow.Resolve(e.defs, ref)
	if !ok {
		e.mu.Unlock()
		return "", fmt.Errorf("%w: %s", ErrUnknownWorkflow, ref)
	}
	cfg := e.defs[key]
	cfg.Paused = paused
	e.defs[key] = cfg
	defs := e.snapshotDefsLocked()
	e.mu.Unlock()
	return key, e.persist(defs)
}
