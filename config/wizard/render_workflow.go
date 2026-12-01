package wizard

import (
	"github.com/bizshuk/pm2/hook"
	"github.com/bizshuk/pm2/workflow"
)

// renderedStage and renderedWorkflow are the user-authored projection of
// a task with subtasks, mirroring renderedApp. Runtime-stamped fields —
// ConfigFile, Version, Paused, and BaseEnv, the CLI's snapshot of the
// operator's shell environment — are absent by construction: the wizard
// writes a file people read and commit, not a dump.
type renderedStage struct {
	Name     string            `json:"name"`
	Script   string            `json:"script,omitempty"`
	Args     []string          `json:"args,omitempty"`
	Env      map[string]string `json:"env,omitempty"`
	CWD      string            `json:"cwd,omitempty"`
	Timeout  string            `json:"timeout,omitempty"`
	Subtasks []renderedStage   `json:"subtasks,omitempty"`

	// omitzero keeps an explicit `depends_on: []` (a root subtask) apart
	// from an absent key (depends on the previous sibling).
	DependsOn       []string `json:"depends_on,omitzero"`
	ContinueOnError []string `json:"continue_on_error,omitempty"`
}

type renderedWorkflow struct {
	Name      string            `json:"name"`
	Namespace string            `json:"namespace"`
	Cron      string            `json:"cron,omitempty"`
	Timeout   string            `json:"timeout,omitempty"`
	CWD       string            `json:"cwd,omitempty"`
	Watch     bool              `json:"watch,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	Optional  bool              `json:"optional,omitempty"`
	Hooks     hook.Commands     `json:"hooks,omitempty"`

	Subtasks []renderedStage `json:"subtasks"`
}

func workflowForRender(wf workflow.Config) renderedWorkflow {
	// Normalize with an empty base directory fills the namespace and the
	// subtask names without resolving any path, so a relative script
	// stays as the user typed it.
	wf.Normalize("")
	return renderedWorkflow{
		Name:      wf.Name,
		Namespace: wf.Namespace,
		Cron:      wf.Cron,
		Timeout:   wf.Timeout,
		CWD:       wf.CWD,
		Watch:     wf.Watch,
		Env:       wf.Env,
		Optional:  wf.Optional,
		Hooks:     wf.Hooks,

		Subtasks: stagesForRender(wf.Stages, wf.CWD),
	}
}

func stagesForRender(stages []workflow.Stage, taskCWD string) []renderedStage {
	out := make([]renderedStage, len(stages))
	for i, st := range stages {
		cwd := st.CWD
		// Normalize derives a subtask CWD from the task's, so writing it
		// back would turn a default into a pin that survives a later edit
		// of the task's own cwd.
		if cwd == taskCWD {
			cwd = ""
		}
		out[i] = renderedStage{
			Name:    st.Name,
			Script:  st.Script,
			Args:    st.Args,
			Env:     st.Env,
			CWD:     cwd,
			Timeout: st.Timeout,

			DependsOn:       st.DependsOn,
			ContinueOnError: st.ContinueOnError,
		}
		if len(st.Subtasks) > 0 {
			out[i].Subtasks = stagesForRender(st.Subtasks, taskCWD)
		}
	}
	return out
}
