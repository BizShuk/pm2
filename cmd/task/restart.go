package task

import (
	"encoding/json"
	"fmt"

	cliruntime "github.com/bizshuk/pm2/cmd/runtime"
	"github.com/bizshuk/pm2/model"
	"github.com/bizshuk/pm2/runhistory"
	"github.com/bizshuk/pm2/workflow"
	"github.com/spf13/cobra"
)

// RestartCmd restarts a task.
//
// A script task stops and re-launches. A task with subtasks stops its
// run in flight and starts a new run of every subtask; a subtask, named
// by its full name, starts a new run in which it and everything
// downstream run again and every other success is carried over — which
// is also how a failed run is retried.
var RestartCmd = &cobra.Command{
	Use:   "restart <name|namespace:name|namespace:name/subtask|id|all>",
	Short: "Restart a task, or re-run a subtask and its downstream",
	Args:  cobra.ExactArgs(1),
	RunE:  runRestart,
	Example: `  pm2 task restart api
  pm2 task restart "ci:Nightly - Daily" --wait
  pm2 task restart "ci:Nightly - Daily/test/unit"`,
}

func init() {
	RestartCmd.Flags().Bool("wait", false, "For a task with subtasks: block until the run finishes, print it, and exit non-zero unless it succeeded")
}

func runRestart(cmd *cobra.Command, args []string) error {
	wait, err := cmd.Flags().GetBool("wait")
	if err != nil {
		return fmt.Errorf("read --wait: %w", err)
	}
	// Restart changes something, so it may auto-start the daemon. Inside
	// a subtask the request carries the run's ancestry, so a subtask that
	// restarts a task it descends from is refused as a cycle.
	client := cliruntime.NewCLIClient(cliruntime.SocketPath())
	resp, err := client.Send(model.Request{
		Command:  model.CmdRestart,
		Name:     args[0],
		Workflow: &model.WorkflowReq{Wait: wait, Chain: workflow.ChainFromEnv()},
	})
	if err != nil {
		return err
	}
	if !resp.OK {
		return fmt.Errorf("%s", resp.Error)
	}

	out := cmd.OutOrStdout()
	if len(resp.Payload) == 0 {
		fmt.Fprintf(out, "restarted: %s\n", args[0])
		return nil
	}
	var run workflow.Run
	if err := json.Unmarshal(resp.Payload, &run); err != nil {
		return fmt.Errorf("decode run: %w", err)
	}
	if !wait {
		fmt.Fprintf(out, "restarted: %s (run %s)\nFollow it with: pm2 task show %s\n", args[0], run.ID, run.ID)
		return nil
	}
	renderRecord(out, run.Record())
	if run.Status != runhistory.StatusSuccess {
		// A failed run must fail the command: this is the exit code a CI
		// step or another script keys off.
		return fmt.Errorf("task %s: %s", run.Key(), statusLabel(run.Status))
	}
	return nil
}
