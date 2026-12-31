package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bizshuk/gosdk/v2/notify"
	"github.com/bizshuk/pm2/cron"
	"github.com/bizshuk/pm2/daemon/executor"
	"github.com/bizshuk/pm2/daemon/logstream"
	"github.com/bizshuk/pm2/daemon/remote"
	"github.com/bizshuk/pm2/daemon/wfengine"
	"github.com/bizshuk/pm2/hook"
	"github.com/bizshuk/pm2/model"
	"github.com/bizshuk/pm2/process"
	"github.com/bizshuk/pm2/runhistory"
	"github.com/bizshuk/pm2/workflow"
	"github.com/fsnotify/fsnotify"
)

// exitDrainTimeout bounds how long a shutdown waits for in-flight exit
// bookkeeping. It is generous next to a single append to an open file
// and short next to any human waiting for `pm2 daemon kill` to return.
const exitDrainTimeout = 2 * time.Second

// errProcessNotFound is returned by RPC handlers when the target
// resolves to zero managed processes (wrong name, unknown
// namespace, unknown ID, or "all" with an empty registry). Wrapped
// with the target name by processNotFoundError so the user sees
// what they typed.
var errProcessNotFound = errors.New("process or namespace not found")

func processNotFoundError(name string) error {
	return fmt.Errorf("%w: %s", errProcessNotFound, name)
}

// ManagedProcess pairs runtime state with the OS process handle.
type ManagedProcess struct {
	Info     process.ProcessInfo
	Cmd      *exec.Cmd
	done     chan struct{}
	stopping bool // true when deliberately stopped, suppresses auto-restart
	paused   bool // true when suspended via CmdPause; resume re-registers cron
	Watcher  *fsnotify.Watcher

	// runID and trigger are stamped at launch, under the same write
	// lock that installs the entry, and read back when the process
	// exits. onProcessExit has no other way to know why this run
	// started, and the answer belongs in the run journal.
	//
	// Deliberately not part of model.AppStartReq: the trigger is
	// daemon-internal knowledge, and a CLI must not be able to claim
	// its start was a cron fire.
	runID   string
	trigger string
}

// ProcessManager owns the core process coordination and control logic:
// process registry, lifecycle management, scheduler management, and
// persistence. It implements network.Manager so the network layer can
// dispatch RPC commands directly without knowing about Server.
type ProcessManager struct {
	reg       *ProcessRegistry
	executor  *executor.Executor
	environ   func() []string // see SetEnviron
	logs      *logstream.Hub
	nextID    int
	homeDir   string
	scheduler *cron.Scheduler
	history   *runhistory.Store
	workflows *wfengine.Engine

	// hooks is the single event exit: every lifecycle fact is emitted
	// here, and metrics, alerts, and user commands are handlers on it.
	hooks *hook.Bus

	// telemetry records RPCs and silent persistence failures. Nil-safe.
	telemetry Telemetry
	// shutdownTelemetry flushes the last metric export at shutdown.
	shutdownTelemetry func()

	// webStatus is set by Server once it knows where — or whether — the
	// HTTP dashboard bound. Nil when no Server owns this manager, which
	// is the shape every daemon unit test uses.
	webStatus    *webState
	remoteStatus *remoteState
	remoteHub    *remote.Hub
	notifier     notify.Notifier
	startedAt    time.Time
	RestartDelay time.Duration

	// stopAutoSave joins the hourly dump goroutine. KillAll calls it
	// because `pm2 daemon kill` exits with os.Exit, which skips the
	// defer Listen registered. Nil in unit tests that never called
	// Listen. Safe to call more than once.
	stopAutoSave func()

	// suppressAutoSave disables the per-change autoSave hook while
	// Resurrect is replaying dump.json. Writing the dump back while
	// reading from it would let a single failed launch erase that
	// app's saved config.
	suppressAutoSave atomic.Bool

	// exits counts the watcher goroutines that have not yet finished
	// their exit bookkeeping. executor.Watch closes `done` *before* it
	// calls onExit, so stopProcess returns while onProcessExit is still
	// writing the run journal — everything downstream of a stop
	// (shutdown, a test's temp directory) would otherwise race a write
	// it cannot see. WaitForExits is the join.
	exits sync.WaitGroup

	// taskLocks serializes lifecycle operations (start/stop/restart/
	// pause/resume/delete/cron-fire/auto-restart) per task key so two
	// overlapping calls cannot spawn duplicate children or overwrite a
	// live process handle before it is stopped. Lock order:
	// taskLock -> pm.reg lock. taskMu only guards map access.
	taskMu    sync.Mutex
	taskLocks map[string]*sync.Mutex
}

// NewProcessManager returns an initialized ProcessManager ready to
// manage processes. It does not bind any network listener — that is
// the caller's responsibility (typically via Server.Listen).
func NewProcessManager(homeDir string) *ProcessManager {
	history := runhistory.NewStore(homeDir)
	logs := logstream.NewHub()
	exec := executor.NewExecutor(homeDir)
	exec.SetLogPublisher(logPublisherAdapter{hub: logs})
	pm := &ProcessManager{
		reg:          NewProcessRegistry(),
		homeDir:      homeDir,
		executor:     exec,
		environ:      os.Environ,
		logs:         logs,
		scheduler:    cron.New(),
		history:      history,
		remoteHub:    remote.NewHub(homeDir),
		startedAt:    time.Now(),
		RestartDelay: 30 * time.Second,
		hooks:        hook.NewBus(hookHost()),
	}
	// The engine asks the registry whether a key is taken through
	// TaskKeys, so it is constructed with pm rather than holding a
	// registry reference of its own.
	pm.workflows = wfengine.New(homeDir, pm, history)
	pm.workflows.SetOnStageFailure(pm.notifyStageFailure)
	pm.workflows.SetHooks(pm.hooks)
	return pm
}

// SetEnviron replaces the source of the environment that script tasks,
// subtasks, and hook commands inherit (the daemon's own by default). It
// is asked at each launch and its answer is never stored on a task, so
// credentials in it reach neither dump file nor an RPC response. Call it
// before anything launches.
func (pm *ProcessManager) SetEnviron(environ func() []string) {
	pm.environ = environ
	pm.executor.SetEnviron(environ)
	pm.workflows.SetEnviron(environ)
}

type logPublisherAdapter struct {
	hub *logstream.Hub
}

func (a logPublisherAdapter) Publish(namespace, name, stream string, data []byte) {
	a.hub.Publish(namespace, name, logstream.Stream(stream), data)
}

// Lock / Unlock / RLock / RUnlock are escape-hatch delegates to the
// ProcessRegistry's internal RWMutex. They exist so that legacy
// call-sites (and a few internal hot paths) that need to hold the
// registry's lock across more than one operation can do so without
// re-implementing locking. They are NOT a substitute for the high-level
// methods on ProcessRegistry — always prefer Get/Add/UpdateInfo for
// one-shot operations.
//
// IMPORTANT: do not call any ProcessRegistry method while holding these
// locks; sync.RWMutex does not support recursive Lock and recursive
// RLock only works in the no-pending-writer case.
func (pm *ProcessManager) Lock()    { pm.reg.Lock() }
func (pm *ProcessManager) Unlock()  { pm.reg.Unlock() }
func (pm *ProcessManager) RLock()   { pm.reg.RLock() }
func (pm *ProcessManager) RUnlock() { pm.reg.RUnlock() }

// ---------------------------------------------------------------------------
// network.Manager interface implementation
// ---------------------------------------------------------------------------

// lockTask returns an unlock function for the per-task lifecycle mutex
// associated with key. Must NOT be called while holding pm.reg's lock.
func (pm *ProcessManager) lockTask(key string) func() {
	pm.taskMu.Lock()
	if pm.taskLocks == nil {
		pm.taskLocks = make(map[string]*sync.Mutex)
	}
	mu := pm.taskLocks[key]
	if mu == nil {
		mu = &sync.Mutex{}
		pm.taskLocks[key] = mu
	}
	pm.taskMu.Unlock()

	mu.Lock()
	return mu.Unlock
}

// StartApp handles the RPC `start` command. It resolves the namespace,
// expands instances to N names, stops any pre-existing process that
// shares (namespace, name, configFile), and launches each one.
//
// Satisfies network.Manager (CmdStart).
func (pm *ProcessManager) StartApp(req *model.AppStartReq) ([]process.ProcessInfo, error) {
	var infos []process.ProcessInfo
	// Persist whatever was registered, including on the partial-failure
	// path: an app that launched before a later instance failed is in the
	// registry and must survive a daemon restart.
	defer func() {
		if len(infos) > 0 {
			pm.autoSave("start")
		}
		for _, info := range infos {
			pm.emit(scriptEvent(hook.PhaseRegistered, info))
		}
	}()
	instances := req.Instances
	if instances <= 0 {
		instances = process.DefaultInstances
	}

	ns := req.Namespace
	if ns == "" {
		ns = process.DefaultNamespace
	}

	// Keys are unique across both kinds of task, so a full name always
	// addresses one thing.
	if pm.workflows.HasKey(ns + ":" + req.Name) {
		return nil, fmt.Errorf("task %s:%s is a task with subtasks; delete it first or use a different name", ns, req.Name)
	}

	for i := 0; i < instances; i++ {
		name := req.Name
		if instances > 1 {
			name = fmt.Sprintf("%s-%d", req.Name, i)
		}

		key := cronKey(ns, name)
		unlock := pm.lockTask(key)
		existing, _, ok := pm.reg.LookupExistingForLaunch(ns, name, req.ConfigFile)
		if ok {
			if existing.Info.Script != req.Script {
				unlock()
				return infos, fmt.Errorf(
					"process %q already exists with script %q; use 'pm2 task delete %q' first or use a different name",
					name, existing.Info.Script, name,
				)
			}
			_ = pm.stopProcess(existing)
		}

		info, err := pm.launchProcessWithLocked(name, req, runhistory.TriggerManual)
		unlock()
		if err != nil {
			return infos, fmt.Errorf("launch %s: %w", name, err)
		}
		infos = append(infos, info)
	}
	return infos, nil
}

// StopByName stops every task the target names (see splitTarget): a
// script task's process, or a task with subtasks' run in flight — on a
// subtask, the run that subtask belongs to.
//
// Satisfies network.Manager (CmdStop).
func (pm *ProcessManager) StopByName(name string) error {
	refs, targets, err := pm.splitTarget(name)
	if err != nil {
		return err
	}
	for _, ref := range refs {
		if err := pm.workflows.Stop(ref); err != nil {
			return err
		}
	}
	if len(targets) > 0 {
		for _, mp := range targets {
			key := cronKey(mp.Info.Namespace, mp.Info.Name)
			unlock := pm.lockTask(key)
			if current, ok := pm.reg.Get(key); ok {
				_ = pm.stopProcess(current)
			}
			unlock()
		}
		pm.autoSave("stop")
	}
	return nil
}

// RestartByName is RestartTask without waiting and without an ancestry.
func (pm *ProcessManager) RestartByName(name string) error {
	_, err := pm.RestartTask(name, false, nil)
	return err
}

// RestartTask restarts every task the target names: a script task stops
// and re-launches; a task with subtasks, or one of its subtasks, starts
// a new run (see wfengine.Engine.Restart). With exactly one task with
// subtasks addressed, that run is returned — and with wait, once it has
// finished. chain is the ancestry a subtask process sent, which refuses
// a restart looping back into its own run.
//
// This is the RPC entry point, so it persists the registry afterwards.
// The internal restart paths (cron_restart firing, a file-watch trigger)
// call restartTargets directly: they are not user operations and they
// change no persisted field, so saving on every fire would rewrite
// dump.json with identical bytes once a minute.
//
// Satisfies network.Manager (CmdRestart).
func (pm *ProcessManager) RestartTask(name string, wait bool, chain []string) (*workflow.Run, error) {
	refs, targets, err := pm.splitTarget(name)
	if err != nil {
		return nil, err
	}
	var single *workflow.Run
	for _, ref := range refs {
		run, err := pm.workflows.Restart(ref, wait && len(refs) == 1, chain...)
		if err != nil {
			return nil, err
		}
		if len(refs) == 1 {
			single = &run
		}
	}
	if len(targets) > 0 {
		pm.restartProcesses(targets, runhistory.TriggerRestart)
		pm.autoSave("restart")
	}
	return single, nil
}

// restartTargets is the internal restart body for script tasks. trigger
// records why the relaunch happened so the run journal can tell a
// user-requested restart from a file-watch trigger from a cron reboot.
func (pm *ProcessManager) restartTargets(name, trigger string) error {
	targets := pm.findProcesses(name)
	if len(targets) == 0 {
		return processNotFoundError(name)
	}
	pm.restartProcesses(targets, trigger)
	return nil
}

func (pm *ProcessManager) restartProcesses(targets []*ManagedProcess, trigger string) {
	for _, mp := range targets {
		key := cronKey(mp.Info.Namespace, mp.Info.Name)
		unlock := pm.lockTask(key)
		var (
			appCfg process.AppConfig
			pname  string
		)
		if !pm.reg.UpdateInfo(key, func(current *ManagedProcess) {
			mp = current
			appCfg = current.Info.AppConfig
			pname = current.Info.Name
		}) {
			unlock()
			continue
		}
		req := &model.AppStartReq{
			AppConfig:     appCfg,
			CronTriggered: true,
		}
		_ = pm.stopProcess(mp)
		_, _ = pm.launchProcessWithLocked(pname, req, trigger)
		unlock()
	}
}

// PauseByName suspends every task the target names. A paused script
// task has its cron schedule removed (it will not fire) and any running
// instance is stopped; its status becomes StatusPaused so callers can
// distinguish a deliberately-suspended cron task from one merely idle
// between fires. A task with subtasks is paused by the engine; a paused
// subtask stays pending.
//
// Satisfies network.Manager (CmdPause).
func (pm *ProcessManager) PauseByName(name string) error {
	refs, targets, err := pm.splitTarget(name)
	if err != nil {
		return err
	}
	for _, ref := range refs {
		if err := pm.workflows.Pause(ref); err != nil {
			return err
		}
		pm.emitOperator(hook.PhasePaused, ref)
	}
	if len(targets) == 0 {
		return nil
	}
	for _, mp := range targets {
		key := cronKey(mp.Info.Namespace, mp.Info.Name)
		unlock := pm.lockTask(key)
		if current, ok := pm.reg.Get(key); ok {
			_ = pm.stopProcess(current)
			pm.reg.UpdateInfo(key, func(mp *ManagedProcess) {
				mp.paused = true
				mp.Info.Status = process.StatusPaused
			})
			pm.emitOperator(hook.PhasePaused, key)
		}
		unlock()
	}
	pm.autoSave("pause")
	return nil
}

// ResumeByName reverses PauseByName for every task the target names. A
// script task re-launches through launchProcess, which re-registers the
// cron schedule and returns a cron task to its idle StatusStopped state
// (or a regular process to StatusOnline). Resuming a task that was not
// paused is a no-op that still succeeds, keeping the command idempotent.
//
// Satisfies network.Manager (CmdResume).
func (pm *ProcessManager) ResumeByName(name string) error {
	refs, targets, err := pm.splitTarget(name)
	if err != nil {
		return err
	}
	for _, ref := range refs {
		if err := pm.workflows.Resume(ref); err != nil {
			return err
		}
		pm.emitOperator(hook.PhaseResumed, ref)
	}
	if len(targets) == 0 {
		return nil
	}
	for _, mp := range targets {
		key := cronKey(mp.Info.Namespace, mp.Info.Name)
		unlock := pm.lockTask(key)
		var (
			paused bool
			appCfg process.AppConfig
		)
		pm.reg.UpdateInfo(key, func(current *ManagedProcess) {
			paused = current.paused
			appCfg = current.Info.AppConfig
		})
		if !paused {
			unlock()
			continue
		}
		req := &model.AppStartReq{AppConfig: appCfg}
		if _, err := pm.launchProcessWithLocked(appCfg.Name, req, runhistory.TriggerResurrect); err != nil {
			unlock()
			return fmt.Errorf("resume %s: %w", appCfg.Name, err)
		}
		unlock()
		pm.emitOperator(hook.PhaseResumed, key)
	}
	pm.autoSave("resume")
	return nil
}

// DeleteByName removes every task the target names. A script task's
// process is stopped first; a task with subtasks has its run in flight
// stopped first. A subtask cannot be deleted — the engine refuses it.
//
// Satisfies network.Manager (CmdDelete).
func (pm *ProcessManager) DeleteByName(name string) error {
	refs, targets, err := pm.splitTarget(name)
	if err != nil {
		return err
	}
	for _, ref := range refs {
		if err := pm.workflows.Delete(ref); err != nil {
			return err
		}
		pm.emitOperator(hook.PhaseDeleted, ref)
	}
	if len(targets) == 0 {
		return nil
	}
	for _, mp := range targets {
		key := cronKey(mp.Info.Namespace, mp.Info.Name)
		unlock := pm.lockTask(key)
		if current, ok := pm.reg.Get(key); ok {
			_ = pm.stopProcess(current)
			pm.reg.Remove(key)
			pm.emitOperator(hook.PhaseDeleted, key)
		}
		unlock()
	}
	pm.autoSave("delete")
	return nil
}

// ListAll returns a snapshot of every managed process's ProcessInfo.
//
// Satisfies network.Manager (CmdList).
func (pm *ProcessManager) ListAll() []process.ProcessInfo {
	return pm.reg.Snapshot()
}

// Save serialises the in-memory process map to <homeDir>/dump.json.
//
// Satisfies network.Manager (CmdSave).
func (pm *ProcessManager) Save() error {
	entries := pm.reg.SnapshotAppConfigs()

	dumpPath := filepath.Join(pm.homeDir, "dump.json")
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	return process.WritePrivateFile(dumpPath, data)
}

// Resurrect reads <homeDir>/dump.json and starts every saved process.
// A per-entry failure is logged but does not abort the rest.
//
// Satisfies network.Manager (CmdResurrect).
func (pm *ProcessManager) Resurrect() error {
	dumpPath := filepath.Join(pm.homeDir, "dump.json")
	data, err := os.ReadFile(dumpPath)
	if err != nil {
		return fmt.Errorf("no dump found (run pm2 save first): %w", err)
	}
	var entries []process.AppConfig
	if err := json.Unmarshal(data, &entries); err != nil {
		return fmt.Errorf("dump.json format incompatible (unified-config refactor — please run `pm2 delete all` then re-add your apps, or restore from a pre-refactor backup): %w", err)
	}
	// Replaying the dump is not a membership change the user made, and a
	// launch failure mid-replay must not rewrite the file being replayed.
	pm.suppressAutoSave.Store(true)
	defer pm.suppressAutoSave.Store(false)
	for i := range entries {
		entries[i].Normalize("")
		req := &model.AppStartReq{AppConfig: entries[i]}
		req.Paused = entries[i].Paused
		if _, err := pm.StartApp(req); err != nil {
			slog.Info("resurrect error", "name", entries[i].Name, "err", err)
		}
	}
	return nil
}

// KillAll gracefully stops every managed process. Used by the kill command
// before the daemon exits.
//
// Satisfies network.Manager (CmdKill).
func (pm *ProcessManager) KillAll() {
	if pm.stopAutoSave != nil {
		pm.stopAutoSave()
	}
	if pm.remoteHub != nil {
		pm.remoteHub.Close()
	}
	for _, mp := range pm.findProcesses("all") {
		_ = pm.stopProcess(mp)
	}
	// Cancels every run of a task with subtasks and waits for each to
	// journal as cancelled, for the same reason as the wait below.
	pm.workflows.Close()
	defer pm.closeHooks()
	// The runs this kill just ended are finished runs, and the journal
	// records what finished. Returning before their records land would
	// lose them to the os.Exit the dispatcher schedules ~150 ms later —
	// a run the daemon itself ended, missing from the history of the
	// shutdown that ended it. The bound is what makes it safe: a wedged
	// watcher delays shutdown, it does not prevent it.
	pm.WaitForExits(exitDrainTimeout)
}

// WaitForExits blocks until every in-flight exit handler has finished
// its bookkeeping, or until timeout. It reports whether the wait
// drained; a false means bookkeeping is still running and whatever the
// caller was about to do — exit, delete a directory — will race it.
func (pm *ProcessManager) WaitForExits(timeout time.Duration) bool {
	drained := make(chan struct{})
	go func() {
		pm.exits.Wait()
		close(drained)
	}()
	select {
	case <-drained:
		return true
	case <-time.After(timeout):
		return false
	}
}

// Ping is the CmdPing handler.
//
// Satisfies network.Manager (CmdPing).
func (pm *ProcessManager) Ping() {
	// No-op for now — the dispatcher returns OK without inspecting any
	// state. Override behavior here if a richer health check is added.
}

// Status returns a snapshot of the daemon's identity + light runtime
// counters.
//
// Satisfies network.Manager (CmdStatus).
func (pm *ProcessManager) Status() process.DaemonInfo {
	info := process.DaemonInfo{
		PID:          os.Getpid(),
		Hostname:     localHostname(),
		StartedAt:    pm.startedAt,
		Version:      model.PM2Version,
		HomeDir:      pm.homeDir,
		ProcessCount: pm.reg.Len(),
	}
	// A web bind failure degrades the daemon rather than failing it, so
	// status is where that refusal becomes visible to a human.
	if pm.webStatus != nil {
		info.WebAddr, info.WebError = pm.webStatus.read()
	}
	if pm.remoteStatus != nil {
		info.RemoteAddr, info.RemoteError = pm.remoteStatus.read()
	}
	return info
}

// ---------------------------------------------------------------------------
// Internal helpers
// ---------------------------------------------------------------------------

// findProcesses resolves a target string to one or more managed processes.
func (pm *ProcessManager) findProcesses(target string) []*ManagedProcess {
	return pm.reg.FindByTarget(target)
}

// ---------------------------------------------------------------------------
// Metrics
// ---------------------------------------------------------------------------

// StartMetricsCollector spawns a goroutine that runs the executor's
// MetricsCollector refresh loop on a 2-second ticker.
func (pm *ProcessManager) StartMetricsCollector() {
	collector := executor.NewMetricsCollector(pm.reg, executor.MetricsWorkers)
	go collector.Run(context.Background())
}

// refreshMetrics is the test-compatible shim around MetricsCollector.
func (pm *ProcessManager) refreshMetrics() {
	executor.NewMetricsCollector(pm.reg, executor.MetricsWorkers).Refresh()
}
