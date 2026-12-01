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
	chain []string // ancestry, root first — the runtime cycle guard

	// ctx and cancel are created when the run is claimed, not when
	// execute starts. A run is reachable by StopRun the moment it holds
	// the single-flight slot, and a cancel that is still a no-op at that
	// point would make StopRun silently do nothing and then block until
	// the stage finished on its own.
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	// log is the run's own log, opened by execute before any stage
	// starts and closed after the last one ends. It is never reassigned
	// in between, so stage goroutines read it without the lock; nil when
	// it could not be opened.
	log *logfile.Writer
}

// logf writes one line to the run log. One Fprintf is one Write, and
// logfile.Writer serialises Writes, so concurrent stages never split
// each other's lines.
func (a *activeRun) logf(format string, args ...any) {
	if a.log == nil {
		return
	}
	fmt.Fprintf(a.log, format+"\n", args...)
}

// newActiveRun builds a claimed run. Its ancestry is the parent's for a
// nested call, otherwise inherited — the chain a stage process passed
// back in through workflow.ChainEnv, nil for a run nobody descends from.
func newActiveRun(parentCtx context.Context, cfg workflow.Config, trigger string, parent *activeRun, inherited []string) *activeRun {
	now := timeNow()
	run := workflow.Run{
		ID:        runhistory.NewRunID(now),
		Namespace: cfg.Namespace,
		Name:      cfg.Name,
		Trigger:   trigger,
		StartedAt: now,
		Status:    "",
		Stages:    make([]workflow.StageRun, 0, len(cfg.Stages)),
	}
	for i, st := range cfg.Stages {
		run.Stages = append(run.Stages, workflow.StageRun{
			Index: i, Name: st.Name, Kind: st.Kind(), Ref: st.Ref(),
			Status: runhistory.StatusPending,
		})
	}

	chain := append(append([]string{}, inherited...), cfg.Key())
	run.Depth = len(inherited)
	if parent != nil {
		snap := parent.snapshot()
		run.ParentRunID = snap.ID
		run.Depth = snap.Depth + 1
		chain = append(append([]string{}, parent.ancestry()...), cfg.Key())
	}

	ctx, cancel := context.WithCancel(parentCtx)
	return &activeRun{run: run, chain: chain, ctx: ctx, cancel: cancel, done: make(chan struct{})}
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

// execute runs the stages as their dependencies allow and journals the
// outcome.
//
// It is a check round driven by completions: every time a stage ends,
// each pending stage whose dependencies have all finished starts. A
// dependency is satisfied by success, or by failure when the waiting
// stage lists it in continue_on_error. Otherwise a failure leaves its
// downstream pending; independent branches carry on.
// The run ends when nothing is running and nothing more can start.
func (e *Engine) execute(cfg workflow.Config, ar *activeRun) {
	ctx := ar.ctx
	e.openRunLog(cfg, ar)

	defer func() {
		ar.cancel()
		// The release and the journal write both happen even if a stage
		// panicked: a wedged single-flight slot would disable this
		// workflow for the lifetime of the daemon, including its cron.
		if r := recover(); r != nil {
			ar.update(func(run *workflow.Run) {
				run.Status = runhistory.StatusFailed
				run.Error = fmt.Sprintf("panic: %v", r)
				run.EndedAt = timeNow()
			})
			slog.Error("workflow run panicked", "workflow", cfg.Key(), "run_id", ar.runID(), "panic", r)
		}
		snap := ar.snapshot()
		ar.logf("run %s %s%s", snap.ID, snap.Status, suffixIf(": ", snap.Error))
		if ar.log != nil {
			_ = ar.log.Close()
		}
		e.release(cfg.Key(), ar)
		e.recordRun(snap)
		close(ar.done)
	}()

	index := make(map[string]int, len(cfg.Stages))
	for i, st := range cfg.Stages {
		index[st.Name] = i
	}
	// status is this goroutine's own view of every stage; ar.run is the
	// published copy. Only this loop writes either, so reading the local
	// one needs no lock.
	// The claimed run seeds it: every stage is pending, except on a
	// retry, where stages the previous run finished arrive as success.
	status := make([]runhistory.Status, len(cfg.Stages))
	for i, st := range ar.snapshot().Stages {
		status[i] = st.Status
		if st.CarriedFrom != "" {
			ar.logf("stage %s success, carried over from run %s", st.Name, st.CarriedFrom)
		}
	}
	ready := func(i int) bool {
		for _, dep := range cfg.Dependencies(i) {
			switch status[index[dep]] {
			case runhistory.StatusSuccess:
			case runhistory.StatusFailed:
				if !cfg.Tolerates(i, dep) {
					return false
				}
			default:
				// pending, running, or cancelled: a cancelled stage is
				// not a failure anyone opted to tolerate.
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
		for i := range cfg.Stages {
			if status[i] != runhistory.StatusPending || cfg.Stages[i].Paused || !ready(i) {
				continue
			}
			status[i] = runhistory.StatusRunning
			running++
			go func(i int) { results <- e.runStageSafe(ctx, cfg, ar, i) }(i)
		}
	}

	// Notifications go out concurrently so a slow Slack call never holds
	// up the next check round, and are joined before the run finishes so
	// a --wait caller sees the run only after they went out.
	var notified sync.WaitGroup
	checkRound()
	for running > 0 {
		result := <-results
		running--
		status[result.Index] = result.Status
		ar.update(func(run *workflow.Run) { run.Stages[result.Index] = result })
		if e.onStageFailure != nil && result.Status == runhistory.StatusFailed && result.Kind != workflow.StageWorkflow {
			snap := ar.snapshot()
			notified.Add(1)
			go func() {
				defer notified.Done()
				e.onStageFailure(snap, result)
			}()
		}
		checkRound()
	}
	notified.Wait()

	runStatus, runErr := summarize(ctx, cfg, ar.snapshot().Stages)
	ar.update(func(run *workflow.Run) {
		run.Status = runStatus
		run.Error = runErr
		run.EndedAt = timeNow()
	})
}

// summarize derives the run's outcome from its stages. A run is a
// success only when every stage finished with exit 0: a failure some
// dependent tolerated still failed, it just did not stop that dependent.
func summarize(ctx context.Context, cfg workflow.Config, stages []workflow.StageRun) (runhistory.Status, string) {
	status := runhistory.StatusSuccess
	var failures, notRun []string
	for i, st := range stages {
		switch st.Status {
		case runhistory.StatusSuccess:
		case runhistory.StatusPending:
			notRun = append(notRun, st.Name)
			if cfg.Stages[i].Paused {
				notRun[len(notRun)-1] += " (paused)"
			}
		case runhistory.StatusCancelled:
			status = runhistory.StatusCancelled
			failures = append(failures, fmt.Sprintf("stage %d (%q) %s", i+1, st.Name, describeStageFailure(st)))
		default:
			if status == runhistory.StatusSuccess {
				status = runhistory.StatusFailed
			}
			// The run-level error names the stage. A bare "exit status 2"
			// lifted from the stage is true but useless at the top of a
			// listing, where the whole question is which stage stopped it.
			failures = append(failures, fmt.Sprintf("stage %d (%q) %s", i+1, st.Name, describeStageFailure(st)))
		}
	}
	if len(notRun) > 0 {
		// Pending stages are recorded, not omitted: a reader has to see
		// the whole declared graph to know where it stopped.
		if ctx.Err() != nil {
			status = runhistory.StatusCancelled
			failures = append(failures, "run cancelled")
		}
		failures = append(failures, "not run: "+strings.Join(notRun, ", "))
	}
	return status, strings.Join(failures, "; ")
}

// runStageSafe runs one stage on its own goroutine. A panic here would
// otherwise take the whole daemon down — execute's recover only covers
// its own goroutine — so it becomes the stage's failure instead.
func (e *Engine) runStageSafe(ctx context.Context, cfg workflow.Config, ar *activeRun, i int) (result workflow.StageRun) {
	defer func() {
		if r := recover(); r != nil {
			st := cfg.Stages[i]
			result = workflow.StageRun{
				Index: i, Name: st.Name, Kind: st.Kind(), Ref: st.Ref(),
				Status: runhistory.StatusFailed, Error: fmt.Sprintf("panic: %v", r),
				EndedAt: timeNow(),
			}
			slog.Error("workflow stage panicked", "workflow", cfg.Key(), "run_id", ar.runID(), "stage", st.Name, "panic", r)
		}
	}()
	return e.runStage(ctx, cfg, cfg.Stages[i], ar, i)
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

// runStage dispatches one stage by kind.
func (e *Engine) runStage(ctx context.Context, cfg workflow.Config, st workflow.Stage, ar *activeRun, idx int) workflow.StageRun {
	result := workflow.StageRun{
		Index: idx, Name: st.Name, Kind: st.Kind(), Ref: st.Ref(),
		Status: runhistory.StatusRunning, StartedAt: timeNow(),
	}
	ar.publishStage(idx, result)

	switch st.Kind() {
	case workflow.StageWorkflow:
		e.runNested(ctx, st, ar, &result)
	case workflow.StageTask:
		appCfg, err := e.tasks.LookupTask(st.Task)
		if err != nil {
			result.Status = runhistory.StatusFailed
			result.Error = err.Error()
			break
		}
		// A task stage runs the task's command exactly once. Instances,
		// Cron, CronRestart, Watch, MaxRestarts, Paused, and Optional all
		// describe how a task is *supervised*, which has no meaning for
		// a single execution — and honouring any of them here would turn
		// a stage into a second registration of an existing task.
		e.execStage(ctx, stageExec{
			Script:  appCfg.Script,
			Args:    appCfg.Args,
			Env:     appCfg.Env,
			BaseEnv: appCfg.BaseEnv,
			CWD:     appCfg.CWD,
			Timeout: cfg.TimeoutDuration(st),
		}, cfg, ar, idx, &result)
	default:
		e.execStage(ctx, stageExec{
			Script:  st.Script,
			Args:    st.Args,
			Env:     mergeEnv(cfg.Env, st.Env),
			BaseEnv: cfg.BaseEnv,
			CWD:     st.CWD,
			Timeout: cfg.TimeoutDuration(st),
		}, cfg, ar, idx, &result)
	}

	result.EndedAt = timeNow()
	ar.logf("stage %s %s after %s%s", result.Name, result.Status,
		result.EndedAt.Sub(result.StartedAt).Round(time.Millisecond), stageOutcomeDetail(result))
	return result
}

// stageOutcomeDetail is the run log's account of how a stage ended:
// nothing more for a success, the concrete cause otherwise.
func stageOutcomeDetail(st workflow.StageRun) string {
	switch {
	case st.Status == runhistory.StatusSuccess && st.ChildRunID != "":
		return " (run " + st.ChildRunID + ")"
	case st.Status == runhistory.StatusSuccess:
		return ""
	case st.ChildRunID != "":
		return fmt.Sprintf(" (run %s): %s", st.ChildRunID, describeStageFailure(st))
	default:
		return ": " + describeStageFailure(st)
	}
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
		slog.Error("workflow run log open failed", "workflow", cfg.Key(), "run_id", snap.ID, "err", err)
		return
	}
	ar.log = w
	ar.update(func(run *workflow.Run) { run.LogName = name })
	ar.logf("run %s started (trigger %s%s)", snap.ID, snap.Trigger, suffixIf(", based on ", snap.BasedOn))
}

// runNested executes a child workflow inline. The stage blocks until the
// child finishes, so the child's outcome is the stage's outcome.
func (e *Engine) runNested(ctx context.Context, st workflow.Stage, ar *activeRun, result *workflow.StageRun) {
	e.mu.RLock()
	childKey, ok := workflow.Resolve(e.defs, st.Workflow)
	childCfg := e.defs[childKey]
	e.mu.RUnlock()

	if !ok {
		result.Status = runhistory.StatusFailed
		result.Error = fmt.Sprintf("%v: %s", ErrUnknownWorkflow, st.Workflow)
		return
	}

	if err := workflow.CheckChain(ar.ancestry(), childKey); err != nil {
		result.Status = runhistory.StatusFailed
		result.Error = err.Error()
		return
	}

	// The child's context descends from the parent's, so cancelling the
	// root cancels the whole tree.
	child, err := e.claim(ctx, childCfg, runhistory.TriggerNested, ar, nil)
	if err != nil {
		result.Status = runhistory.StatusFailed
		result.Error = err.Error()
		return
	}

	e.execute(childCfg, child)
	<-child.done

	snap := child.snapshot()
	result.ChildRunID = snap.ID
	result.Status = snap.Status
	result.Error = snap.Error
}

// mergeEnv layers the stage's own variables over the workflow's.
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
