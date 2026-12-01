package daemon

import (
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"

	"github.com/bizshuk/pm2/hook"
	"github.com/bizshuk/pm2/workflow"
)

// This file is the daemon's half of tasks with subtasks: target routing
// for the task verbs, registration, and the one thing the engine needs
// back from the registry. Everything else lives in daemon/wfengine,
// which never imports this package.

// splitTarget routes a task-verb target. It returns the references the
// engine owns — a task with subtasks, or a subtask by full name — and
// the script tasks the registry matches.
//
//   - "all" is every task of both kinds.
//   - A name containing "/" is a subtask: the engine's alone.
//   - Otherwise the target is matched by both. Keys are unique across
//     kinds, so a qualified "ns:name" matches at most one; a bare name
//     both kinds answer to is an error naming both rather than a guess.
//   - A namespace (the registry's last-resort tier) covers the tasks
//     with subtasks in that namespace too.
func (pm *ProcessManager) splitTarget(name string) ([]string, []*ManagedProcess, error) {
	if name == "all" {
		refs, procs := pm.workflows.Keys(), pm.findProcesses("all")
		if len(refs) == 0 && len(procs) == 0 {
			return nil, nil, processNotFoundError(name)
		}
		return refs, procs, nil
	}

	owns, err := pm.workflows.Owns(name)
	if err != nil {
		return nil, nil, err
	}
	if strings.Contains(name, workflow.PathSep) {
		if !owns {
			return nil, nil, processNotFoundError(name)
		}
		return []string{name}, nil, nil
	}

	procs := pm.findProcesses(name)
	if owns {
		if len(procs) > 0 {
			return nil, nil, fmt.Errorf("task %q is ambiguous: it names a task with subtasks and %d script task(s); use namespace:name", name, len(procs))
		}
		return []string{name}, nil, nil
	}

	inNS := pm.workflows.InNamespace(name)
	if len(procs) > 0 && !matchedByNamespace(procs, name) {
		inNS = nil
	}
	if len(procs) == 0 && len(inNS) == 0 {
		return nil, nil, processNotFoundError(name)
	}
	return inNS, procs, nil
}

// matchedByNamespace reports whether every match came from the
// namespace tier of FindByTarget rather than a key, ID, or name.
func matchedByNamespace(procs []*ManagedProcess, name string) bool {
	for _, mp := range procs {
		if mp.Info.Namespace != name || mp.Info.Name == name {
			return false
		}
	}
	return true
}

// HasTaskKey reports whether a script task holds key. It satisfies
// wfengine.TaskKeys, the engine's half of key uniqueness.
func (pm *ProcessManager) HasTaskKey(key string) bool {
	_, ok := pm.reg.Get(key)
	return ok
}

// RegisterWorkflows upserts tasks with subtasks.
//
// Satisfies network.Manager (CmdWorkflowRegister).
func (pm *ProcessManager) RegisterWorkflows(cfgs []workflow.Config, applyPaused bool) ([]string, []string, error) {
	// Version is probed exactly as StartApp probes a script task's, from
	// CWD in place of the script's directory.
	for i := range cfgs {
		if cfgs[i].Version == "" && cfgs[i].CWD != "" {
			cfgs[i].Version = getAppVersion(filepath.Join(cfgs[i].CWD, "package.json"))
		}
	}
	added, updated, err := pm.workflows.Register(cfgs, applyPaused)
	if err == nil {
		for _, cfg := range cfgs {
			pm.emit(hook.Event{
				Phase: hook.PhaseRegistered, Scope: hook.ScopeTask,
				Task: cfg.Key(), Kind: hook.KindSubtasks, Cron: cfg.Cron,
			})
		}
	}
	return added, updated, err
}

// ListWorkflows returns every task with subtasks and its latest outcome.
//
// Satisfies network.Manager (CmdWorkflowList).
func (pm *ProcessManager) ListWorkflows() []workflow.Status {
	return pm.workflows.List()
}

// LiveWorkflowRuns exposes the runs currently executing. The journal
// only holds finished subtasks, so this is the only view of a run whose
// summary is not written yet.
func (pm *ProcessManager) LiveWorkflowRuns() []workflow.Run {
	return pm.workflows.LiveRuns()
}

// startWorkflows loads the persisted definitions and arms their
// schedules. A missing dump is an ordinary state — a daemon that has
// never applied a task with subtasks.
func (pm *ProcessManager) startWorkflows() {
	if err := pm.workflows.Load(); err != nil {
		slog.Error("task definitions load failed", "err", err, "homeDir", pm.homeDir, "loaded", len(pm.workflows.Keys()))
	}
	if n := len(pm.workflows.Keys()); n > 0 {
		slog.Info("tasks with subtasks loaded", "count", n)
	}
}
