package tui

import (
	"fmt"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/bizshuk/pm2/model"
	"github.com/bizshuk/pm2/process"
	"github.com/bizshuk/pm2/tui/views"
	"github.com/bizshuk/pm2/workflow"
)

func (m Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// The prompt owns every key except ctrl+c. Checked first so `q`
	// types a letter instead of quitting, and so Esc can clear a kept
	// filter even when the visible list is empty.
	if m.searching {
		return m.handleSearchKey(msg)
	}
	if msg.String() == "/" {
		m.searching = true
		return m, nil
	}
	if msg.String() == "esc" && m.query != "" {
		return m.clearSearch()
	}
	switch msg.String() {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "s":
		m.cycleSort()
		m.sortProcs()
		return m, nil
	// Namespace switching is intentionally available even when the
	// current filter has zero rows — otherwise a user could get stuck
	// on an empty namespace with no way back. Tab folds a project.
	case "left":
		m.cycleNamespace(-1)
		return m, m.followCursor()
	case "right":
		m.cycleNamespace(+1)
		return m, m.followCursor()
	case "tab":
		m.toggleFold()
		return m, m.followCursor()
	}
	if row, ok := views.RowAt(m.visibleRows(), m.selected); ok && row.Folded {
		switch msg.String() {
		case "up", "k":
			return m, m.moveCursor(-1)
		case "down", "j":
			return m, m.moveCursor(+1)
		}
		return m, nil
	}
	if _, ok := m.selectedFlow(); ok {
		return m.handleWorkflowKey(msg)
	}
	p, ok := m.selectedProc()
	if !ok {
		return m, nil
	}
	targetID := fmt.Sprintf("%d", p.ID)
	switch msg.String() {
	case "up", "k":
		return m, m.moveCursor(-1)
	case "down", "j":
		return m, m.moveCursor(+1)
	case "r":
		return m, doAction(m.socket, model.Request{Command: model.CmdRestart, Name: targetID})
	case "p":
		// Toggle pause/resume on the selected process. Pausing a cron
		// task suspends its schedule (status → paused) and stops any
		// running instance; pressing again resumes it (a cron task
		// returns to idle, a regular process comes back online). The
		// selected status was set by the last refresh, and doAction
		// refreshes immediately, so successive presses flip cleanly.
		cmd := pauseOrResume(p.Status)
		return m, doAction(m.socket, model.Request{Command: cmd, Name: targetID})
	case "d":
		return m, doAction(m.socket, model.Request{Command: model.CmdDelete, Name: targetID})
	case "enter":
		// Toggle log-focus: in two-pane mode, hide the detail block and
		// show the log tail filling the full right pane. Pressing Enter
		// again restores the detail+logs view. No-op in wide-table mode
		// (where there's no detail block to hide).
		if m.Detail {
			m.logFocus = !m.logFocus
		}
		return m, nil
	case "esc":
		// Convenience exit from log-focus. No-op in wide-table mode and
		// when log-focus is already off, so it never steals Esc from
		// any other future binding.
		if m.Detail {
			m.logFocus = false
		}
		return m, nil
	}
	return m, nil
}

// moveCursor moves the row cursor over processes and workflows alike.
// A new row starts outside the stage layer.
func (m *Model) moveCursor(delta int) tea.Cmd {
	rows := m.visibleRows()
	at := -1
	for i, row := range rows {
		if row.Full == m.selected {
			at = i
			break
		}
	}
	if at < 0 {
		m.snapVisible()
		return m.followCursor()
	}
	next := at + delta
	if next < 0 || next >= len(rows) {
		return nil
	}
	m.selected = rows[next].Full
	m.stageFocus, m.stageSelected = false, 0
	return m.followCursor()
}

// followCursor re-reads the log tail after the cursor changed subject.
func (m *Model) followCursor() tea.Cmd {
	if !m.Detail {
		return nil
	}
	return m.reloadLogs()
}

// pauseOrResume picks the RPC command for the `p` key toggle: a paused
// process resumes, anything else pauses.
func pauseOrResume(s process.Status) model.CommandType {
	if s == process.StatusPaused {
		return model.CmdResume
	}
	return model.CmdPause
}

// handleWorkflowKey owns a workflow row. The process selection model
// is shared — a workflow is one more row — but the keys address the
// workflow by key through the workflow RPCs, never a process.
//
// A workflow row has two layers, because a workflow is a set of task
// runs: the workflow itself and, after Enter, its stages. The keys are
// the task keys on both, and the log tail follows the layer — the run's
// log on the workflow, the stage's own log on a stage:
//
//	         task layer                      subtask layer
//	r        stop the run, run every subtask  new run: the subtask + downstream,
//	                                          other successes carried over
//	p        pause/resume the task           pause/resume the subtask
//	d        delete the task                 — (a subtask lives in its task)
func (m Model) handleWorkflowKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	switch key {
	case "up", "k":
		if !m.stageFocus {
			return m, m.moveCursor(-1)
		}
		m.stageSelected = max(0, m.stageSelected-1)
		return m, m.followCursor()
	case "down", "j":
		if !m.stageFocus {
			return m, m.moveCursor(+1)
		}
		m.stageSelected++
		m.clampStage()
		return m, m.followCursor()
	case "enter":
		m.stageFocus = !m.stageFocus
		m.clampStage()
		return m, m.followCursor()
	case "esc":
		if !m.stageFocus {
			return m, nil
		}
		m.stageFocus = false
		return m, m.followCursor()
	}
	wf, _ := m.selectedFlow()
	stage := ""
	if subs := wf.Subtasks(); m.stageFocus && m.stageSelected < len(subs) {
		stage = subs[m.stageSelected].Name
	}
	req, ok := workflowAction(key, wf, stage)
	if !ok {
		return m, nil
	}
	return m, doAction(m.socket, req)
}

// workflowAction maps a key on a task-with-subtasks row to the request
// it sends: the ordinary task verbs, addressed to the task or — with
// stage set — to the subtask by full name. `p` toggles on the subtask's
// own paused state rather than the task's.
func workflowAction(key string, wf workflow.Status, stage string) (model.Request, bool) {
	paused := wf.Paused
	target := wf.Key()
	if stage != "" {
		flat := wf.Config.Flatten()
		i, ok := flat.StageIndex(stage)
		if !ok {
			return model.Request{}, false
		}
		paused = flat.Stages[i].Paused
		target += workflow.PathSep + stage
	}
	req := model.Request{Name: target}
	switch key {
	case "r":
		req.Command = model.CmdRestart
	case "p":
		req.Command = model.CmdPause
		if paused {
			req.Command = model.CmdResume
		}
	case "d":
		if stage != "" {
			return model.Request{}, false
		}
		req.Command = model.CmdDelete
	default:
		return model.Request{}, false
	}
	return req, true
}
