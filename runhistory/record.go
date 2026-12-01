package runhistory

import "time"

// Event names what produced a task journal line.
type Event string

const (
	// EventRun is a task run that finished — the ordinary case, and the
	// only one that carries an exit code.
	EventRun Event = "run"
	// EventCronSkip is a cron fire dropped because the previous run of
	// the same task had not finished.
	EventCronSkip Event = "cron_skip"
	// EventLaunchFail is a fire that never produced a child process.
	EventLaunchFail Event = "launch_fail"
)

// Status is the outcome of a run, shared by both journals.
type Status string

const (
	StatusSuccess   Status = "success"
	StatusFailed    Status = "failed"
	StatusSkipped   Status = "skipped"
	StatusCancelled Status = "cancelled"

	// StatusPending and StatusRunning only ever describe a subtask.
	// Pending is a subtask whose dependencies have not all finished —
	// including one that never will because a dependency failed or is
	// paused — and it is what a finished run records for every subtask
	// it never started. Running exists only in a live run; the journal
	// holds finished subtasks, so it never reaches disk.
	StatusPending Status = "pending"
	StatusRunning Status = "running"
)

// Trigger names why a run started. Task triggers are stamped by the
// daemon at launch time and are deliberately not part of the wire
// protocol: a CLI must not be able to claim its start was a cron fire.
const (
	TriggerManual      = "manual"
	TriggerCron        = "cron"
	TriggerCronRestart = "cron_restart"
	TriggerWatch       = "watch"
	TriggerAutoRestart = "autorestart"
	TriggerResurrect   = "resurrect"
	TriggerRestart     = "restart"
)

// TaskRecord is one line of <root>/tasks/runs/YYYY-MM-DD.jsonl.
//
// The JSON tags are an on-disk contract other tools read; do not rename
// or reorder them without a migration plan. Pinned by TestTaskRecordSchema.
type TaskRecord struct {
	TS    time.Time `json:"ts"`
	Kind  string    `json:"kind"` // always KindTask
	Event Event     `json:"event"`
	RunID string    `json:"run_id"`

	Namespace string `json:"ns"`
	Name      string `json:"name"`
	ID        int    `json:"id,omitempty"`
	Trigger   string `json:"trigger"`

	PID        int       `json:"pid,omitempty"`
	StartedAt  time.Time `json:"started_at,omitzero"`
	DurationMS int64     `json:"duration_ms,omitempty"`

	// ExitCode is a pointer because "unknown" and "exited 0" are
	// different facts. A launch failure has no exit code at all, and a
	// signalled process has no code of its own; writing either as 0
	// would report every killed job as a success.
	ExitCode *int   `json:"exit_code"`
	Signal   string `json:"signal,omitempty"`
	Restarts int    `json:"restarts,omitempty"`

	Status Status `json:"status"`
	Detail string `json:"detail,omitempty"`
}

// StageRecord is one script subtask of a run. Index is its position in
// the flattened subtask list, which is the order a record lists them in;
// Name is its full path ("test/unit").
type StageRecord struct {
	Index      int       `json:"index"`
	Name       string    `json:"name"`
	Status     Status    `json:"status"`
	ExitCode   *int      `json:"exit_code"`
	Signal     string    `json:"signal,omitempty"`
	StartedAt  time.Time `json:"started_at,omitzero"`
	DurationMS int64     `json:"duration_ms,omitempty"`
	Log        string    `json:"log,omitempty"` // basename under workflows/logs
	Error      string    `json:"error,omitempty"`

	// CarriedFrom is set on a restarted run's subtask that was not
	// executed because it had already succeeded: the run ID where it
	// actually ran, whose log holds its output.
	CarriedFrom string `json:"carried_from,omitempty"`
}

// WorkflowRecord is one finished run of a task with subtasks.
//
// On disk it is several lines of <root>/workflows/runs/YYYY-MM-DD.jsonl:
// one KindSubtask line per subtask, each appended as that subtask
// finishes (and, at the end, one for every subtask that never ran), then
// one KindWorkflow summary line with Stages empty. A query reassembles
// them, so every reader sees a WorkflowRecord with Stages filled. One
// line per subtask keeps each line far under maxRecordBytes however
// large the tree, and a subtask that finished before a crash is on disk
// even though its run never got a summary.
type WorkflowRecord struct {
	RunID string `json:"run_id"`
	Kind  string `json:"kind"` // always KindWorkflow

	Workflow  string `json:"workflow"` // "<namespace>:<name>"
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Trigger   string `json:"trigger"`

	BasedOn string `json:"based_on,omitempty"` // the run whose successful subtasks a restart carried over

	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
	DurationMS int64     `json:"duration_ms"`

	Status Status        `json:"status"`
	Stages []StageRecord `json:"stages,omitempty"`
	Error  string        `json:"error,omitempty"`

	// Log is the basename of the run's own log in the workflow log
	// directory; see RunLogName. Empty for a record that produced no run.
	Log string `json:"log,omitempty"`
}

// subtaskLine is the on-disk form of one StageRecord.
type subtaskLine struct {
	Kind     string `json:"kind"` // always KindSubtask
	RunID    string `json:"run_id"`
	Workflow string `json:"workflow"`
	StageRecord
}

const (
	KindTask     = "task"
	KindWorkflow = "workflow"
	KindSubtask  = "subtask"
)

// RecordTime and RecordID give the store a uniform way to date and
// identify a record without caring which journal it belongs to.
func (r TaskRecord) RecordTime() time.Time     { return r.TS }
func (r TaskRecord) RecordID() string          { return r.RunID }
func (r WorkflowRecord) RecordTime() time.Time { return r.StartedAt }
func (r WorkflowRecord) RecordID() string      { return r.RunID }

// ExitCodeOf is a convenience for building records from an int that is
// only meaningful when known.
func ExitCodeOf(code int, known bool) *int {
	if !known {
		return nil
	}
	c := code
	return &c
}
