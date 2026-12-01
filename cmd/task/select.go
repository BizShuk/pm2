package task

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/bizshuk/pm2/process"
	"github.com/bizshuk/pm2/workflow"
)

// selectApps prepares every app in an ecosystem file for registration and
// decides, per app, whether it registers paused.
//
// Policy, first match wins:
//   - Already registered — keeps the paused state it has in the daemon, so
//     re-applying a file never undoes a `pm2 task pause` or `resume`. Every
//     other field is updated from the file. Callers that want the optional
//     policy applied to every app (--follow-optional) pass an empty
//     registeredTasks.
//   - Required — starts active.
//   - Optional — registers paused unless all is set or the app is named in
//     with (matched on "name" or "namespace:name").
//
// The policy is applied uniformly to local and remote ecosystem files:
// `optional` is a property of the app, not of how the config was fetched.
//
// with holds only entries that name an app (see splitWith); an entry
// naming nothing at all is rejected earlier by unknownWith.
func selectApps(apps []process.AppConfig, all bool, with []string, registered registeredTasks) (selected, paused []process.AppConfig) {
	wanted := make(map[string]bool, len(with))
	for _, w := range with {
		w = strings.TrimSpace(w)
		if w != "" {
			wanted[w] = false // value tracks "was matched"
		}
	}

	for _, app := range apps {
		// Match before the Optional check so that naming a required app
		// is a harmless no-op rather than an "unknown app" error.
		named := false
		for _, key := range []string{app.Name, appSelectionKey(app)} {
			if _, ok := wanted[key]; ok {
				wanted[key] = true
				named = true
			}
		}

		existingPaused, existing := registered.pausedState(app)
		if existing {
			app.Paused = existingPaused
		} else {
			app.Paused = app.Optional && !all && !named
		}
		if app.Paused {
			paused = append(paused, app)
		}
		selected = append(selected, app)
	}

	return selected, paused
}

// splitWith divides the --with entries between the file's apps and its
// workflows, matched on "name" or "namespace:name". An entry naming both
// goes to both.
func splitWith(apps []process.AppConfig, workflows []workflow.Config, with []string) (appWith, wfWith []string) {
	for _, w := range with {
		w = strings.TrimSpace(w)
		if w == "" {
			continue
		}
		for _, app := range apps {
			if w == app.Name || w == appSelectionKey(app) {
				appWith = append(appWith, w)
				break
			}
		}
		for _, wf := range workflows {
			if w == wf.Name || w == wf.Key() {
				wfWith = append(wfWith, w)
				break
			}
		}
	}
	return appWith, wfWith
}

// unknownWith rejects a --with entry that names nothing in the file, so
// a typo does not quietly leave an app or a workflow paused.
func unknownWith(with, appWith, wfWith []string) error {
	known := make(map[string]bool, len(appWith)+len(wfWith))
	for _, w := range append(append([]string{}, appWith...), wfWith...) {
		known[w] = true
	}
	var unknown []string
	for _, w := range with {
		w = strings.TrimSpace(w)
		if w != "" && !known[w] {
			unknown = append(unknown, w)
		}
	}
	if len(unknown) > 0 {
		return fmt.Errorf("--with names no app or workflow in this ecosystem file: %s", strings.Join(unknown, ", "))
	}
	return nil
}

// selectWorkflows applies the optional policy to the file's workflows
// in place: an optional workflow registers paused
// unless all is set or with names it. Whether a workflow the daemon
// already holds keeps its own paused state is the daemon's decision
// (see registerWorkflows), because only it knows which ones exist.
func selectWorkflows(workflows []workflow.Config, all bool, with []string) {
	named := make(map[string]bool, len(with))
	for _, w := range with {
		named[w] = true
	}
	for i := range workflows {
		wf := &workflows[i]
		wf.Paused = wf.Optional && !all && !named[wf.Name] && !named[wf.Key()]
	}
}

func selectSingleApp(apps []process.AppConfig, choice string) (process.AppConfig, error) {
	if len(apps) == 0 {
		return process.AppConfig{}, fmt.Errorf("cannot select a single app: ecosystem has no apps")
	}

	choice = strings.TrimSpace(choice)
	if choice == "" {
		return process.AppConfig{}, fmt.Errorf("single app selection cannot be empty")
	}

	if number, err := strconv.Atoi(choice); err == nil {
		if number < 1 || number > len(apps) {
			return process.AppConfig{}, fmt.Errorf(
				"single app choice %q is out of range (1-%d)", choice, len(apps),
			)
		}
		app := apps[number-1]
		app.Paused = false
		return app, nil
	}

	var matches []process.AppConfig
	for _, app := range apps {
		if strings.Contains(choice, ":") {
			if appSelectionKey(app) == choice {
				matches = append(matches, app)
			}
			continue
		}
		if app.Name == choice {
			matches = append(matches, app)
		}
	}

	switch len(matches) {
	case 0:
		return process.AppConfig{}, fmt.Errorf("single app choice %q names no app in this ecosystem file", choice)
	case 1:
		matches[0].Paused = false
		return matches[0], nil
	default:
		return process.AppConfig{}, fmt.Errorf(
			"single app choice %q is ambiguous; use namespace:name or a number", choice,
		)
	}
}

func appSelectionKey(app process.AppConfig) string {
	if app.Namespace == "" {
		return app.Name
	}
	return app.Namespace + ":" + app.Name
}
