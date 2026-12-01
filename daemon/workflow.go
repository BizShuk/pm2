package daemon

import (
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"

	"github.com/bizshuk/pm2/process"
	"github.com/bizshuk/pm2/workflow"
)

// This file is the daemon's half of the workflow feature: five thin
// Manager methods plus the one thing the engine needs back from the
// registry. Everything else lives in daemon/wfengine, which never
// imports this package.

// RegisterWorkflows upserts workflow definitions.
//
// Satisfies network.Manager (CmdWorkflowRegister).
func (pm *ProcessManager) RegisterWorkflows(cfgs []workflow.Config, applyPaused bool) ([]string, []string, error) {
	// Version is probed exactly as StartApp probes a task's, from CWD
	// in place of the script's directory.
	for i := range cfgs {
		if cfgs[i].Version == "" && cfgs[i].CWD != "" {
			cfgs[i].Version = getAppVersion(filepath.Join(cfgs[i].CWD, "package.json"))
		}
	}
	return pm.workflows.Register(cfgs, applyPaused)
}

// ListWorkflows returns every declared workflow with its latest outcome.
//
// Satisfies network.Manager (CmdWorkflowList).
func (pm *ProcessManager) ListWorkflows() []workflow.Status {
	return pm.workflows.List()
}

// RunWorkflow triggers one execution.
//
// Satisfies network.Manager (CmdWorkflowRun).
func (pm *ProcessManager) RunWorkflow(ref, trigger string, wait bool, chain []string) (workflow.Run, error) {
	return pm.workflows.Run(ref, trigger, wait, chain...)
}

// DeleteWorkflow unregisters a workflow and disarms its schedule.
//
// Satisfies network.Manager (CmdWorkflowDelete).
func (pm *ProcessManager) DeleteWorkflow(ref string) error {
	return pm.workflows.Delete(ref)
}

// StopWorkflowRun cancels one run in flight.
//
// Satisfies network.Manager (CmdWorkflowStop).
func (pm *ProcessManager) StopWorkflowRun(runID string) error {
	return pm.workflows.StopRun(runID)
}

// RestartWorkflow stops the run in flight and runs the whole workflow.
//
// Satisfies network.Manager (CmdWorkflowRestart).
func (pm *ProcessManager) RestartWorkflow(ref string, wait bool, chain []string) (workflow.Run, error) {
	return pm.workflows.Restart(ref, wait, chain...)
}

// RetryWorkflow re-runs what the previous run did not finish.
//
// Satisfies network.Manager (CmdWorkflowRetry).
func (pm *ProcessManager) RetryWorkflow(ref string, wait bool, chain []string) (workflow.Run, error) {
	return pm.workflows.Retry(ref, wait, chain...)
}

// PauseWorkflow disarms the schedule and stops the run in flight.
//
// Satisfies network.Manager (CmdWorkflowPause).
func (pm *ProcessManager) PauseWorkflow(ref string) error { return pm.workflows.Pause(ref) }

// ResumeWorkflow re-arms the schedule.
//
// Satisfies network.Manager (CmdWorkflowResume).
func (pm *ProcessManager) ResumeWorkflow(ref string) error { return pm.workflows.Resume(ref) }

// RestartStage re-runs one stage and its downstream.
//
// Satisfies network.Manager (CmdWorkflowRestart with a stage).
func (pm *ProcessManager) RestartStage(ref, stage string, wait bool, chain []string) (workflow.Run, error) {
	return pm.workflows.RestartStage(ref, stage, wait, chain...)
}

// PauseStage keeps one stage from starting.
//
// Satisfies network.Manager (CmdWorkflowPause with a stage).
func (pm *ProcessManager) PauseStage(ref, stage string) error {
	return pm.workflows.PauseStage(ref, stage)
}

// ResumeStage lets a paused stage start again.
//
// Satisfies network.Manager (CmdWorkflowResume with a stage).
func (pm *ProcessManager) ResumeStage(ref, stage string) error {
	return pm.workflows.ResumeStage(ref, stage)
}

// LiveWorkflowRuns exposes the runs currently executing. The journal
// only holds finished runs, so this is the only view of an in-flight one.
func (pm *ProcessManager) LiveWorkflowRuns() []workflow.Run {
	return pm.workflows.LiveRuns()
}

// LookupTask resolves a `task:` stage reference to the static config to
// run once. It satisfies wfengine.TaskLookup.
//
// It reads value copies from Snapshot rather than handing back a live
// *ManagedProcess: reading fields off one outside the registry races
// with onProcessExit's writes, which is exactly the naked-read hazard
// the registry exists to prevent.
//
// Resolution never guesses. A reference containing ":" must match a key
// exactly; a bare name matches the default namespace first, then a
// unique name across namespaces. Two same-named tasks in different
// namespaces produce an error naming both, because silently picking one
// is a coin flip the caller cannot see.
func (pm *ProcessManager) LookupTask(ref string) (process.AppConfig, error) {
	infos := pm.reg.Snapshot()

	if strings.Contains(ref, ":") {
		for _, info := range infos {
			if cronKey(info.Namespace, info.Name) == ref {
				return info.AppConfig, nil
			}
		}
		return process.AppConfig{}, fmt.Errorf("task %q is not registered", ref)
	}

	var (
		matches []process.ProcessInfo
		keys    []string
	)
	for _, info := range infos {
		if info.Name != ref {
			continue
		}
		if info.Namespace == process.DefaultNamespace {
			return info.AppConfig, nil
		}
		matches = append(matches, info)
		keys = append(keys, cronKey(info.Namespace, info.Name))
	}

	switch len(matches) {
	case 0:
		return process.AppConfig{}, fmt.Errorf("task %q is not registered", ref)
	case 1:
		return matches[0].AppConfig, nil
	default:
		return process.AppConfig{}, fmt.Errorf("task %q is ambiguous: %s", ref, strings.Join(keys, ", "))
	}
}

// startWorkflows loads the persisted definitions and arms their
// schedules. A missing dump is an ordinary state — a daemon that has
// never applied a workflow — and is logged at info like the equivalent
// branch in startAutoResurrect.
func (pm *ProcessManager) startWorkflows() {
	if err := pm.workflows.Load(); err != nil {
		slog.Error("workflow load failed", "err", err, "homeDir", pm.homeDir)
		return
	}
	if n := len(pm.workflows.List()); n > 0 {
		slog.Info("workflows loaded", "count", n)
	}
}
