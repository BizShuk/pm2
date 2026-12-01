package task

import (
	"fmt"
	"io"
	"strings"

	cliruntime "github.com/bizshuk/pm2/cmd/runtime"
	"github.com/bizshuk/pm2/model"
	"github.com/bizshuk/pm2/process"
	"github.com/bizshuk/pm2/workflow"
)

// deleteEcosystemTasks removes every task declared by an ecosystem file
// from the daemon — script tasks and tasks with subtasks alike, through
// the same delete verb. Each is addressed by its exact "namespace:name"
// key so a delete never reaches a same-named task that belongs to
// another ecosystem file.
//
// A task the daemon does not know is reported and skipped rather than
// aborting the sweep: an ecosystem file routinely describes more tasks
// than are currently registered (optional tasks never resumed, a partial
// apply). The command only fails when nothing at all matched, so a wrong
// file or a stale config is still visible as an error.
func deleteEcosystemTasks(apps []process.AppConfig, workflows []workflow.Config, out io.Writer) error {
	keys := make([]string, 0, len(apps)+len(workflows))
	for _, app := range apps {
		keys = append(keys, appSelectionKey(app))
	}
	for _, wf := range workflows {
		keys = append(keys, wf.Key())
	}
	if len(keys) == 0 {
		return fmt.Errorf("ecosystem file declares no tasks to delete")
	}

	var (
		deleted int
		missing []string
	)
	for _, key := range keys {
		resp, err := model.SendRequest(cliruntime.SocketPath(), model.Request{
			Command: model.CmdDelete,
			Name:    key,
		})
		if err != nil {
			return err
		}
		if !resp.OK {
			missing = append(missing, key)
			fmt.Fprintf(out, "skipped: %s (%s)\n", key, resp.Error)
			continue
		}
		deleted++
		fmt.Fprintf(out, "deleted: %s\n", key)
	}

	if deleted == 0 {
		return fmt.Errorf("no task from this ecosystem file is registered: %s",
			strings.Join(missing, ", "))
	}
	return nil
}
