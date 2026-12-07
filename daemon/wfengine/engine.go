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
	"strings"
	"sync"
	"time"

	"github.com/bizshuk/pm2/cron"
	"github.com/bizshuk/pm2/daemon/executor"
	"github.com/bizshuk/pm2/hook"
	"github.com/bizshuk/pm2/process"
	"github.com/bizshuk/pm2/runhistory"
	"github.com/bizshuk/pm2/workflow"
)

// MaxConcurrentRuns bounds how many runs may be in flight at once.
// Single flight already stops one task from stacking on itself; this
// bounds the fan-out single flight cannot see — thirty-two distinct
// tasks each restarting the next.
const MaxConcurrentRuns = 32

// closeGrace bounds how long Close waits for cancelled runs to journal.
// A wedged subtask delays shutdown; it never prevents it.
const closeGrace = 10 * time.Second

var (
	// ErrRunInProgress reports a second run of a task already running.
	ErrRunInProgress = errors.New("run already in progress")

	// ErrTooManyRuns reports the MaxConcurrentRuns ceiling.
	ErrTooManyRuns = errors.New("too many runs in flight")

	// ErrUnknownTask reports a reference no registered task with
	// subtasks matches.
	ErrUnknownTask = errors.New("unknown task")

	// ErrKeyTaken reports a registration whose key a script task already
	// holds: task keys are unique across both kinds.
	ErrKeyTaken = errors.New("task key already taken")
)

// TaskKeys is the entire contract wfengine needs from the daemon: whether
// a script task already holds a key. Keys are unique across script
// tasks and tasks with subtasks, so a full name always addresses one
// thing.
type TaskKeys interface {
	HasTaskKey(key string) bool
}

// Engine owns the registered definitions, their schedules, and the runs
// in flight.
type Engine struct {
	homeDir string
	tasks   TaskKeys
	exec    *executor.Executor
	history *runhistory.Store
	environ func() []string // see SetEnviron

	// scheduler is the engine's own, never the ProcessManager's.
	// stopProcess removes scheduler entries by a flat string key, so
	// sharing one would let a process operation disarm this schedule.
	scheduler *cron.Scheduler

	// onStageFailure observes every subtask that ends failed, while its
	// run is still in flight. A subtask is a task run, so the daemon
	// reports it exactly as it reports a failed task; wfengine stays
	// unaware of how, or whether, anyone is told.
	onStageFailure func(workflow.Run, workflow.StageRun)

	// hooks receives every run and subtask lifecycle event. Nil-safe.
	hooks *hook.Bus

	// onPersistFailure counts a journal append that failed silently.
	onPersistFailure func(target string)

	mu       sync.RWMutex
	defs     map[string]workflow.Config
	inflight map[string]*activeRun

	// watchers holds each watching task's file watchers. It has its own
	// lock: arming happens outside mu, from Register, Pause, Resume, and
	// Delete, which may race one another.
	watchMu  sync.Mutex
	watchers map[string][]io.Closer
}

// New returns an engine rooted at the pm2 state directory. Nothing is
// loaded or armed until Load runs.
func New(homeDir string, tasks TaskKeys, history *runhistory.Store) *Engine {
	return &Engine{
		homeDir:   homeDir,
		tasks:     tasks,
		exec:      executor.NewExecutor(homeDir),
		history:   history,
		environ:   os.Environ,
		scheduler: cron.New(),

		defs:     make(map[string]workflow.Config),
		inflight: make(map[string]*activeRun),
		watchers: make(map[string][]io.Closer),
	}
}

// SetEnviron replaces the source of the environment a subtask inherits
// (the daemon's own by default). Call it before Load: the field is read
// without a lock by every run.
func (e *Engine) SetEnviron(environ func() []string) {
	e.environ = environ
}

// SetHooks installs the event bus. Call it before Load: the field is
// read without a lock by every run.
func (e *Engine) SetHooks(b *hook.Bus) {
	e.hooks = b
}

// SetOnPersistFailure installs the silent-write-failure observer. Call
// it before Load.
func (e *Engine) SetOnPersistFailure(fn func(target string)) {
	e.onPersistFailure = fn
}

// ScheduleCount is the number of armed cron schedules.
func (e *Engine) ScheduleCount() int { return e.scheduler.EntryCount() }

func (e *Engine) persistFailed() {
	if e.onPersistFailure != nil {
		e.onPersistFailure("journal")
	}
}

// SetOnStageFailure installs the failed-subtask observer. Call it before
// Load: the field is read without a lock by every run.
func (e *Engine) SetOnStageFailure(fn func(workflow.Run, workflow.StageRun)) {
	e.onStageFailure = fn
}

// Load reads the persisted definitions and arms their schedules. A
// missing dump is an empty engine, not an error — a daemon that has
// never applied a task with subtasks has no file to read.
//
// A definition that no longer validates — a dump written in an older
// shape — is dropped and reported, never half-loaded: the error names
// it so the operator knows to `pm2 apply` its file again.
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

	var dropped []string
	e.mu.Lock()
	for _, c := range cfgs {
		c.Normalize("")
		if err := c.Validate(); err != nil {
			dropped = append(dropped, c.Key())
			continue
		}
		e.defs[c.Key()] = c
	}
	defs := e.snapshotDefsLocked()
	e.mu.Unlock()

	e.armAll(defs)
	if len(dropped) > 0 {
		return fmt.Errorf("dropped %d definition(s) in an outdated format, re-apply their ecosystem files: %s",
			len(dropped), strings.Join(dropped, ", "))
	}
	return nil
}

// Register upserts definitions, persists them, and re-arms every
// trigger. A task already registered keeps its paused state — its own
// and each subtask's — unless applyPaused is set. It returns the keys it
// registered plus non-fatal warnings.
//
// An invalid definition, or a key a script task already holds, rejects
// the whole batch and changes nothing. An unparsable cron expression is
// a warning instead: a bad schedule should not stop the other tasks in
// the same file from registering.
func (e *Engine) Register(cfgs []workflow.Config, applyPaused bool) ([]string, []string, error) {
	for _, c := range cfgs {
		if err := c.Validate(); err != nil {
			return nil, nil, err
		}
		if e.tasks != nil && e.tasks.HasTaskKey(c.Key()) {
			return nil, nil, fmt.Errorf("%w: %s is a script task; delete it first", ErrKeyTaken, c.Key())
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
// definition onto an incoming one, each subtask matched by full path:
// re-applying a file never resumes a task or a subtask, exactly as it
// never resumes a paused script task. A task registered for the first
// time keeps the Paused the CLI sent, which is how `optional: true`
// arrives.
func carryPaused(prev, next workflow.Config) workflow.Config {
	next = next.ApplyPaused(prev.PausedPaths())
	next.Paused = prev.Paused
	return next
}

// HasKey reports whether a task with subtasks holds key exactly — the
// daemon's half of the uniqueness check, for a script task about to
// register.
func (e *Engine) HasKey(key string) bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	_, ok := e.defs[key]
	return ok
}

// Owns reports whether ref — a task reference, optionally followed by a
// subtask path — names a task this engine holds. An ambiguous bare name
// is an error naming the candidates.
func (e *Engine) Owns(ref string) (bool, error) {
	top, _ := workflow.SplitRef(ref)
	e.mu.RLock()
	defer e.mu.RUnlock()
	if _, ok := workflow.Resolve(e.defs, top); ok {
		return true, nil
	}
	if candidates := workflow.AmbiguousRef(e.defs, top); len(candidates) > 1 {
		return false, fmt.Errorf("task %q is ambiguous: %s", top, strings.Join(candidates, ", "))
	}
	return false, nil
}

// InNamespace lists the registered tasks in namespace ns, sorted.
func (e *Engine) InNamespace(ns string) []string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	var out []string
	for _, key := range workflow.Keys(e.defs) {
		if e.defs[key].Namespace == ns {
			out = append(out, key)
		}
	}
	return out
}

// Keys lists the registered tasks, sorted — what `all` expands to.
func (e *Engine) Keys() []string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return workflow.Keys(e.defs)
}

// Delete stops the task's run in flight, then unregisters it and disarms
// its schedule. A subtask cannot be deleted: it is part of its task's
// definition, and removing it would leave its siblings' depends_on
// pointing at nothing. Run history is left alone: a deleted task's past
// runs are exactly what someone asking "what happened last night" needs.
func (e *Engine) Delete(ref string) error {
	cfg, path, err := e.resolveRef(ref)
	if err != nil {
		return err
	}
	if path != "" {
		return fmt.Errorf("subtask %s cannot be deleted; delete its task %s", ref, cfg.Key())
	}
	key := cfg.Key()
	e.disarm(key)
	e.stopInflight(key)

	e.mu.Lock()
	delete(e.defs, key)
	defs := e.snapshotDefsLocked()
	e.mu.Unlock()
	return e.persist(defs)
}

// List returns every declared task with whatever is known about its
// most recent execution.
func (e *Engine) List() []workflow.Status {
	e.mu.RLock()
	defs := e.snapshotDefsLocked()
	live := make(map[string]*activeRun, len(e.inflight))
	for key, ar := range e.inflight {
		live[key] = ar
	}
	e.mu.RUnlock()

	out := make([]workflow.Status, 0, len(defs))
	for _, key := range workflow.Keys(defs) {
		st := workflow.Status{
			Config:      defs[key],
			StageStatus: map[string]runhistory.Status{},
			StageLogs:   map[string]string{},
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

// Run starts one run of the whole task unless one is already in flight
// — the cron trigger, which records a skip rather than truncating the
// run it found.
func (e *Engine) Run(ref, trigger string, wait bool, chain ...string) (workflow.Run, error) {
	cfg, err := e.resolve(ref)
	if err != nil {
		return workflow.Run{}, err
	}
	return e.start(cfg, trigger, wait, chain, nil)
}

// Close stops the scheduler and the file watchers, then cancels every run
// in flight and waits (bounded by closeGrace) for each to journal. A run
// the shutdown ended is recorded as cancelled, with every subtask that
// finished before it; without the wait, the subtasks that had finished
// would sit in the journal with no summary claiming their run.
func (e *Engine) Close() {
	e.scheduler.Stop()
	e.watchMu.Lock()
	for key, ws := range e.watchers {
		closeAll(ws)
		delete(e.watchers, key)
	}
	e.watchMu.Unlock()

	e.mu.RLock()
	runs := make([]*activeRun, 0, len(e.inflight))
	for _, ar := range e.inflight {
		runs = append(runs, ar)
	}
	e.mu.RUnlock()

	deadline := time.After(closeGrace)
	for _, ar := range runs {
		ar.cancel()
	}
	for _, ar := range runs {
		select {
		case <-ar.done:
		case <-deadline:
			return
		}
	}
}

// claim takes the single-flight slot for a task, or reports why it
// could not.
func (e *Engine) claim(ctx context.Context, cfg workflow.Config, trigger string, inherited []string) (*activeRun, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	key := cfg.Key()
	if existing, running := e.inflight[key]; running {
		return nil, fmt.Errorf("%w: %s (run %s)", ErrRunInProgress, key, existing.runID())
	}
	if len(e.inflight) >= MaxConcurrentRuns {
		return nil, fmt.Errorf("%w: %d already running", ErrTooManyRuns, len(e.inflight))
	}

	ar := newActiveRun(ctx, cfg, trigger, inherited)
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
		return fmt.Errorf("marshal task dump: %w", err)
	}
	if err := os.MkdirAll(workflow.Dir(e.homeDir), 0o755); err != nil {
		return fmt.Errorf("create task directory: %w", err)
	}
	if err := process.WritePrivateFile(workflow.DumpPath(e.homeDir), data); err != nil {
		return fmt.Errorf("write task dump: %w", err)
	}
	return nil
}

// recordSubtask appends one subtask's line the moment it finishes.
// Best-effort, like every other journal write in pm2: the subtask
// already ran, and failing now would misreport what occurred.
func (e *Engine) recordSubtask(run workflow.Run, st workflow.StageRun) {
	if e.history == nil {
		return
	}
	if err := e.history.AppendSubtask(run.ID, run.Key(), run.StartedAt, st.Record()); err != nil {
		e.persistFailed()
		slog.Error("subtask history append failed", "task", run.Key(), "run_id", run.ID, "subtask", st.Name, "err", err)
	}
}

// recordRun appends the lines of every subtask not yet journaled — the
// ones that never started and the ones carried over — then the run's
// summary.
func (e *Engine) recordRun(run workflow.Run, written map[int]bool) {
	if e.history == nil {
		return
	}
	for _, st := range run.Stages {
		if !written[st.Index] {
			e.recordSubtask(run, st)
		}
	}
	if err := e.history.AppendWorkflow(run.Record()); err != nil {
		e.persistFailed()
		slog.Error("run history append failed", "task", run.Key(), "run_id", run.ID, "err", err)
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

// Definition returns the registered definition of key.
func (e *Engine) Definition(key string) (workflow.Config, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	cfg, ok := e.defs[key]
	return cfg, ok
}
