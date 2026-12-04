package cmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/bizshuk/pm2/alert"
	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"
)

var (
	alertSeverity string
	alertTitle    string
	alertTask     string
)

// AlertCmd lets a running task (typically a bash script) raise an alert
// about itself. The daemon forwards it to Slack, Alertmanager, Loki and
// the task's own `hooks: { alert }` commands.
var AlertCmd = &cobra.Command{
	Use:   "alert [message...]",
	Short: "Raise an alert from a running task (forwarded to Slack / Alertmanager / Grafana)",
	Long: `Raise an alert from inside a task pm2 runs. The task is identified by
$PM2_TASK, which pm2 sets on every task and subtask it spawns; --task
names one explicitly (a service pm2 does not supervise, for example).

The message is the arguments, or stdin when there are none. An alert is
not a failure: the run carries on, and its outcome is reported
separately.`,
	Example: `  pm2 alert "disk usage at 95% on /data"
  pm2 alert -s critical -t "upstream down" "api.example.com answered 503 for 10 minutes"
  df -h | pm2 alert -s info -t "nightly disk report"`,
	RunE: func(cmd *cobra.Command, args []string) error {
		msg := strings.Join(args, " ")
		if msg == "" && !isatty.IsTerminal(os.Stdin.Fd()) {
			b, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), alert.MaxMessageBytes+1))
			if err != nil {
				return fmt.Errorf("read message from stdin: %w", err)
			}
			msg = string(b)
		}
		sev, err := alert.ParseSeverity(alertSeverity)
		if err != nil {
			return err
		}
		return alert.Send(context.Background(), alert.Alert{
			Task:     alertTask,
			Severity: sev,
			Title:    alertTitle,
			Message:  msg,
		})
	},
}

func init() {
	AlertCmd.Flags().StringVarP(&alertSeverity, "severity", "s", string(alert.Warning), "info, warning or critical")
	AlertCmd.Flags().StringVarP(&alertTitle, "title", "t", "", "one-line summary (default: the message's first line)")
	AlertCmd.Flags().StringVar(&alertTask, "task", "", "task key to report as (default: $PM2_TASK)")
}
