package wfengine

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/bizshuk/pm2/daemon/executor"
	"github.com/bizshuk/pm2/runhistory"
	"github.com/bizshuk/pm2/workflow"
)

// armWatch replaces the workflow's file watchers.
//
// A task's watch follows its script, the code it runs. A workflow's
// code is its script stages, so it watches every script stage whose
// command is a file on disk; an inline command ("npm test") names no
// file, exactly as a task whose script is a bare command watches
// nothing. Watching CWD instead was rejected: stages write into it, and
// a run that restarts itself on its own output never finishes.
func (e *Engine) armWatch(cfg workflow.Config) []string {
	key := cfg.Key()
	e.watchMu.Lock()
	defer e.watchMu.Unlock()
	closeAll(e.watchers[key])
	delete(e.watchers, key)
	if !cfg.Watch {
		return nil
	}

	paths := watchPaths(cfg)
	if len(paths) == 0 {
		return []string{fmt.Sprintf("workflow %q: watch is set but no script stage runs a file to watch", key)}
	}
	var (
		ws       []io.Closer
		warnings []string
	)
	for _, path := range paths {
		w, err := executor.NewFileWatcher(path, e.restartFire(key, runhistory.TriggerWatch))
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("workflow %q: cannot watch %s: %v", key, path, err))
			continue
		}
		ws = append(ws, w)
	}
	e.watchers[key] = ws
	return warnings
}

// watchPaths lists the distinct script-stage commands that are regular
// files at an absolute path — what Normalize makes of a "./" script.
func watchPaths(cfg workflow.Config) []string {
	seen := make(map[string]bool)
	var out []string
	for _, st := range cfg.Stages {
		if st.Kind() != workflow.StageScript || seen[st.Script] {
			continue
		}
		seen[st.Script] = true
		// Only an absolute path is a file bash -c would run: a relative
		// command is looked up on PATH, not in CWD.
		if !filepath.IsAbs(st.Script) {
			continue
		}
		if info, err := os.Stat(st.Script); err == nil && info.Mode().IsRegular() {
			out = append(out, st.Script)
		}
	}
	return out
}

func closeAll(ws []io.Closer) {
	for _, w := range ws {
		_ = w.Close()
	}
}
