package daemon

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/bizshuk/pm2/runhistory"
	"github.com/bizshuk/pm2/workflow"
)

// notifyWorkflowFailure sends one Slack message per failed root run, in
// the same shape as a task failure. A nested run is reported through its
// parent: the parent's stage already carries the child's outcome, and a
// message per level would page twice for one failure.
func (pm *ProcessManager) notifyWorkflowFailure(run workflow.Run) {
	if pm.notifier == nil || run.Depth > 0 || run.Status != runhistory.StatusFailed {
		return
	}
	pm.sendNotification(run.Key(), pm.buildWorkflowFailureMessage(run))
}

func (pm *ProcessManager) buildWorkflowFailureMessage(run workflow.Run) string {
	var b strings.Builder
	b.WriteString(":x: *PM2 Workflow Failed*\n")
	fmt.Fprintf(&b, "• *Host:* `%s`\n", sanitizeInlineCode(localHostname()))
	fmt.Fprintf(&b, "• *Workflow:* `%s` (run `%s`)\n", sanitizeInlineCode(run.Key()), sanitizeInlineCode(run.ID))
	fmt.Fprintf(&b, "• *Reason:* `%s` (trigger: `%s`)\n", sanitizeInlineCode(run.Error), sanitizeInlineCode(run.Trigger))
	for _, st := range run.Stages {
		if st.Status != runhistory.StatusFailed {
			continue
		}
		var lines []string
		if st.LogName != "" && pm.homeDir != "" {
			lines = readLogTailLines(filepath.Join(runhistory.WorkflowLogsDir(pm.homeDir), st.LogName), failureLogTailLines)
		}
		fmt.Fprintf(&b, "*Stage `%s` — last %d log lines:*\n```\n%s\n```\n",
			sanitizeInlineCode(st.Name), failureLogTailLines, formatLogBlock(lines))
	}
	return strings.TrimSuffix(b.String(), "\n")
}
