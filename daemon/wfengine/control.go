package wfengine

import (
	"context"
	"fmt"
	"strings"

	"github.com/bizshuk/pm2/runhistory"
	"github.com/bizshuk/pm2/workflow"
)

// historyScanLimit bounds how far back a restart looks for the previous
// run to carry successes from. Cron skip records carry no subtasks and
// are passed over; a task skipped more often than this in a row has
// nothing worth carrying.
const historyScanLimit = 50

// resolve returns the registered definition a task reference names.
func (e *Engine) resolve(ref string) (workflow.Config, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	key, ok := workflow.Resolve(e.defs, ref)
	if !ok {
		if candidates := workflow.AmbiguousRef(e.defs, ref); len(candidates) > 1 {
			return workflow.Config{}, fmt.Errorf("task %q is ambiguous: %s", ref, strings.Join(candidates, ", "))
		}
		return workflow.Config{}, fmt.Errorf("%w: %s", ErrUnknownTask, ref)
	}
	return e.defs[key], nil
}

// resolveRef splits a full reference into the task's definition and the
// subtask path inside it, checking the path names a subtask.
func (e *Engine) resolveRef(ref string) (workflow.Config, string, error) {
	top, path := workflow.SplitRef(ref)
	cfg, err := e.resolve(top)
	if err != nil {
		return workflow.Config{}, "", err
	}
	if path != "" {
		if _, ok := cfg.Members(path); !ok {
			return workflow.Config{}, "", fmt.Errorf("task %s has no subtask %q", cfg.Key(), path)
		}
	}
	return cfg, path, nil
}

// stopInflight cancels the task's run in flight, if any, and waits for
// it to journal.
func (e *Engine) stopInflight(key string) {
	e.mu.RLock()
	ar := e.inflight[key]
	e.mu.RUnlock()
	if ar != nil {
		ar.cancel()
		<-ar.done
	}
}

// Restart is `pm2 task restart` on a task with subtasks or on one of
// its subtasks. Either way the run in flight, if any, is stopped first
// and a new run with a new ID starts.
//
// On the task itself the new run executes every subtask. On a subtask
// it is seeded from the latest run (the one just stopped, if any): the
// selected subtask — every subtask inside it, for a group — and
// everything transitively downstream are reset to pending; every other
// subtask that succeeded there is carried over; the rest are pending
// again, so the check round also picks up whatever that run left
// unfinished. There is no separate retry: restarting the subtask that
// failed is one.
//
// The ancestry check runs before anything is stopped: a subtask
// restarting its own task would otherwise cancel the very run it
// belongs to.
func (e *Engine) Restart(ref string, wait bool, chain ...string) (workflow.Run, error) {
	cfg, path, err := e.resolveRef(ref)
	if err != nil {
		return workflow.Run{}, err
	}
	if err := workflow.CheckChain(chain, cfg.Key()); err != nil {
		return workflow.Run{}, err
	}
	if path == "" {
		e.stopInflight(cfg.Key())
		return e.start(cfg, runhistory.TriggerRestart, wait, chain, nil)
	}

	members, _ := cfg.Members(path)
	flat := cfg.Flatten()
	for _, name := range members {
		if i, ok := flat.StageIndex(name); ok && flat.Stages[i].Paused {
			return workflow.Run{}, fmt.Errorf("subtask %s/%s is paused; resume it first", cfg.Key(), name)
		}
	}
	e.stopInflight(cfg.Key())
	prev, _ := e.latestRecord(cfg.Key(), true)
	return e.rerun(cfg, runhistory.TriggerRestart, wait, chain, prev, flat.Downstream(members))
}

// Stop cancels the task's run in flight. On a subtask it stops the same
// run: a subtask has no life of its own outside its task's run. A task
// with no run in flight is already stopped.
func (e *Engine) Stop(ref string) error {
	cfg, _, err := e.resolveRef(ref)
	if err != nil {
		return err
	}
	e.stopInflight(cfg.Key())
	return nil
}

// rerun starts a run seeded from prev: a subtask that succeeded there is
// carried over, unless force names it. A zero prev carries nothing.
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
// withStages, cron skip records — which carry no subtasks — are passed
// over, because they say nothing about which subtask did what.
func (e *Engine) latestRecord(key string, withStages bool) (runhistory.WorkflowRecord, bool) {
	if e.history == nil {
		return runhistory.WorkflowRecord{}, false
	}
	limit := 1
	if withStages {
		limit = historyScanLimit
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
// applies seed before any subtask can start, and executes.
func (e *Engine) start(cfg workflow.Config, trigger string, wait bool, chain []string, seed func(*workflow.Run)) (workflow.Run, error) {
	if err := workflow.CheckChain(chain, cfg.Key()); err != nil {
		return workflow.Run{}, err
	}
	ar, err := e.claim(context.Background(), cfg, trigger, chain)
	if err != nil {
		return workflow.Run{}, err
	}
	if seed != nil {
		ar.update(seed)
	}
	go e.execute(cfg, ar)
	if !wait {
		return ar.snapshot(), nil
	}
	<-ar.done
	return ar.snapshot(), nil
}

// Pause on the task disarms its triggers — cron and watch — and stops
// its run in flight: what `pm2 task pause` does to a cron task. An
// explicit restart still works: pausing silences the schedule.
//
// Pause on a subtask keeps it — every subtask inside it, for a group —
// from starting, in the run in flight as well as in every later one. It
// and its downstream stay pending, and the run ends as soon as nothing
// else can start; a subtask already running is let finish.
func (e *Engine) Pause(ref string) error {
	cfg, path, err := e.resolveRef(ref)
	if err != nil {
		return err
	}
	if path != "" {
		return e.setStagePaused(cfg.Key(), path, true)
	}
	if err := e.setPaused(cfg.Key(), true); err != nil {
		return err
	}
	e.disarm(cfg.Key())
	e.stopInflight(cfg.Key())
	return nil
}

// Resume on the task re-arms its triggers; like resuming a cron task it
// does not start a run, the next fire does. Resume on a subtask lets it
// start again, and the run in flight looks at once.
func (e *Engine) Resume(ref string) error {
	cfg, path, err := e.resolveRef(ref)
	if err != nil {
		return err
	}
	if path != "" {
		if err := e.setStagePaused(cfg.Key(), path, false); err != nil {
			return err
		}
		e.mu.RLock()
		ar := e.inflight[cfg.Key()]
		e.mu.RUnlock()
		if ar != nil {
			ar.nudge()
		}
		return nil
	}
	if err := e.setPaused(cfg.Key(), false); err != nil {
		return err
	}
	e.mu.RLock()
	defs := e.snapshotDefsLocked()
	e.mu.RUnlock()
	e.armAll(defs)
	return nil
}

func (e *Engine) setStagePaused(key, path string, paused bool) error {
	e.mu.Lock()
	cfg, ok := e.defs[key]
	if !ok {
		e.mu.Unlock()
		return fmt.Errorf("%w: %s", ErrUnknownTask, key)
	}
	// WithPaused copies along the path: a run in flight holds the old
	// tree by value.
	next, ok := cfg.WithPaused(path, paused)
	if !ok {
		e.mu.Unlock()
		return fmt.Errorf("task %s has no subtask %q", key, path)
	}
	e.defs[key] = next
	defs := e.snapshotDefsLocked()
	e.mu.Unlock()
	return e.persist(defs)
}

func (e *Engine) setPaused(key string, paused bool) error {
	e.mu.Lock()
	cfg, ok := e.defs[key]
	if !ok {
		e.mu.Unlock()
		return fmt.Errorf("%w: %s", ErrUnknownTask, key)
	}
	cfg.Paused = paused
	e.defs[key] = cfg
	defs := e.snapshotDefsLocked()
	e.mu.Unlock()
	return e.persist(defs)
}
