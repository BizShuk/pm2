package workflow

import (
	"strings"
	"time"

	"github.com/bizshuk/pm2/runhistory"
)

// StageRun is the in-memory state of one script subtask while a run is
// executing. Name is its full path ("test/unit").
// Its durable counterpart is runhistory.StageRecord; the two are
// separate because a live stage has a PID and a record does not, and
// because runhistory must stay stdlib-only.
type StageRun struct {
	Index     int
	Name      string
	Command   string
	Status    runhistory.Status
	ExitCode  int
	ExitKnown bool
	Signal    string
	PID       int
	StartedAt time.Time
	EndedAt   time.Time
	LogName   string
	Error     string
	// TimedOut marks a failure caused by the subtask's own timeout.
	TimedOut bool

	// CarriedFrom marks a subtask a restart did not execute because it
	// had already succeeded in that run.
	CarriedFrom string
}

// Run is the in-memory state of one execution of a task with subtasks.
// Every subtask of the tree shares its ID.
type Run struct {
	ID        string
	Namespace string
	Name      string
	Trigger   string
	BasedOn   string
	StartedAt time.Time
	EndedAt   time.Time
	Status    runhistory.Status
	Error     string
	Stages    []StageRun
	// LogName is the basename of the run's own log; see
	// runhistory.RunLogName.
	LogName string
}

// Key is the workflow identity this run belongs to.
func (r Run) Key() string { return r.Namespace + ":" + r.Name }

// CurrentStage names the stages in flight, comma-separated in
// declaration order, or "" when none is. Independent stages run
// concurrently, so there may be more than one.
func (r Run) CurrentStage() string {
	var names []string
	for _, st := range r.Stages {
		if st.Status == runhistory.StatusRunning {
			names = append(names, st.Name)
		}
	}
	return strings.Join(names, ", ")
}

// Record projects a finished run into the durable form. It is the single
// conversion point between the runtime and on-disk shapes.
func (r Run) Record() runhistory.WorkflowRecord {
	stages := make([]runhistory.StageRecord, 0, len(r.Stages))
	for _, st := range r.Stages {
		stages = append(stages, st.Record())
	}
	return runhistory.WorkflowRecord{
		RunID:      r.ID,
		Workflow:   r.Key(),
		Namespace:  r.Namespace,
		Name:       r.Name,
		Trigger:    r.Trigger,
		BasedOn:    r.BasedOn,
		StartedAt:  r.StartedAt,
		FinishedAt: r.EndedAt,
		DurationMS: durationMS(r.StartedAt, r.EndedAt),
		Status:     r.Status,
		Stages:     stages,
		Error:      r.Error,
		Log:        r.LogName,
	}
}

// Record projects one subtask's state into its journal form.
func (st StageRun) Record() runhistory.StageRecord {
	return runhistory.StageRecord{
		Index:      st.Index,
		Name:       st.Name,
		Status:     st.Status,
		ExitCode:   runhistory.ExitCodeOf(st.ExitCode, st.ExitKnown),
		Signal:     st.Signal,
		StartedAt:  st.StartedAt,
		DurationMS: durationMS(st.StartedAt, st.EndedAt),
		Log:        st.LogName,
		Error:      st.Error,

		CarriedFrom: st.CarriedFrom,
	}
}

func durationMS(start, end time.Time) int64 {
	if start.IsZero() || end.IsZero() || end.Before(start) {
		return 0
	}
	return end.Sub(start).Milliseconds()
}

// Status is a declared task with subtasks plus whatever is known about
// its most recent execution — the shape the monitor and the web UI both
// render.
type Status struct {
	Config
	// StageStatus is each subtask's status, keyed by full name, in the
	// run in flight, or else in the most recent finished run — what the
	// monitor draws beside every subtask.
	StageStatus map[string]runhistory.Status `json:"stage_status,omitempty"`
	Running     bool                         `json:"running"`
	RunID       string                       `json:"run_id,omitempty"`
	LastStatus  runhistory.Status            `json:"last_status,omitempty"`
	LastRunAt   time.Time                    `json:"last_run_at,omitzero"`

	// LogFile is the absolute path of RunID's run log, and StageLogs of
	// each subtask's log in that run. Resolved by the daemon, as a task's
	// LogFile is, so a reader never re-derives a path. A subtask absent
	// from StageLogs did not execute in that run: it never started, or a
	// restart carried its success over from an earlier one.
	LogFile   string            `json:"log_file,omitempty"`
	StageLogs map[string]string `json:"stage_logs,omitempty"`
}

// Subtasks is the flattened subtask list the monitor walks: every script
// subtask at any depth, named by its full path, in run order.
func (s Status) Subtasks() []Stage { return s.Config.Flatten().Stages }
