package wizard

import "encoding/json"

func renderEcosystemJSON(doc Ecosystem) (string, error) {
	// One apps: list holds both kinds; a task with subtasks follows the
	// script tasks, as `pm2 apply` registers them.
	entries := make([]any, 0, len(doc.Apps)+len(doc.Workflows))
	for _, app := range doc.Apps {
		entries = append(entries, appForRender(app))
	}
	for _, wf := range doc.Workflows {
		entries = append(entries, workflowForRender(wf))
	}
	document := struct {
		Apps []any `json:"apps"`
	}{Apps: entries}

	data, err := json.MarshalIndent(document, "", "    ")
	if err != nil {
		return "", err
	}
	return string(data) + "\n", nil
}
