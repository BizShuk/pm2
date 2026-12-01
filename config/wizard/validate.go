package wizard

import (
	"fmt"

	"github.com/bizshuk/pm2/process"
	"github.com/bizshuk/pm2/workflow"
)

// validateDocument rejects a document the daemon would refuse: a task
// name outside the naming rule, a malformed subtask tree, or a key two
// tasks share. It runs before the preview, so the user is never shown a
// file that `pm2 apply` cannot load.
func validateDocument(doc Ecosystem) error {
	keys := map[string]bool{}
	for _, app := range doc.Apps {
		if err := process.ValidateTaskName(app.Name); err != nil {
			return err
		}
		app.Normalize("")
		if err := process.ValidateNamespace(app.Namespace); err != nil {
			return err
		}
		keys[app.Namespace+":"+app.Name] = true
	}
	for _, wf := range doc.Workflows {
		if err := process.ValidateTaskName(wf.Name); err != nil {
			return err
		}
		wf.Normalize("")
		if err := process.ValidateNamespace(wf.Namespace); err != nil {
			return err
		}
		if keys[wf.Key()] {
			return fmt.Errorf("task %s is declared twice", wf.Key())
		}
	}
	return workflow.ValidateAll(doc.Workflows)
}
