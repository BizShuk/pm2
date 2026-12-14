package views

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/bizshuk/pm2/tui/theme"
)

// RenderLayout is the single entry point the controller calls per
// frame. It decides between the wide-table list and the two-pane
// detail view, computes the left-column width when in two-pane mode,
// and stitches the header / body / footer together.
func RenderLayout(ctx ViewContext) string {
	if ctx.Width < 50 {
		return "terminal too narrow (min 50 cols)"
	}

	if !ctx.Detail {
		return RenderWideTable(ctx)
	}

	contentH := ctx.Height - 3 // subtract title + namespace bar + footer rows
	leftW := leftColumnWidth(ctx)
	rw := ctx.Width - leftW - 1

	left := lipgloss.NewStyle().Width(leftW).Height(contentH).Render(RenderLeftPane(ctx, leftW, contentH))

	div := lipgloss.NewStyle().Width(1).Height(contentH).Foreground(theme.Border).
		Render(strings.Repeat("│\n", contentH-1) + "│")

	right := lipgloss.NewStyle().Width(rw).Height(contentH).
		Render(RenderRightPane(ctx, rw, contentH))

	body := lipgloss.JoinHorizontal(lipgloss.Top, left, div, right)
	return lipgloss.JoinVertical(lipgloss.Left,
		RenderHeader(ctx),
		renderBanner(ctx, ctx.Width),
		body,
		RenderFooter(ctx))
}

// RenderRightPane renders the right panel: the selected row's detail —
// a process's fields, or a workflow's fields and stages — above its log
// tail when height allows. Pure function — see ViewContext.
func RenderRightPane(ctx ViewContext, w, h int) string {
	if row, ok := RowAt(VisibleRows(ctx.Procs, ctx.Workflows, ctx.Folded), ctx.Selected); ok && row.Folded {
		return renderFoldDetail(ctx, row, w, h)
	}
	if wf, ok := ctx.SelectedWorkflow(); ok {
		detail := RenderWorkflowDetail(wf, w, ctx.StageFocus, ctx.StageSelected)
		title, empty := workflowLogTitle(wf, ctx.StageFocus, ctx.StageSelected)
		return withLogs(detail, title, ctx.Logs, empty, w, h)
	}
	p, ok := ctx.SelectedProc()
	if !ok {
		msg := "no tasks\nrun config: pm2 task start [ecosystem.config.js]"
		if ctx.Search != "" {
			msg = "no match for /" + ctx.Search
		}
		return lipgloss.NewStyle().Width(w).Padding(1, 2).Foreground(theme.Muted).
			Render(msg)
	}
	if ctx.LogFocus {
		// In log-focus mode the detail block is hidden and the log tail
		// fills the full right-pane height. RenderLogs already pads
		// short tails and shows "loading..." for the in-flight state.
		return RenderLogs(p.Name, ctx.Logs, noLogEntries, w, h)
	}
	return withLogs(RenderDetail(p, w), p.Name, ctx.Logs, noLogEntries, w, h)
}

// renderFoldDetail lists the tasks hidden inside a collapsed project.
func renderFoldDetail(ctx ViewContext, row Row, w, h int) string {
	var names []string
	for _, p := range ctx.Procs {
		if GroupKey(p.Namespace, p.Name) == row.Key {
			names = append(names, p.Name)
		}
	}
	for _, wf := range ctx.Workflows {
		if GroupKey(wf.Namespace, wf.Name) == row.Key {
			names = append(names, wf.Name)
		}
	}
	body := fmt.Sprintf("%s  %d tasks\n\n%s", row.Project, row.Count, strings.Join(names, "\n"))
	return lipgloss.NewStyle().Width(w).Height(h).Padding(1, 2).Render(body)
}

// withLogs stacks the log tail under a detail block, giving it whatever
// height the detail leaves; a pane too short for one log row shows the
// detail alone.
func withLogs(detail, title string, logs []string, empty string, w, h int) string {
	detailHeight := lipgloss.Height(detail)
	if h < detailHeight+2 {
		return detail
	}
	logH := h - detailHeight - 2 // detail block + log header + at least one log row
	return detail + "\n" + RenderLogs(title, logs, empty, w, logH)
}

// leftColumnWidth picks the left-panel column width so that process
// rows are comfortably padded while leaving at least 40 columns for
// the right panel.
func leftColumnWidth(ctx ViewContext) int {
	w := 34

	for _, wf := range ctx.Workflows {
		if ideal := len(wf.Name) + len(workflowState(wf)) + 5; ideal > w {
			w = ideal
		}
	}
	if len(ctx.Procs) > 0 {
		maxNameLen := 0
		maxUpLen := 0
		for _, p := range ctx.Procs {
			if len(p.Name) > maxNameLen {
				maxNameLen = len(p.Name)
			}
			upLen := len(shortUptime(p))
			if upLen > maxUpLen {
				maxUpLen = upLen
			}
		}
		idealW := maxNameLen + maxUpLen + 5
		if idealW > w {
			w = idealW
		}
	}

	minRightW := 40
	maxAllowedW := ctx.Width - minRightW - 1 // 1 for the divider
	if maxAllowedW < 34 {
		maxAllowedW = 34
	}
	if maxAllowedW > 50 {
		maxAllowedW = 50
	}
	if w > maxAllowedW {
		w = maxAllowedW
	}
	if w > ctx.Width-10 {
		w = ctx.Width - 10
	}
	if w < 10 {
		w = 10
	}

	return w
}
