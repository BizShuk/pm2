package daemon

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/bizshuk/pm2/logfile"
	"github.com/bizshuk/pm2/runhistory"
	"github.com/bizshuk/pm2/workflow"
)

// notifyStageFailure reports a failed subtask the way a failed task is
// reported: a subtask is one task run, so it gets the same message, with
// its full name, run, and command added. It fires once per failed
// subtask while the run is still going, not once per run, so a failure
// is reported when it happens and names its own logs.
func (pm *ProcessManager) notifyStageFailure(run workflow.Run, stage workflow.StageRun) {
	if pm.notifier == nil {
		return
	}
	pm.sendNotification(run.Key()+"/"+stage.Name, pm.buildStageFailureMessage(run, stage))
}

func (pm *ProcessManager) buildStageFailureMessage(run workflow.Run, stage workflow.StageRun) string {
	var lines []string
	if stage.LogName != "" && pm.homeDir != "" {
		lines = logfile.TailLines(filepath.Join(runhistory.WorkflowLogsDir(pm.homeDir), stage.LogName), failureLogTailLines)
	}

	var b strings.Builder
	b.WriteString(":x: *PM2 Task Failed*\n")
	fmt.Fprintf(&b, "• *Host:* `%s`\n", sanitizeInlineCode(localHostname()))
	fmt.Fprintf(&b, "• *Task:* `%s`\n", sanitizeInlineCode(run.Key()+"/"+stage.Name))
	fmt.Fprintf(&b, "• *Run:* `%s` of `%s` (subtask %d of %d)\n",
		sanitizeInlineCode(run.ID), sanitizeInlineCode(run.Key()), stage.Index+1, len(run.Stages))
	fmt.Fprintf(&b, "• *Command:* `%s`\n", sanitizeInlineCode(stage.Command))
	fmt.Fprintf(&b, "• *Reason:* `%s` (trigger: `%s`)\n",
		sanitizeInlineCode(describeStageExit(stage)), sanitizeInlineCode(run.Trigger))
	if waiting := notStarted(run, stage.Name); len(waiting) > 0 {
		fmt.Fprintf(&b, "• *Not started yet:* `%s`\n", sanitizeInlineCode(strings.Join(waiting, ", ")))
	}
	fmt.Fprintf(&b, "*Last %d Logs (stdout+stderr):*\n```\n%s\n```", failureLogTailLines, formatLogBlock(lines))
	return b.String()
}

// describeStageExit uses the same wording as describeExitFailure so a
// subtask and a task that died the same way read the same.
func describeStageExit(st workflow.StageRun) string {
	switch {
	case st.Signal != "":
		return fmt.Sprintf("terminated by signal %s (code %d)", st.Signal, st.ExitCode)
	case st.ExitKnown:
		return fmt.Sprintf("exited with code %d", st.ExitCode)
	case st.Error != "":
		return st.Error
	default:
		return "failed"
	}
}

// notStarted lists the subtasks still pending when the failure landed.
// It is a snapshot, not a verdict: a subtask that does not depend on
// this one, or tolerates its failure, may still start afterwards.
func notStarted(run workflow.Run, failed string) []string {
	var out []string
	for _, st := range run.Stages {
		if st.Status == runhistory.StatusPending && st.Name != failed {
			out = append(out, st.Name)
		}
	}
	return out
}
