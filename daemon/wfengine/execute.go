package wfengine

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/bizshuk/pm2/logfile"
	"github.com/bizshuk/pm2/runhistory"
	"github.com/bizshuk/pm2/workflow"
)

// timeNow is a seam for tests; production always uses the wall clock.
var timeNow = time.Now

// activeRun is one execution in flight.
type activeRun struct {
	mu    sync.Mutex
	run   workflow.Run
	chain []string // ancestry, root first — the cross-request cycle guard

	// ctx and cancel are created when the run is claimed, not when
	// execute starts. A run is reachable by a stop the moment it holds
	// the single-flight slot, and a cancel that is still a no-op at that
	// point would make the stop silently do nothing and then block until
	// the subtask finished on its own.
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	// wake asks the check round to look again without a subtask having
	// ended — a resumed subtask may now be able to start.
	wake chan struct{}

	// log is the run's own log, opened by execute before any subtask
	// starts and closed after the last one ends. It is never reassigned
	// in between, so subtask goroutines read it without the lock; nil
	// when it could not be opened.
	log *logfile.Writer
}

// logf writes one line to the run log. One Fprintf is one Write, and
// logfile.Writer serialises Writes, so concurrent subtasks never split
// each other's lines.
func (a *activeRun) logf(format string, args ...any) {
	if a.log == nil {
		return
	}
	fmt.Fprintf(a.log, format+"\n", args...)
}

// newActiveRun builds a claimed run over the flattened subtask list. Its
// ancestry is inherited — the chain a subtask process passed back in
// through workflow.ChainEnv, nil for a run nobody descends from — plus
// its own key.
func newActiveRun(parentCtx context.Context, cfg workflow.Config, trigger string, inherited []string) *activeRun {
	now := timeNow()
	flat := cfg.Flatten()
	run := workflow.Run{
		ID:        runhistory.NewRunID(now),
		Namespace: cfg.Namespace,
		Name:      cfg.Name,
		Trigger:   trigger,
		StartedAt: now,
		Stages:    make([]workflow.StageRun, 0, len(flat.Stages)),
	}
	for i, st := range flat.Stages {
		run.Stages = append(run.Stages, workflow.StageRun{
			Index: i, Name: st.Name, Status: runhistory.StatusPending,
		})
	}
	chain := append(append([]string{}, inherited...), cfg.Key())
	ctx, cancel := context.WithCancel(parentCtx)
	return &activeRun{
		run: run, chain: chain, ctx: ctx, cancel: cancel,
		done: make(chan struct{}), wake: make(chan struct{}, 1),
	}
}

// nudge wakes the check round; a wake already pending is enough.
func (a *activeRun) nudge() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

func (a *activeRun) runID() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.run.ID
}

func (a *activeRun) ancestry() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string{}, a.chain...)
}

func (a *activeRun) snapshot() workflow.Run {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := a.run
	out.Stages = append([]workflow.StageRun{}, a.run.Stages...)
	return out
}

// publishStage makes an in-flight stage visible to LiveRuns. Its Status
// is StatusRunning until the stage ends, which is what CurrentStage
// keys on.
func (a *activeRun) publishStage(idx int, st workflow.StageRun) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if idx >= 0 && idx < len(a.run.Stages) {
		a.run.Stages[idx] = st
	}
}

func (a *activeRun) update(fn func(*workflow.Run)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	fn(&a.run)
}

// execute runs the flattened subtasks as their dependencies allow and
// journals the outcome.
//
// It is a check round driven by completions: every time a subtask ends
// (or a paused one is resumed), each pending subtask whose dependencies
// have all finished starts. A dependency is satisfied by success, or by
// failure when the waiting subtask tolerates it. Otherwise a failure —
// or a pause — leaves its downstream pending; independent branches
// carry on. The run ends when nothing is running and nothing pending
// can start.
func (e *Engine) execute(cfg workflow.Config, ar *activeRun) {
	ctx := ar.ctx
	flat := cfg.Flatten()
	key := cfg.Key()
	e.openRunLog(cfg, ar)
	e.emitRunStart(cfg, ar.snapshot())
	written := map[int]bool{}

	defer func() {
		ar.cancel()
		// The release and the journal write both happen even if a
		// subtask panicked: a wedged single-flight slot would disable
		// this task for the lifetime of the daemon, including its cron.
		if r := recover(); r != nil {
			ar.update(func(run *workflow.Run) {
				run.Status = runhistory.StatusFailed
				run.Error = fmt.Sprintf("panic: %v", r)
				run.EndedAt = timeNow()
			})
			slog.Error("run panicked", "task", key, "run_id", ar.runID(), "panic", r)
		}
		snap := ar.snapshot()
		ar.logf("run %s %s%s", snap.ID, snap.Status, suffixIf(": ", snap.Error))
		if ar.log != nil {
			_ = ar.log.Close()
		}
		e.release(key, ar)
		e.recordRun(snap, written)
		e.emitRunEnd(cfg, snap)
		close(ar.done)
	}()

	// status is this goroutine's own view of every subtask; ar.run is
	// the published copy. Only this loop writes either, so reading the
	// local one needs no lock. The claimed run seeds it: every subtask
	// is pending, except on a restart, where subtasks the previous run
	// finished arrive as success.
	index := make(map[string]int, len(flat.Stages))
	for i, st := range flat.Stages {
		index[st.Name] = i
	}
	status := make([]runhistory.Status, len(flat.Stages))
	for i, st := range ar.snapshot().Stages {
		status[i] = st.Status
		if st.CarriedFrom != "" {
			ar.logf("subtask %s success, carried over from run %s", st.Name, st.CarriedFrom)
		}
	}
	ready := func(i int) bool {
		for _, dep := range flat.Dependencies(i) {
			switch status[index[dep]] {
			case runhistory.StatusSuccess:
			case runhistory.StatusFailed:
				if !flat.Tolerates(i, dep) {
					return false
				}
			default:
				// pending (paused or blocked), running, or cancelled: a
				// subtask that did not run is not a failure anyone
				// opted to tolerate.
				return false
			}
		}
		return true
	}

	results := make(chan workflow.StageRun)
	running := 0
	checkRound := func() {
		// A cancelled run starts nothing new; what is running is being
		// stopped through the same context and still reports back.
		if ctx.Err() != nil {
			return
		}
		// Pause is read live, not from the run's copy: pausing a subtask
		// of the run in flight holds it there.
		paused := e.pausedSubtasks(key, flat)
		for i := range flat.Stages {
			if status[i] != runhistory.StatusPending || paused[flat.Stages[i].Name] || !ready(i) {
				continue
			}
			status[i] = runhistory.StatusRunning
			running++
			e.emitStageStart(cfg, ar.snapshot(), flat.Stages[i].Name)
			go func(i int) { results <- e.runStageSafe(ctx, flat, ar, i) }(i)
		}
	}

	// Notifications go out concurrently so a slow Slack call never holds
	// up the next check round, and are joined before the run finishes so
	// a --wait caller sees the run only after they went out.
	var notified sync.WaitGroup
	checkRound()
	for running > 0 {
		select {
		case result := <-results:
			running--
			status[result.Index] = result.Status
			ar.update(func(run *workflow.Run) { run.Stages[result.Index] = result })
			snap := ar.snapshot()
			e.recordSubtask(snap, result)
			e.emitStageEnd(cfg, snap, result)
			written[result.Index] = true
			if e.onStageFailure != nil && result.Status == runhistory.StatusFailed {
				notified.Add(1)
				go func() {
					defer notified.Done()
					e.onStageFailure(snap, result)
				}()
			}
		case <-ar.wake:
		}
		checkRound()
	}
	notified.Wait()

	runStatus, runErr := summarize(ctx, ar.snapshot().Stages, e.pausedSubtasks(key, flat))
	ar.update(func(run *workflow.Run) {
		run.Status = runStatus
		run.Error = runErr
		run.EndedAt = timeNow()
	})
}

// pausedSubtasks reads which flattened subtasks are paused in the
// task's current definition, falling back to the run's own copy when
// the task was deleted mid-run.
func (e *Engine) pausedSubtasks(key string, flat workflow.Config) map[string]bool {
	e.mu.RLock()
	def, ok := e.defs[key]
	e.mu.RUnlock()
	if ok {
		flat = def.Flatten()
	}
	out := make(map[string]bool)
	for _, st := range flat.Stages {
		if st.Paused {
			out[st.Name] = true
		}
	}
	return out
}

// summarize derives the run's outcome from its subtasks. A run is a
// success only when every subtask finished with exit 0: a failure some
// dependent tolerated still failed, and a subtask that never ran —
// paused, or blocked behind a failure or a pause — is not a success
// either. A run with nothing but paused subtasks left over is failed.
func summarize(ctx context.Context, stages []workflow.StageRun, paused map[string]bool) (runhistory.Status, string) {
	status := runhistory.StatusSuccess
	var failures, notRun []string
	for i, st := range stages {
		switch st.Status {
		case runhistory.StatusSuccess:
		case runhistory.StatusPending:
			name := st.Name
			if paused[name] {
				name += " (paused)"
			}
			notRun = append(notRun, name)
		case runhistory.StatusCancelled:
			status = runhistory.StatusCancelled
			failures = append(failures, fmt.Sprintf("subtask %d (%q) %s", i+1, st.Name, describeStageFailure(st)))
		default:
			if status == runhistory.StatusSuccess {
				status = runhistory.StatusFailed
			}
			// The run-level error names the subtask. A bare "exit status
			// 2" lifted from it is true but useless at the top of a
			// listing, where the whole question is which one stopped it.
			failures = append(failures, fmt.Sprintf("subtask %d (%q) %s", i+1, st.Name, describeStageFailure(st)))
		}
	}
	if len(notRun) > 0 {
		// Pending subtasks are recorded, not omitted: a reader has to
		// see the whole declared graph to know where it stopped.
		switch {
		case ctx.Err() != nil:
			status = runhistory.StatusCancelled
			failures = append(failures, "run cancelled")
		case status == runhistory.StatusSuccess:
			status = runhistory.StatusFailed
		}
		failures = append(failures, "not run: "+strings.Join(notRun, ", "))
	}
	return status, strings.Join(failures, "; ")
}

// runStageSafe runs one subtask on its own goroutine. A panic here would
// otherwise take the whole daemon down — execute's recover only covers
// its own goroutine — so it becomes the subtask's failure instead.
func (e *Engine) runStageSafe(ctx context.Context, flat workflow.Config, ar *activeRun, i int) (result workflow.StageRun) {
	defer func() {
		if r := recover(); r != nil {
			st := flat.Stages[i]
			result = workflow.StageRun{
				Index: i, Name: st.Name,
				Status: runhistory.StatusFailed, Error: fmt.Sprintf("panic: %v", r),
				EndedAt: timeNow(),
			}
			slog.Error("subtask panicked", "task", flat.Key(), "run_id", ar.runID(), "subtask", st.Name, "panic", r)
		}
	}()
	return e.runStage(ctx, flat, flat.Stages[i], ar, i)
}

// describeStageFailure renders why a stage stopped the run, preferring
// the concrete fact (a signal, an exit code) over the wrapped error.
func describeStageFailure(st workflow.StageRun) string {
	switch {
	case st.Signal != "":
		return "was terminated by " + st.Signal
	case st.ExitKnown:
		return fmt.Sprintf("exited %d", st.ExitCode)
	case st.Error != "":
		return st.Error
	default:
		return string(st.Status)
	}
}

// runStage runs one script subtask of the flattened list.
func (e *Engine) runStage(ctx context.Context, flat workflow.Config, st workflow.Stage, ar *activeRun, idx int) workflow.StageRun {
	result := workflow.StageRun{
		Index: idx, Name: st.Name,
		Status: runhistory.StatusRunning, StartedAt: timeNow(),
	}
	ar.publishStage(idx, result)

	e.execStage(ctx, stageExec{
		Script:  st.Script,
		Args:    st.Args,
		Env:     mergeEnv(flat.Env, st.Env),
		BaseEnv: flat.BaseEnv,
		CWD:     st.CWD,
		Timeout: flat.TimeoutDuration(st),
	}, flat, ar, idx, &result)

	result.EndedAt = timeNow()
	ar.logf("subtask %s %s after %s%s", result.Name, result.Status,
		result.EndedAt.Sub(result.StartedAt).Round(time.Millisecond), stageOutcomeDetail(result))
	return result
}

// stageOutcomeDetail is the run log's account of how a stage ended:
// nothing more for a success, the concrete cause otherwise.
func stageOutcomeDetail(st workflow.StageRun) string {
	if st.Status == runhistory.StatusSuccess {
		return ""
	}
	return ": " + describeStageFailure(st)
}

func suffixIf(sep, s string) string {
	if s == "" {
		return ""
	}
	return sep + s
}

// openRunLog opens the run's own log and records its name on the run.
// A run whose log cannot be opened still runs: the log is how a person
// reads a run, the stage results are what the engine acts on.
func (e *Engine) openRunLog(cfg workflow.Config, ar *activeRun) {
	snap := ar.snapshot()
	name := runhistory.RunLogName(cfg.Key(), snap.ID)
	w, err := logfile.Open(e.runLogPath(name))
	if err != nil {
		slog.Error("run log open failed", "task", cfg.Key(), "run_id", snap.ID, "err", err)
		return
	}
	ar.log = w
	ar.update(func(run *workflow.Run) { run.LogName = name })
	ar.logf("run %s started (trigger %s%s)", snap.ID, snap.Trigger, suffixIf(", based on ", snap.BasedOn))
}

// mergeEnv layers the subtask's own variables over the task's.
func mergeEnv(base, override map[string]string) map[string]string {
	if len(base) == 0 && len(override) == 0 {
		return nil
	}
	out := make(map[string]string, len(base)+len(override))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range override {
		out[k] = v
	}
	return out
}
