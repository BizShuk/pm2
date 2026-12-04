package hook

import (
	"strings"
	"time"
)

// Scope values.
const (
	ScopeTask    = "task"
	ScopeSubtask = "subtask"
	ScopeDaemon  = "daemon"
)

// Kind values: the two kinds of task.
const (
	KindScript   = "script"
	KindSubtasks = "subtasks"
)

// Status values carried by PhaseEnd. They are the SRE status vocabulary
// plus cancelled, which a metric must not count as a run.
const (
	StatusSuccess   = "success"
	StatusFailure   = "failure"
	StatusTimeout   = "timeout"
	StatusSkipped   = "skipped"
	StatusCancelled = "cancelled"
)

// Reason values carried by PhaseFailed.
const (
	ReasonExit    = "exit"
	ReasonSignal  = "signal"
	ReasonTimeout = "timeout"
	ReasonLaunch  = "launch"
)

// Event is one lifecycle fact. It is also the JSON a shell hook reads on
// stdin, so its field names are a public contract.
type Event struct {
	Phase Phase  `json:"phase"`
	Scope string `json:"scope"`
	// Task is the full key: "Namespace:name", and for a subtask
	// "Namespace:name/sub/sub".
	Task    string `json:"task,omitempty"`
	Kind    string `json:"kind,omitempty"`
	RunID   string `json:"run_id,omitempty"`
	Trigger string `json:"trigger,omitempty"`
	Status  string `json:"status,omitempty"`
	Reason  string `json:"reason,omitempty"`
	// ExitCode is nil when unknown — a launch failure or a signal has no
	// code of its own, and writing 0 would report it as success.
	ExitCode *int    `json:"exit_code"`
	Signal   string  `json:"signal,omitempty"`
	Error    string  `json:"error,omitempty"`
	PID      int     `json:"pid,omitempty"`
	Duration float64 `json:"duration_seconds,omitempty"`
	Restarts int     `json:"restarts,omitempty"`
	// MaxRestarts accompanies PhaseRestarting / PhaseErrored.
	MaxRestarts int `json:"max_restarts,omitempty"`
	// Cron is the task's schedule, set on PhaseRegistered and on run
	// phases of a scheduled task; metrics derive the expected interval
	// from it.
	Cron string `json:"cron,omitempty"`
	// Count is a phase-specific quantity: tasks resurrected on
	// PhaseDaemonStart.
	Count int `json:"count,omitempty"`
	// Severity, Title and Message accompany PhaseAlert: what the task
	// itself said, as package alert normalized it.
	Severity string    `json:"severity,omitempty"`
	Title    string    `json:"title,omitempty"`
	Message  string    `json:"message,omitempty"`
	LogTail  []string  `json:"log_tail,omitempty"`
	Host     string    `json:"host"`
	Time     time.Time `json:"time"`
}

// TopTask returns the key of the top-level task an event belongs to: the
// task itself, or the task a subtask's full name starts with.
func (e Event) TopTask() string {
	if i := strings.IndexByte(e.Task, '/'); i >= 0 {
		return e.Task[:i]
	}
	return e.Task
}

// ExitCodeOf returns a pointer to code when known, nil otherwise.
func ExitCodeOf(code int, known bool) *int {
	if !known {
		return nil
	}
	c := code
	return &c
}
