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

	// CmdStop
	StopByName(name string) error

	// CmdRestart
	RestartByName(name string) error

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

	// CmdWorkflowRegister — upsert workflow definitions. Returns the
	// keys registered plus non-fatal warnings (a stage referencing a
	// workflow not registered yet, a cron expression the scheduler
	// rejected). A declared cycle is an error and rejects the batch.
	RegisterWorkflows(cfgs []workflow.Config) ([]string, []string, error)

	// CmdWorkflowList — declared workflows plus their latest outcome
	ListWorkflows() []workflow.Status

	// CmdWorkflowRun — trigger one run. wait blocks until terminal.
	RunWorkflow(ref, trigger string, wait bool) (workflow.Run, error)

	// CmdWorkflowDelete — unregister and disarm. Does not cancel a run
	// in flight (that is CmdWorkflowStop) and does not touch history.
	DeleteWorkflow(ref string) error

	// CmdWorkflowStop — cancel one run in flight by ID
	StopWorkflowRun(runID string) error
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
