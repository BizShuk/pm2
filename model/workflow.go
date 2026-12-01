package model

import "github.com/bizshuk/pm2/workflow"

// WorkflowReq carries what a task verb needs beyond its target.
//
// Configs and ApplyPaused are for CmdWorkflowRegister; Wait and Chain
// ride on CmdRestart.
type WorkflowReq struct {
	Configs []workflow.Config `json:"configs,omitempty"`

	// Wait makes restart of a task with subtasks block until the run
	// finishes, so the caller gets its outcome and exit status.
	Wait bool `json:"wait,omitempty"`

	// Chain is the ancestry a subtask process inherited through
	// workflow.ChainEnv, sent on restart so a subtask restarting a task
	// it descends from is refused as a cycle. Empty outside a subtask.
	// It can only make the daemon refuse, so it cannot be abused.
	Chain []string `json:"chain,omitempty"`

	// ApplyPaused makes register take each config's Paused as sent — the
	// optional policy of `pm2 apply --follow-optional` — instead of
	// keeping the paused state of a task already registered.
	ApplyPaused bool `json:"apply_paused,omitempty"`
}

// RegisterResult is the CmdWorkflowRegister payload.
//
// Warnings are non-fatal findings the CLI prints: a cron expression the
// scheduler rejected, or a watch with nothing to watch.
type RegisterResult struct {
	Registered []string `json:"registered"`
	// Paused lists the registered tasks that are paused after the
	// call: new optional ones, and existing ones that stay paused.
	Paused   []string `json:"paused,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
}
