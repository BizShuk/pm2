package workflow

import (
	"fmt"

	cliruntime "github.com/bizshuk/pm2/cmd/runtime"
	"github.com/bizshuk/pm2/model"
	"github.com/spf13/cobra"
)

// The three task verbs work on two layers: the whole workflow, or with
// --stage one stage of it — the same operation a task gets, applied to
// the task run that stage is.

// RestartCmd stops the run in flight, if any, and runs the whole
// workflow again; with --stage, it re-runs that stage and its
// downstream, keeping the other stages' successes from the last run.
var RestartCmd = &cobra.Command{
	Use:   "restart <namespace:name|name> [--stage <stage>]",
	Short: "Run the whole workflow again, or one stage and its downstream",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return startRun(cmd, model.CmdWorkflowRestart, args[0])
	},
}

// RetryCmd re-runs only what the previous run did not finish.
var RetryCmd = &cobra.Command{
	Use:   "retry <namespace:name|name>",
	Short: "Re-run the failed and never-started stages of the last run",
	Long: `Starts a run that skips every stage the previous run finished successfully
(recorded as success, carried over from that run) and executes the rest.
Fails when the previous run succeeded or a run is in flight.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return startRun(cmd, model.CmdWorkflowRetry, args[0])
	},
}

// PauseCmd disarms the schedule and stops the run in flight.
var PauseCmd = &cobra.Command{
	Use:   "pause <namespace:name|name> [--stage <stage>]",
	Short: "Disarm the cron schedule and stop the run in flight, or keep one stage from starting",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return toggle(cmd, model.CmdWorkflowPause, args[0], "paused")
	},
}

// ResumeCmd re-arms the schedule.
var ResumeCmd = &cobra.Command{
	Use:   "resume <namespace:name|name> [--stage <stage>]",
	Short: "Re-arm the cron schedule, or let a paused stage start again (does not start a run)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return toggle(cmd, model.CmdWorkflowResume, args[0], "resumed")
	},
}

func init() {
	RestartCmd.Flags().Bool("wait", false, "Block until the run finishes and print every stage")
	RetryCmd.Flags().Bool("wait", false, "Block until the run finishes and print every stage")
	for _, c := range []*cobra.Command{RestartCmd, PauseCmd, ResumeCmd} {
		c.Flags().String("stage", "", "Act on this stage instead of the whole workflow")
	}
}

// stageFlag reads --stage on the commands that declare it; run and
// retry act on a whole workflow and have none.
func stageFlag(cmd *cobra.Command) string {
	if cmd.Flags().Lookup("stage") == nil {
		return ""
	}
	stage, _ := cmd.Flags().GetString("stage")
	return stage
}

func toggle(cmd *cobra.Command, command model.CommandType, ref, done string) error {
	stage := stageFlag(cmd)
	resp, err := cliruntime.NewCLIClient(cliruntime.SocketPath()).Send(model.Request{
		Command:  command,
		Workflow: &model.WorkflowReq{Ref: ref, Stage: stage},
	})
	if err != nil {
		return err
	}
	if !resp.OK {
		return fmt.Errorf("daemon error: %s", resp.Error)
	}
	if stage != "" {
		fmt.Fprintf(cmd.OutOrStdout(), "workflow %s stage %s %s\n", ref, stage, done)
		return nil
	}
	fmt.Fprintf(cmd.OutOrStdout(), "workflow %s %s\n", ref, done)
	return nil
}
