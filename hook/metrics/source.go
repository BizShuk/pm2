package metrics

// TaskState is one task as the registry sees it at export time.
type TaskState struct {
	Task   string // full key, Namespace:name
	Kind   string // hook.KindScript | hook.KindSubtasks
	Status string // registry status: online, stopped, errored, paused, ...
	// Running is the number of runs in flight: a live child for a script
	// task, an active run for a task with subtasks.
	Running int
	// Scheduled reports a cron schedule; only scheduled tasks and tasks
	// with subtasks report task_* gauges.
	Scheduled bool
	// CPURatio (0..1 per core) and MemoryBytes are the task's own
	// process, sampled by the daemon's metrics collector. Zero for a
	// task with subtasks.
	CPURatio    float64
	MemoryBytes uint64
}

// Snapshot is everything the gauges need, read once per export.
type Snapshot struct {
	Tasks []TaskState
	// CronSchedules counts armed schedules by kind.
	CronSchedules map[string]int
}

// Source is implemented by the daemon.
type Source interface {
	MetricsSnapshot() Snapshot
}
