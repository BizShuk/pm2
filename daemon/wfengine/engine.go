package wfengine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/bizshuk/pm2/cron"
	"github.com/bizshuk/pm2/daemon/executor"
	"github.com/bizshuk/pm2/process"
	"github.com/bizshuk/pm2/runhistory"
	"github.com/bizshuk/pm2/workflow"
)

// MaxConcurrentRuns bounds how many workflow runs may be in flight at
// once. Single flight already stops one workflow from stacking on
// itself; this bounds the fan-out single flight cannot see — thirty-two
// distinct workflows each triggering the next.
const MaxConcurrentRuns = 32

var (
	// ErrRunInProgress is the one symbol a caller outside this package
	// needs to match on: the web layer turns it into HTTP 409.
	ErrRunInProgress = errors.New("workflow run already in progress")

	// ErrTooManyRuns reports the MaxConcurrentRuns ceiling.
	ErrTooManyRuns = errors.New("too many workflow runs in flight")

	// ErrUnknownWorkflow reports a reference no registered workflow matches.
	ErrUnknownWorkflow = errors.New("unknown workflow")
)

// TaskLookup is the entire contract wfengine needs from the daemon: given
// a task reference, the static config to run once.
//
// It returns a value copy, never a live registry entry — reading fields
// off a *ManagedProcess from here would race with the daemon's own exit
// handling.
type TaskLookup interface {
	LookupTask(ref string) (process.AppConfig, error)
}

// Engine owns the registered workflow definitions, their schedules, and
// the runs in flight.
type Engine struct {
	homeDir string
	tasks   TaskLookup
	exec    *executor.Executor
	history *runhistory.Store

	// scheduler is the engine's own, never the ProcessManager's.
	// stopProcess removes scheduler entries by a flat string key, so a
	// task in a namespace that collides with a workflow namespace would
	// let `pm2 task stop` silently disarm a workflow's schedule.
	scheduler *cron.Scheduler

	// onStageFailure observes every script or task stage that ends
	// failed, while its run is still in flight. A stage is a task run,
	// so the daemon reports it exactly as it reports a failed task;
	// wfengine stays unaware of how, or whether, anyone is told. A
	// workflow stage is not reported: its child's own stages already
	// were, and a second message per level would page twice.
	onStageFailure func(workflow.Run, workflow.StageRun)

	// RestartDelay is how long a failed run waits before its automatic
	// retry — the workflow counterpart of ProcessManager.RestartDelay.
	// Set it before Load.
	RestartDelay time.Duration

	mu       sync.RWMutex
	defs     map[string]workflow.Config
	inflight map[string]*activeRun
	// restarts counts automatic retries per workflow since its last run
	// that was not one; retryTimers holds the one pending per workflow.
	// Both guarded by mu.
	restarts    map[string]int
	retryTimers map[string]*time.Timer

	// watchers holds each watching workflow's file watchers. It has its
	// own lock: arming happens outside mu, from Register, Pause, Resume,
	// and Delete, which may race one another.
	watchMu  sync.Mutex
	watchers map[string][]io.Closer
}

// DefaultRestartDelay matches the delay before a crashed task restarts.
const DefaultRestartDelay = 30 * time.Second

// New returns an engine rooted at the pm2 state directory. Nothing is
// loaded or armed until Load runs.
func New(homeDir string, tasks TaskLookup, history *runhistory.Store) *Engine {
	return &Engine{
		homeDir:   homeDir,
		tasks:     tasks,
		exec:      executor.NewExecutor(homeDir),
		history:   history,
		scheduler: cron.New(),

		RestartDelay: DefaultRestartDelay,
		defs:         make(map[string]workflow.Config),
		inflight:     make(map[string]*activeRun),
		restarts:     make(map[string]int),
		retryTimers:  make(map[string]*time.Timer),
		watchers:     make(map[string][]io.Closer),
	}
}

// SetOnStageFailure installs the failed-stage observer. Call it before
// Load: the field is read without a lock by every run.
func (e *Engine) SetOnStageFailure(fn func(workflow.Run, workflow.StageRun)) {
	e.onStageFailure = fn
}

// Load reads the persisted definitions and arms their schedules. A
// missing dump is an empty engine, not an error — a daemon that has
// never applied a workflow has no file to read.
func (e *Engine) Load() error {
	data, err := os.ReadFile(workflow.DumpPath(e.homeDir))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read workflow dump: %w", err)
	}

	var cfgs []workflow.Config
	if err := json.Unmarshal(data, &cfgs); err != nil {
		return fmt.Errorf("parse workflow dump: %w", err)
	}

	e.mu.Lock()
	for _, c := range cfgs {
		c.Normalize("")
		e.defs[c.Key()] = c
	}
	defs := e.snapshotDefsLocked()
	e.mu.Unlock()

	e.armAll(defs)
	return nil
}

// Register upserts definitions, persists them, and re-arms every
// trigger. A workflow already registered keeps its paused state unless
// applyPaused is set. It returns the keys it registered plus non-fatal warnings.
//
// A declared cycle rejects the whole batch and changes nothing: half a
// workflow graph is not a useful intermediate state. A dangling
// reference or an unparsable cron expression is a warning instead — the
// target may live in another ecosystem file, and a bad schedule should
// not stop the other workflows in the same file from registering.
func (e *Engine) Register(cfgs []workflow.Config, applyPaused bool) ([]string, []string, error) {
	for _, c := range cfgs {
		if err := c.Validate(); err != nil {
			return nil, nil, err
		}
	}

	e.mu.Lock()
	merged := make(map[string]workflow.Config, len(e.defs)+len(cfgs))
	for k, v := range e.defs {
		merged[k] = v
	}
	for _, c := range cfgs {
		if prev, known := e.defs[c.Key()]; known {
			paused := c.Paused
			c = carryPaused(prev, c)
			if applyPaused {
				c.Paused = paused
			}
		}
		merged[c.Key()] = c
	}
	// The binding cycle check. The load-time one saw a single file; this
	// one sees every workflow the daemon knows.
	if err := workflow.CheckAcyclic(merged); err != nil {
		e.mu.Unlock()
		return nil, nil, err
	}
	e.defs = merged
	defs := e.snapshotDefsLocked()
	e.mu.Unlock()

	if err := e.persist(defs); err != nil {
		return nil, nil, err
	}

	registered := make([]string, 0, len(cfgs))
	for _, c := range cfgs {
		registered = append(registered, c.Key())
	}
	sort.Strings(registered)

	return registered, e.armAll(defs), nil
}

// carryPaused copies the daemon-owned pause state of the registered
// definition onto an incoming one: re-applying a file never resumes a
// workflow or a stage, exactly as it never resumes a paused task. A
// workflow registered for the first time keeps the Paused the CLI sent,
// which is how `optional: true` arrives.
func carryPaused(prev, next workflow.Config) workflow.Config {
	next.Paused = prev.Paused
	stages := make([]workflow.Stage, len(next.Stages))
	copy(stages, next.Stages)
	for i := range stages {
		stages[i].Paused = false
		if j, ok := prev.StageIndex(stages[i].Name); ok {
			stages[i].Paused = prev.Stages[j].Paused
		}
	}
	next.Stages = stages
	return next
}

// Delete unregisters a workflow and disarms its schedule. Run history is
// left alone: a deleted workflow's past runs are exactly what someone
// asking "what happened last night" needs.
func (e *Engine) Delete(ref string) error {
	e.mu.Lock()
	key, ok := workflow.Resolve(e.defs, ref)
	if !ok {
		e.mu.Unlock()
		return fmt.Errorf("%w: %s", ErrUnknownWorkflow, ref)
	}
	delete(e.defs, key)
	delete(e.restarts, key)
	defs := e.snapshotDefsLocked()
	e.mu.Unlock()

	e.disarm(key)
	return e.persist(defs)
}

// List returns every declared workflow with whatever is known about its
// most recent execution.
func (e *Engine) List() []workflow.Status {
	e.mu.RLock()
	defs := e.snapshotDefsLocked()
	live := make(map[string]*activeRun, len(e.inflight))
	for key, ar := range e.inflight {
		live[key] = ar
	}
	e.mu.RUnlock()

	e.mu.RLock()
	restarts := make(map[string]int, len(e.restarts))
	for k, n := range e.restarts {
		restarts[k] = n
	}
	e.mu.RUnlock()

	out := make([]workflow.Status, 0, len(defs))
	for _, key := range workflow.Keys(defs) {
		st := workflow.Status{
			Config:      defs[key],
			StageStatus: map[string]runhistory.Status{},
			StageLogs:   map[string]string{},
			Restarts:    restarts[key],
		}
		if ar, running := live[key]; running {
			run := ar.snapshot()
			st.Running, st.RunID = true, run.ID
			st.LogFile = e.logPathOf(run.LogName)
			for _, s := range run.Stages {
				st.StageStatus[s.Name] = s.Status
				if s.LogName != "" {
					st.StageLogs[s.Name] = e.logPathOf(s.LogName)
				}
			}
		} else if last, ok := e.latestRecord(key, false); ok {
			st.LastStatus, st.LastRunAt, st.RunID = last.Status, last.FinishedAt, last.RunID
			// A cron skip carries no stages and no log; the stages and
			// logs shown are those of the last run that had them, and
			// RunID names that run.
			shown := last
			if len(last.Stages) == 0 {
				shown, _ = e.latestRecord(key, true)
			}
			if shown.RunID != "" {
				st.RunID, st.LogFile = shown.RunID, e.logPathOf(shown.Log)
			}
			for _, s := range shown.Stages {
				st.StageStatus[s.Name] = s.Status
				if s.Log != "" {
					st.StageLogs[s.Name] = e.logPathOf(s.Log)
				}
			}
		}
		out = append(out, st)
	}
	return out
}

// LiveRuns returns a snapshot of the runs currently executing. The
// journal only holds finished runs, so this is the only place an
// in-flight run is visible.
func (e *Engine) LiveRuns() []workflow.Run {
	e.mu.RLock()
	runs := make([]*activeRun, 0, len(e.inflight))
	for _, ar := range e.inflight {
		runs = append(runs, ar)
	}
	e.mu.RUnlock()

	out := make([]workflow.Run, 0, len(runs))
	for _, ar := range runs {
		out = append(out, ar.snapshot())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.After(out[j].StartedAt) })
	return out
}

// Run triggers one execution. wait blocks until the run reaches a
// terminal state; otherwise it returns as soon as the run is claimed,
// which is what a webhook needs.
//
// chain is the ancestry of the stage that asked for the run, if a stage
// did (workflow.ChainEnv); a workflow already on it is refused as a
// cycle. Every entry point that starts a run takes it.
func (e *Engine) Run(ref, trigger string, wait bool, chain ...string) (workflow.Run, error) {
	cfg, err := e.resolve(ref)
	if err != nil {
		return workflow.Run{}, err
	}
	return e.start(cfg, trigger, wait, chain, nil)
}

// StopRun cancels one run in flight.
func (e *Engine) StopRun(runID string) error {
	e.mu.RLock()
	var target *activeRun
	for _, ar := range e.inflight {
		if ar.runID() == runID {
			target = ar
			break
		}
	}
	e.mu.RUnlock()

	if target == nil {
		return fmt.Errorf("no run in flight with id %s", runID)
	}
	target.cancel()
	<-target.done
	return nil
}

// Close stops the scheduler and the file watchers. Runs in flight are
// left alone: the daemon exits immediately after, and a half-cancelled
// run would record an outcome less honest than no record at all.
func (e *Engine) Close() {
	e.scheduler.Stop()
	e.mu.Lock()
	for key, t := range e.retryTimers {
		t.Stop()
		delete(e.retryTimers, key)
	}
	e.mu.Unlock()
	e.watchMu.Lock()
	defer e.watchMu.Unlock()
	for key, ws := range e.watchers {
		closeAll(ws)
		delete(e.watchers, key)
	}
}

// claim takes the single-flight slot for a workflow, or reports why it
// could not.
func (e *Engine) claim(ctx context.Context, cfg workflow.Config, trigger string, parent *activeRun, inherited []string) (*activeRun, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	key := cfg.Key()
	if existing, running := e.inflight[key]; running {
		return nil, fmt.Errorf("%w: %s (run %s)", ErrRunInProgress, key, existing.runID())
	}
	if len(e.inflight) >= MaxConcurrentRuns {
		return nil, fmt.Errorf("%w: %d already running", ErrTooManyRuns, len(e.inflight))
	}

	ar := newActiveRun(ctx, cfg, trigger, parent, inherited)
	e.inflight[key] = ar
	return ar, nil
}

func (e *Engine) release(key string, ar *activeRun) {
	e.mu.Lock()
	if e.inflight[key] == ar {
		delete(e.inflight, key)
	}
	e.mu.Unlock()
}

// snapshotDefsLocked copies the definition map. Callers must hold e.mu.
func (e *Engine) snapshotDefsLocked() map[string]workflow.Config {
	out := make(map[string]workflow.Config, len(e.defs))
	for k, v := range e.defs {
		out[k] = v
	}
	return out
}

func (e *Engine) persist(defs map[string]workflow.Config) error {
	list := make([]workflow.Config, 0, len(defs))
	for _, key := range workflow.Keys(defs) {
		list = append(list, defs[key])
	}
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal workflow dump: %w", err)
	}
	if err := os.MkdirAll(workflow.Dir(e.homeDir), 0o755); err != nil {
		return fmt.Errorf("create workflow directory: %w", err)
	}
	if err := os.WriteFile(workflow.DumpPath(e.homeDir), data, 0o644); err != nil {
		return fmt.Errorf("write workflow dump: %w", err)
	}
	return nil
}

// recordRun appends a finished run to the journal. Best-effort, like
// every other journal write in pm2: the run already happened, and
// failing it now would misreport what occurred.
func (e *Engine) recordRun(run workflow.Run) {
	if e.history == nil {
		return
	}
	if err := e.history.AppendWorkflow(run.Record()); err != nil {
		slog.Error("workflow run history append failed", "workflow", run.Key(), "run_id", run.ID, "err", err)
	}
}

func (e *Engine) runLogPath(name string) string {
	return filepath.Join(runhistory.WorkflowLogsDir(e.homeDir), name)
}

// logPathOf is runLogPath for a name that may be absent.
func (e *Engine) logPathOf(name string) string {
	if name == "" {
		return ""
	}
	return e.runLogPath(name)
}
