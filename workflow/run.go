package workflow

import (
	"strings"
	"time"

	"github.com/bizshuk/pm2/runhistory"
)

// StageRun is the in-memory state of one stage while a run is executing.
// Its durable counterpart is runhistory.StageRecord; the two are
// separate because a live stage has a PID and a record does not, and
// because runhistory must stay stdlib-only.
type StageRun struct {
	Index      int
	Name       string
	Kind       StageKind
	Ref        string
	Command    string
	Status     runhistory.Status
	ExitCode   int
	ExitKnown  bool
	Signal     string
	PID        int
	StartedAt  time.Time
	EndedAt    time.Time
	LogName    string
	ChildRunID string
	Error      string

	// CarriedFrom marks a stage a retry did not execute because it had
	// already succeeded in that run.
	CarriedFrom string
}

// Run is the in-memory state of one workflow execution.
type Run struct {
	ID          string
	Namespace   string
	Name        string
	Trigger     string
	ParentRunID string
	BasedOn     string
	Depth       int
	Params      map[string]string
	StartedAt   time.Time
	EndedAt     time.Time
	Status      runhistory.Status
	Error       string
	Stages      []StageRun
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
		stages = append(stages, runhistory.StageRecord{
			Name:       st.Name,
			Kind:       string(st.Kind),
			Ref:        st.Ref,
			Status:     st.Status,
			ExitCode:   runhistory.ExitCodeOf(st.ExitCode, st.ExitKnown),
			Signal:     st.Signal,
			StartedAt:  st.StartedAt,
			DurationMS: durationMS(st.StartedAt, st.EndedAt),
			Log:        st.LogName,
			ChildRunID: st.ChildRunID,
			Error:      st.Error,

			CarriedFrom: st.CarriedFrom,
		})
	}
	return runhistory.WorkflowRecord{
		RunID:       r.ID,
		Workflow:    r.Key(),
		Namespace:   r.Namespace,
		Name:        r.Name,
		Trigger:     r.Trigger,
		ParentRunID: r.ParentRunID,
		BasedOn:     r.BasedOn,
		Depth:       r.Depth,
		StartedAt:   r.StartedAt,
		FinishedAt:  r.EndedAt,
		DurationMS:  durationMS(r.StartedAt, r.EndedAt),
		Status:      r.Status,
		Params:      r.Params,
		Stages:      stages,
		Error:       r.Error,
		Log:         r.LogName,
	}
}

func durationMS(start, end time.Time) int64 {
	if start.IsZero() || end.IsZero() || end.Before(start) {
		return 0
	}
	return end.Sub(start).Milliseconds()
}

// Status is a declared workflow plus whatever is known about its most
// recent execution — the shape `pm2 workflow list` and the web UI
// both render.
type Status struct {
	Config
	// StageStatus is each stage's status in the run in flight, or else
	// in the most recent finished run — what the monitor draws beside
	// every stage.
	StageStatus map[string]runhistory.Status `json:"stage_status,omitempty"`
	Running     bool                         `json:"running"`
	RunID       string                       `json:"run_id,omitempty"`
	LastStatus  runhistory.Status            `json:"last_status,omitempty"`
	LastRunAt   time.Time                    `json:"last_run_at,omitzero"`
	// Restarts counts the automatic retries since the last run that was
	// not one — the workflow's ↺, bounded by MaxRestarts.
	Restarts int `json:"restarts"`

	// LogFile is the absolute path of RunID's run log, and StageLogs of
	// each stage's log in that run. Resolved by the daemon, as a task's
	// LogFile is, so a reader never re-derives a path. A stage absent
	// from StageLogs did not execute in that run: it never started, or a
	// retry carried its success over from an earlier one.
	LogFile   string            `json:"log_file,omitempty"`
	StageLogs map[string]string `json:"stage_logs,omitempty"`
}
