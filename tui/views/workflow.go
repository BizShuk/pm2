package views

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"

	"github.com/bizshuk/pm2/process"
	"github.com/bizshuk/pm2/runhistory"
	"github.com/bizshuk/pm2/tui/theme"
	"github.com/bizshuk/pm2/workflow"
)

// workflowGlyph marks a workflow row in the task list, where a process
// row has a dot: a workflow is a task, but one whose right column is its
// last outcome rather than an uptime, and the reader should see which
// kind of row they are on before reading that column.
const workflowGlyph = "◆"

// renderWorkflowRow draws one workflow row of the left pane. The column
// that carries a process's uptime carries the workflow's state instead —
// a workflow is idle by design between triggers, so its last outcome is
// the number a reader actually wants.
func renderWorkflowRow(wf workflow.Status, nameW, w int, selected bool) string {
	glyph := lipgloss.NewStyle().Foreground(workflowColour(wf)).Render(workflowGlyph)
	name := CropRight(wf.Name, nameW)
	state := workflowState(wf)

	var line string
	if selected {
		nameSt := lipgloss.NewStyle().Bold(true).Foreground(theme.SelName)
		stateSt := lipgloss.NewStyle().Foreground(theme.SelText)
		line = fmt.Sprintf("%s %s %s", glyph, nameSt.Width(nameW).Render(name), stateSt.Render(state))
	} else {
		line = fmt.Sprintf("%s %-*s %s", glyph, nameW, name,
			lipgloss.NewStyle().Foreground(workflowColour(wf)).Render(state))
	}
	st := lipgloss.NewStyle().Width(w).Padding(0, 1)
	if selected {
		st = st.Background(theme.SelBg)
	}
	return st.Render(line)
}

// RenderWorkflowDetail renders the right-pane detail of a workflow row:
// the task fields that apply to a workflow, then every stage with its
// status in the run in flight or the last one. With stageFocus, the
// stage at stageSel is highlighted — it is what the stage-layer keys act
// on, and whose log the tail below shows.
func RenderWorkflowDetail(wf workflow.Status, w int, stageFocus bool, stageSel int) string {
	hdr := secHeader(fmt.Sprintf("workflow — %s", wf.Name), w)
	kst := lipgloss.NewStyle().Foreground(theme.Muted).Width(18)

	type row struct{ k, v, sty string }
	rows := []row{
		{"cwd", Crop(wf.CWD, w-21), "path"},
		{"namespace", CropRight(wf.Namespace, w-21), ""},
		{"status", workflowState(wf), "state"},
		{"version", CropRight(process.VersionOrDash(wf.Version), w-21), ""},
		{"restarts", fmt.Sprintf("%d / %d max", wf.Restarts, wf.MaxRestarts), ""},
		{"cron", Crop(workflowTrigger(wf), w-21), "cron"},
		{"cron next", Crop(workflowNext(wf, wf.Cron), w-21), "cron"},
		{"cron_restart", Crop(cronExpr(wf.CronRestart), w-21), "cron"},
		{"cron_restart next", Crop(workflowNext(wf, wf.CronRestart), w-21), "cron"},
		{"watching", CropRight(formatWatching(wf.Watch), w-21), "watching"},
		{"timeout", Crop(dashIfEmpty(wf.Timeout), w-21), ""},
		{"last run", Crop(workflowLastRun(wf), w-21), ""},
		{"run id", Crop(dashIfEmpty(wf.RunID), w-21), ""},
		{"run log", Crop(dashIfEmpty(wf.LogFile), w-21), "path"},
	}

	var lines []string
	for _, r := range rows {
		var val string
		switch r.sty {
		case "path":
			val = lipgloss.NewStyle().Foreground(theme.Path).Render(r.v)
		case "cron":
			val = lipgloss.NewStyle().Foreground(theme.Cron).Render(r.v)
		case "state":
			val = lipgloss.NewStyle().Foreground(workflowColour(wf)).Render(r.v)
		case "watching":
			colour := theme.Muted
			if wf.Watch {
				colour = theme.Online
			}
			val = lipgloss.NewStyle().Foreground(colour).Render(r.v)
		default:
			val = lipgloss.NewStyle().Foreground(theme.Text).Render(r.v)
		}
		lines = append(lines, lipgloss.NewStyle().Width(w).Padding(0, 1).Render(kst.Render(r.k)+" "+val))
	}

	lines = append(lines, secHeader("stages", w))
	if len(wf.Stages) == 0 {
		lines = append(lines, lipgloss.NewStyle().Width(w).Padding(0, 1).Foreground(theme.Muted).
			Render("none declared"))
	}
	for i, stage := range wf.Stages {
		numSt := lipgloss.NewStyle().Foreground(theme.Muted).Width(4)
		kindSt := lipgloss.NewStyle().Foreground(theme.Cron).Width(9)
		state := stageState(wf, stage)
		stateSt := lipgloss.NewStyle().Foreground(stageColour(state)).Width(10)
		target := stageTarget(stage)
		// Only an explicit depends_on is shown: the implicit
		// previous-stage dependency is what the numbering already says.
		if stage.DependsOn != nil {
			target += " ← [" + strings.Join(stage.DependsOn, ", ") + "]"
		}
		body := CropRight(target, max(w-28, 5))
		row := lipgloss.NewStyle().Width(w).Padding(0, 1)
		if stageFocus && i == stageSel {
			row = row.Background(theme.SelBg)
		}
		lines = append(lines, row.Render(
			numSt.Render(fmt.Sprintf("%d.", i+1))+
				stateSt.Render(state)+
				kindSt.Render(string(stage.Kind()))+
				lipgloss.NewStyle().Foreground(theme.Text).Render(body)))
	}
	return hdr + "\n" + strings.Join(lines, "\n")
}

// workflowLogTitle names the log tail under a workflow's detail and what
// it says when there is nothing to show. Outside the stage layer it is
// the run's own log — every stage's output in order, with the run's
// events; inside, the selected stage's log in that same run.
func workflowLogTitle(wf workflow.Status, stageFocus bool, stageSel int) (title, empty string) {
	if wf.RunID == "" {
		return wf.Name, "(never run)"
	}
	if !stageFocus || stageSel >= len(wf.Stages) {
		return wf.Name + " · run " + wf.RunID, "(no log entries)"
	}
	stage := wf.Stages[stageSel].Name
	title = wf.Name + " › " + stage
	if wf.StageLogs[stage] == "" {
		// Carried over by a retry, or never reached in this run.
		return title, fmt.Sprintf("(stage did not execute in run %s)", wf.RunID)
	}
	return title, "(no log entries)"
}

// workflowState collapses "is it running / how did it last end" into one
// word. "never run" is deliberately distinct from a failure: a workflow
// that has not been triggered yet is not a workflow that went wrong.
func workflowState(wf workflow.Status) string {
	if wf.Running {
		return "running"
	}
	if wf.Paused {
		return "paused"
	}
	if wf.LastStatus == "" {
		return "never run"
	}
	return string(wf.LastStatus)
}

func workflowColour(wf workflow.Status) lipgloss.AdaptiveColor {
	if wf.Running {
		return theme.Online
	}
	if wf.Paused {
		return theme.Stopped
	}
	switch wf.LastStatus {
	case runhistory.StatusSuccess:
		return theme.Online
	case runhistory.StatusFailed:
		return theme.Errored
	case runhistory.StatusSkipped, runhistory.StatusCancelled:
		return theme.Warn
	default:
		return theme.Muted
	}
}

// stageState is a stage's word in the detail pane: paused when the
// daemon holds it back, otherwise its status in the run in flight or the
// last run, and "—" for a stage that has never been part of a run.
func stageState(wf workflow.Status, stage workflow.Stage) string {
	if stage.Paused {
		return "paused"
	}
	if s := wf.StageStatus[stage.Name]; s != "" {
		return string(s)
	}
	return "—"
}

func stageColour(state string) lipgloss.AdaptiveColor {
	switch runhistory.Status(state) {
	case runhistory.StatusSuccess, runhistory.StatusRunning:
		return theme.Online
	case runhistory.StatusFailed:
		return theme.Errored
	case runhistory.StatusCancelled:
		return theme.Warn
	default:
		return theme.Stopped
	}
}

func workflowDot(wf workflow.Status) string {
	return lipgloss.NewStyle().Foreground(workflowColour(wf)).Render("●")
}

// workflowTrigger says how this workflow starts on its own. A workflow
// with no cron is not misconfigured — it waits for `pm2 workflow run`, a
// webhook, or another workflow — so the field names that instead of
// showing an empty schedule.
func workflowTrigger(wf workflow.Status) string {
	if wf.Cron == "" {
		return "on trigger"
	}
	if wf.Paused {
		return cronExpr(wf.Cron) + " (paused)"
	}
	return cronExpr(wf.Cron)
}

// workflowNext hides the next fire of a paused schedule: it will not
// happen, and printing the time would say it will.
func workflowNext(wf workflow.Status, expr string) string {
	if wf.Paused {
		return "—"
	}
	return cronNext(expr)
}

func workflowLastRun(wf workflow.Status) string {
	if wf.LastRunAt.IsZero() {
		return "—"
	}
	return fmt.Sprintf("%s (%s ago)",
		wf.LastRunAt.Format("2006-01-02 15:04:05"),
		formatUptimeSeconds(int64(time.Since(wf.LastRunAt).Seconds())))
}

func stageTarget(stage workflow.Stage) string {
	if stage.Kind() == workflow.StageScript {
		script := stage.Script
		if len(stage.Args) > 0 {
			script += " " + strings.Join(stage.Args, " ")
		}
		return fmt.Sprintf("%s — %s", stage.Name, script)
	}
	return fmt.Sprintf("%s — %s", stage.Name, stage.Ref())
}

func dashIfEmpty(s string) string {
	if s == "" {
		return "—"
	}
	return s
}
