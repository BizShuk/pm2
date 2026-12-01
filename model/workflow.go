package model

import (
	"github.com/bizshuk/pm2/runhistory"
	"github.com/bizshuk/pm2/workflow"
)

// WorkflowReq is the payload for every workflow command, mirroring how
// App carries the payload for CmdStart.
//
// Which fields matter depends on the command: Configs for register,
// Ref for run and delete, RunID for stop, Wait for run.
type WorkflowReq struct {
	Configs []workflow.Config `json:"configs,omitempty"`
	Ref     string            `json:"ref,omitempty"`
	RunID   string            `json:"run_id,omitempty"`
	Wait    bool              `json:"wait,omitempty"`

	// Stage selects the stage layer: restart, pause, and resume act on
	// this stage of Ref instead of on the whole workflow.
	Stage string `json:"stage,omitempty"`

	// Chain is the ancestry a stage process inherited through
	// workflow.ChainEnv, sent on every run-starting command so a stage
	// re-triggering a workflow it descends from is refused as a cycle.
	// Empty outside a stage. Unlike a trigger it cannot be abused: it
	// can only make the daemon refuse.
	Chain []string `json:"chain,omitempty"`

	// ApplyPaused makes register take each config's Paused as sent — the
	// optional policy of `pm2 apply --follow-optional` — instead of
	// keeping the paused state of a workflow already registered.
	ApplyPaused bool `json:"apply_paused,omitempty"`
}

// Trigger is always "manual" for a request that arrived over the socket.
//
// It is deliberately not a field: cron and webhook triggers originate
// inside the daemon, and letting a CLI name its own trigger would let it
// forge history. The web layer calls the manager directly and supplies
// its own.
func (r *WorkflowReq) Trigger() string { return runhistory.TriggerManual }

// RegisterResult is the CmdWorkflowRegister payload.
//
// Warnings are non-fatal findings the CLI prints: a stage referencing a
// workflow that is not registered yet, or a cron expression the
// scheduler rejected. A declared cycle is not among them — that fails
// the whole batch.
type RegisterResult struct {
	Registered []string `json:"registered"`
	// Paused lists the registered workflows that are paused after the
	// call: new optional ones, and existing ones that stay paused.
	Paused   []string `json:"paused,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
}
