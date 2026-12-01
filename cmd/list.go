package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	cliruntime "github.com/bizshuk/pm2/cmd/runtime"
	"github.com/bizshuk/pm2/model"
	"github.com/bizshuk/pm2/process"
	"github.com/bizshuk/pm2/tui/views"
	"github.com/bizshuk/pm2/workflow"
)

// listOptions are the user-facing flags for `pm2 list`.
type listOptions struct {
	noColor bool
}

var listOpts listOptions

// ListCmd renders all managed processes as a non-interactive table.
var ListCmd = &cobra.Command{
	Use:     "list",
	Aliases: []string{"l", "ls", "status"},
	Short:   "List all managed tasks (non-interactive) (short alias: pm2 l)",
	Long: "Print a table of every process currently known to the daemon, then\n" +
		"one row per task with subtasks.\n" +
		"Short alias: `pm2 l`; also aliased as `pm2 ls` and `pm2 status`.\n" +
		"Column set matches the\n" +
		"former `pm2 m` wide table. Returns exit code 1 if the daemon is\n" +
		"unreachable, unlike `pm2 daemon status` which is an idempotent\n" +
		"probe (exit 0 even when the daemon is down).",
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runList(&listOpts)
	},
}

func init() {
	ListCmd.Flags().BoolVar(&listOpts.noColor, "no-color", false, "Disable ANSI styling in the process table")
}

func runList(opts *listOptions) error {
	client := cliruntime.NewCLIClient(cliruntime.SocketPath())

	// Send folds the dial+auto-respawn logic; we still own the
	// resp.OK check here so the dial-failure path can be rewritten
	// into a more helpful hint for `pm2 list` users. A live daemon
	// that returns OK=false carries a useful resp.Error, which we
	// preserve as-is.
	resp, err := client.Send(model.Request{Command: model.CmdList})
	if err != nil {
		fmt.Fprintf(os.Stderr, "daemon not running, start with 'pm2 daemon start': %v\n", err)
		return err
	}
	if !resp.OK {
		return fmt.Errorf("daemon: %s", resp.Error)
	}

	var infos []process.ProcessInfo
	if err := json.Unmarshal(resp.Payload, &infos); err != nil {
		return fmt.Errorf("decode list: %w", err)
	}

	renderList(os.Stdout, infos, opts)

	// Tasks with subtasks are tasks too, listed under the process table.
	// A daemon that cannot answer this second call still printed the
	// first: losing the process table to it would blank the command.
	if flows, err := model.ListWorkflows(cliruntime.SocketPath()); err == nil && len(flows) > 0 {
		fmt.Fprintln(os.Stdout)
		renderTreeList(os.Stdout, flows)
	}
	return nil
}

// renderTreeList prints the tasks with subtasks: one row per task, its
// subtask count, schedule, and latest outcome.
func renderTreeList(out io.Writer, list []workflow.Status) {
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAMESPACE\tTASK WITH SUBTASKS\tSUBTASKS\tCRON\tSTATE\tLAST RUN")
	for _, st := range list {
		cron := st.Cron
		if cron == "" {
			cron = "—"
		}
		fmt.Fprintf(w, "%s\t%s\t%d\t%s\t%s\t%s\n",
			st.Namespace, st.Name, len(st.Subtasks()), cron, treeState(st), treeLastRun(st))
	}
	_ = w.Flush()
}

func treeState(st workflow.Status) string {
	switch {
	case st.Running:
		return "running"
	case st.Paused:
		return "paused"
	case st.LastStatus == "":
		return "never run"
	}
	return string(st.LastStatus)
}

func treeLastRun(st workflow.Status) string {
	if st.Running {
		return st.RunID
	}
	if st.LastRunAt.IsZero() {
		return "—"
	}
	return st.LastRunAt.Format("2006-01-02 15:04:05")
}

// renderList prints the former wide-dashboard table as a one-shot snapshot.
// Keeping rendering in tui/views gives `pm2 list` and the TUI one source of
// truth for borders, colors, column widths, and status presentation.
func renderList(out io.Writer, infos []process.ProcessInfo, opts *listOptions) {
	table := views.RenderProcessTable(infos, views.ProcessTableOptions{
		Width:   termWidth(),
		NoColor: opts.noColor,
	})
	fmt.Fprintln(out, table)
}

// termWidth returns the terminal width in columns. The fallback
// ladder is:
//  1. term.GetSize on stdout (real TTY only)
//  2. $COLUMNS env var
//  3. 120 (matches tui.Model default)
func termWidth() int {
	if fd := int(os.Stdout.Fd()); term.IsTerminal(fd) {
		if w, _, err := term.GetSize(fd); err == nil && w > 0 {
			return w
		}
	}
	if v := os.Getenv("COLUMNS"); v != "" {
		if w, err := strconv.Atoi(v); err == nil && w > 0 {
			return w
		}
	}
	return 120
}
