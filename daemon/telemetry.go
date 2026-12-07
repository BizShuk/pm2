package daemon

import (
	"time"

	"github.com/bizshuk/pm2/hook"
	"github.com/bizshuk/pm2/hook/metrics"
	"github.com/bizshuk/pm2/hook/shell"
	"github.com/bizshuk/pm2/process"
)

// Telemetry records the two daemon facts that are not lifecycle events:
// an RPC served, and a best-effort write that failed without anyone
// being told. hook/metrics implements it; nil means nobody listens.
type Telemetry interface {
	RPC(command string, ok bool, d time.Duration)
	PersistFailure(target string)
}

// Persist targets: the two writes whose failure is only ever logged.
const (
	persistDump    = "dump"
	persistJournal = "journal"
)

// SetTelemetry installs the recorder. Call it before Listen.
func (pm *ProcessManager) SetTelemetry(t Telemetry) {
	pm.telemetry = t
	pm.workflows.SetOnPersistFailure(pm.persistFailed)
}

func (pm *ProcessManager) persistFailed(target string) {
	if pm.telemetry != nil {
		pm.telemetry.PersistFailure(target)
	}
}

// ObserveRPC satisfies network's optional RPC observer.
func (pm *ProcessManager) ObserveRPC(command string, ok bool, d time.Duration) {
	if pm.telemetry != nil {
		pm.telemetry.RPC(command, ok, d)
	}
}

// MetricsSnapshot satisfies metrics.Source: the registry and the engine
// as they are right now.
func (pm *ProcessManager) MetricsSnapshot() metrics.Snapshot {
	procs := pm.reg.Snapshot()
	wfs := pm.workflows.List()
	snap := metrics.Snapshot{
		Tasks: make([]metrics.TaskState, 0, len(procs)+len(wfs)),
		CronSchedules: map[string]int{
			hook.KindScript:   pm.scheduler.EntryCount(),
			hook.KindSubtasks: pm.workflows.ScheduleCount(),
		},
	}
	for _, p := range procs {
		ns := p.Namespace
		if ns == "" {
			ns = process.DefaultNamespace
		}
		running := 0
		if p.PID != 0 {
			running = 1
		}
		snap.Tasks = append(snap.Tasks, metrics.TaskState{
			Task:        cronKey(ns, p.Name),
			Kind:        hook.KindScript,
			Status:      string(p.Status),
			Running:     running,
			Scheduled:   p.Cron != "",
			CPURatio:    p.CPU / 100,
			MemoryBytes: p.Memory,
		})
	}
	for _, w := range wfs {
		status, running := "idle", 0
		switch {
		case w.Paused:
			status = "paused"
		case w.Running:
			status, running = "running", 1
		}
		snap.Tasks = append(snap.Tasks, metrics.TaskState{
			Task: w.Key(), Kind: hook.KindSubtasks, Status: status,
			Running: running, Scheduled: w.Cron != "",
		})
	}
	return snap
}

// HookTarget satisfies shell.Lookup: the commands a task declared for
// phase, with the cwd and environment its own runs get.
func (pm *ProcessManager) HookTarget(task string, phase hook.Phase) (shell.Target, bool) {
	var target shell.Target
	if info, ok := pm.reg.SnapshotOne(task); ok {
		target = shell.Target{Commands: info.Hooks[phase], CWD: info.CWD, Env: info.Env}
	} else if cfg, ok := pm.workflows.Definition(task); ok {
		target = shell.Target{Commands: cfg.Hooks[phase], CWD: cfg.CWD, Env: cfg.Env}
	}
	if len(target.Commands) == 0 {
		return shell.Target{}, false
	}
	target.BaseEnv = pm.environ()
	return target, true
}
