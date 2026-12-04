// Package network encapsulates the daemon's Unix socket listener and
// per-connection RPC dispatch. The package depends only on the Manager
// interface (defined here) — the daemon package supplies the concrete
// implementation, so:
//   - network never imports daemon
//   - executor / registry never import network
//   - the import graph is strictly: network -> (Manager contract only)
//
// This is the import-cycle guard that lets the network layer be tested
// against a mock Manager and the Manager layer be tested without binding
// a Unix socket.
package network

import (
	"time"

	"github.com/bizshuk/pm2/alert"
	"github.com/bizshuk/pm2/model"
	"github.com/bizshuk/pm2/process"
	"github.com/bizshuk/pm2/runhistory"
	"github.com/bizshuk/pm2/workflow"
)

// Manager is the surface the RPC dispatcher needs from the daemon
// process. Defined as an interface so:
//  1. Tests in this package can plug in a mock Manager and exercise
//     handler.go without spinning up a real Server.
//  2. daemon.Server can satisfy it implicitly via its existing methods
//     (no wrapper struct needed).
//
// Every method here maps 1:1 to a model.Cmd* dispatcher case in the
// original Server.handleConn. The signatures mirror the original
// Server methods exactly so the implementation is a trivial passthrough.
//
// All methods are SAFE to call concurrently — the underlying
// ProcessRegistry holds the lock. ListAll returns a snapshot.
type Manager interface {
	// CmdStart
	StartApp(req *model.AppStartReq) ([]process.ProcessInfo, error)

	// The task verbs take any task target: a script task, a task with
	// subtasks, a subtask by full name ("ns:task/sub"), a namespace, or
	// "all" (every task of both kinds).

	// CmdStop
	StopByName(name string) error

	// CmdRestart — returns the new run when the target is exactly one
	// task with subtasks (or a subtask of one); with wait, once it has
	// finished. chain is the ancestry a subtask process sent.
	RestartTask(name string, wait bool, chain []string) (*workflow.Run, error)

	// CmdPause / CmdResume
	PauseByName(name string) error
	ResumeByName(name string) error

	// CmdDelete
	DeleteByName(name string) error

	// CmdList — returns a snapshot of every process's ProcessInfo
	ListAll() []process.ProcessInfo

	// CmdSave / CmdResurrect
	Save() error
	Resurrect() error

	// CmdKill — graceful stop of every managed process (does NOT exit
	// the daemon — handleConn's dispatcher schedules os.Exit separately).
	KillAll()

	// CmdPing — health check
	Ping()

	// CmdStatus — daemon identity + light runtime snapshot (PID,
	// started_at, version, home_dir, process_count)
	Status() process.DaemonInfo

	// CmdWorkflowRegister — upsert tasks with subtasks. Returns the
	// keys registered plus non-fatal warnings (a cron expression the
	// scheduler rejected). An invalid definition, or a key a script task
	// holds, is an error and rejects the batch. applyPaused takes each
	// config's Paused as sent instead of keeping the registered task's
	// (apply --follow-optional).
	RegisterWorkflows(cfgs []workflow.Config, applyPaused bool) ([]string, []string, error)

	// CmdWorkflowList — tasks with subtasks plus their latest outcome
	ListWorkflows() []workflow.Status
}

// LogStream is the streaming log subscription contract consumed by
// CmdLogSubscribe in Handle.
type LogStream interface {
	Chunks() <-chan model.LogChunk
	TakeDropped() uint64
	Close()
}

// RemoteCapable is an optional extension interface implemented by
// *daemon.ProcessManager. Keeping it separate from Manager lets existing
// network unit tests keep using minimal mock Managers.
type RemoteCapable interface {
	Forward(target string, req model.Request) (model.Response, error)
	ConnectRemote(req model.RemoteConnectReq) (model.RemoteHostInfo, error)
	DisconnectRemote(name string) error
	ListRemotes() []model.RemoteHostInfo
	RecentTasks(q model.HistoryQueryReq) ([]runhistory.TaskRecord, error)
	TaskLogs(req model.TaskLogsReq) ([]model.LogChunk, error)
	RecentWorkflows(q model.HistoryQueryReq) ([]runhistory.WorkflowRecord, error)
	WorkflowRunInfo(id string) (runhistory.WorkflowRecord, bool, error)
	WorkflowStageLog(req model.StageLogReq) (string, error)
	SubscribeLogs(target string, req model.LogSubscribeReq) (LogStream, error)
}

// Alerter is optional: a Manager that implements it accepts CmdAlert,
// an alert a running task raised about itself. Kept off Manager for the
// same reason RemoteCapable is.
type Alerter interface {
	RaiseAlert(a alert.Alert) error
}

// RPCObserver is optional: a Manager that implements it is told about
// every dispatched request, for metrics. Kept separate from Manager so a
// test double need not grow a method it does not care about.
type RPCObserver interface {
	ObserveRPC(command string, ok bool, d time.Duration)
}
