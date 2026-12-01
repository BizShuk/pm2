package wizard

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bizshuk/pm2/config"
	"github.com/bizshuk/pm2/hook"
	"github.com/bizshuk/pm2/process"
	"github.com/bizshuk/pm2/workflow"
)

// appAnswers is one full askOneApp sequence taking every default, plus
// the "add another app?" refusal that ends the app block.
var appAnswers = append(make([]string, 12), "n")

func collectWith(t *testing.T, lines []string) (Ecosystem, string) {
	t.Helper()
	var out bytes.Buffer
	doc, err := collectAnswers(strings.NewReader(strings.Join(lines, "\n")+"\n"), &out)
	if err != nil {
		t.Fatalf("collectAnswers: %v\n%s", err, out.String())
	}
	return doc, out.String()
}

// TestCollectAnswersSubtasks walks the whole task-with-subtasks block.
func TestCollectAnswersSubtasks(t *testing.T) {
	lines := append(append([]string{}, appAnswers...),
		"y",         // add a task with subtasks
		"Test_CI",   // namespace
		"build",     // purpose
		"0 3 * * *", // cron
		"30m",       // timeout
		"",          // cwd
		"y",         // watch
		"",          // env
		"1",         // optional → yes
		"unit",      // subtask name
		"npm",       // script
		"test -q",   // args
		"",          // subtask env
		"",          // subtask cwd
		"5m",        // subtask timeout
		"y",         // add another subtask
		"ship",      // subtask name
		"./ship.sh", // script
		"", "", "", "",
		"n", // add another subtask
		"n", // add another task with subtasks
	)

	doc, out := collectWith(t, lines)
	if len(doc.Workflows) != 1 {
		t.Fatalf("expected 1 task with subtasks, got %d\n%s", len(doc.Workflows), out)
	}
	wf := doc.Workflows[0]
	if wf.Key() != "Test_CI:Build - Daily" || !wf.Watch || !wf.Optional || wf.Timeout != "30m" {
		t.Errorf("task: key=%q watch=%v optional=%v timeout=%q", wf.Key(), wf.Watch, wf.Optional, wf.Timeout)
	}
	if len(wf.Stages) != 2 {
		t.Fatalf("expected 2 subtasks, got %d\n%s", len(wf.Stages), out)
	}
	unit := wf.Stages[0]
	if unit.Script != "npm" || strings.Join(unit.Args, " ") != "test -q" || unit.Timeout != "5m" {
		t.Errorf("subtask 1 = %+v", unit)
	}
	if err := validateDocument(doc); err != nil {
		t.Errorf("collected document must validate: %v", err)
	}
}

// TestSubtaskRequiresAScript: a subtask with nothing to run is refused
// while the user can still answer.
func TestSubtaskRequiresAScript(t *testing.T) {
	lines := append(append([]string{}, appAnswers...),
		"y", "", "", "", "", "", "", "", "",
		"empty", "", "", "", "",
	)
	var out bytes.Buffer
	_, err := collectAnswers(strings.NewReader(strings.Join(lines, "\n")+"\n"), &out)
	if err == nil || !strings.Contains(err.Error(), "script is required") {
		t.Errorf("want an error naming the missing script, got: %v\n%s", err, out.String())
	}
}

// TestRenderedTaskReloads is the round trip that matters: what the
// wizard writes must be what config.Load accepts, in both formats —
// nested groups and the nil-versus-empty depends_on included.
func TestRenderedTaskReloads(t *testing.T) {
	doc := Ecosystem{
		Apps: []process.AppConfig{DefaultApp()},
		Workflows: []workflow.Config{{
			Namespace: "Test_CI",
			Name:      "Build - Daily",
			Cron:      "0 3 * * *",
			Timeout:   "30m",
			Env:       map[string]string{"Test_CI": "1"},
			Stages: []workflow.Stage{
				{Name: "unit", Script: "npm", Args: []string{"test"}, Timeout: "5m"},
				{Name: "checks", Subtasks: []workflow.Stage{
					{Name: "lint", Script: "make lint", DependsOn: []string{}},
					{Name: "vet", Script: "make vet", DependsOn: []string{}},
				}},
				{Name: "ship", Script: "make ship", ContinueOnError: []string{"checks"}},
			},
		}},
	}

	for _, tc := range []struct{ format, file string }{
		{FormatJS, "ecosystem.config.js"},
		{FormatJSON, "ecosystem.config.json"},
	} {
		data, err := renderEcosystem(doc, tc.format)
		if err != nil {
			t.Fatalf("%s: render: %v", tc.format, err)
		}
		if strings.Contains(string(data), "workflows") {
			t.Errorf("%s: a task with subtasks belongs in apps:\n%s", tc.format, data)
		}
		path := filepath.Join(t.TempDir(), tc.file)
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatalf("%s: write: %v", tc.format, err)
		}
		cfg, err := config.Load(path)
		if err != nil {
			t.Fatalf("%s: reload: %v\n%s", tc.format, err, data)
		}
		if len(cfg.Apps) != 1 || len(cfg.Workflows) != 1 {
			t.Fatalf("%s: want 1 + 1 tasks, got %d + %d\n%s", tc.format, len(cfg.Apps), len(cfg.Workflows), data)
		}
		got := cfg.Workflows[0]
		if got.Key() != "Test_CI:Build - Daily" || got.Cron != "0 3 * * *" || got.Timeout != "30m" {
			t.Errorf("%s: key/cron/timeout = %q/%q/%q", tc.format, got.Key(), got.Cron, got.Timeout)
		}
		if len(got.Stages) != 3 || len(got.Stages[1].Subtasks) != 2 {
			t.Fatalf("%s: tree did not survive: %+v", tc.format, got.Stages)
		}
		if got.Stages[2].DependsOn != nil {
			t.Errorf("%s: implicit depends_on must stay absent, got %#v", tc.format, got.Stages[2].DependsOn)
		}
		if lint := got.Stages[1].Subtasks[0]; lint.DependsOn == nil || len(lint.DependsOn) != 0 {
			t.Errorf("%s: root subtask depends_on = %#v", tc.format, lint.DependsOn)
		}
		if strings.Join(got.Stages[2].ContinueOnError, ",") != "checks" {
			t.Errorf("%s: continue_on_error = %#v", tc.format, got.Stages[2].ContinueOnError)
		}
	}
}

// TestRenderedWorkflowOmitsRuntimeFields pins the same boundary
// daemon/web's taskView pins: BaseEnv is a snapshot of the operator's
// shell, and it must never reach a file people commit.
func TestRenderedWorkflowOmitsRuntimeFields(t *testing.T) {
	doc := Ecosystem{Workflows: []workflow.Config{{
		Namespace:  "Test_CI",
		Name:       "Build - Daily",
		ConfigFile: "/tmp/other/ecosystem.config.js",
		BaseEnv:    []string{"AWS_SECRET_ACCESS_KEY=hunter2"},
		Stages:     []workflow.Stage{{Name: "unit", Script: "make"}},
	}}}

	js := renderEcosystemJS(doc)
	jsonOut, err := renderEcosystemJSON(doc)
	if err != nil {
		t.Fatalf("renderEcosystemJSON: %v", err)
	}
	for _, leak := range []string{"hunter2", "base_env", "config_file"} {
		if strings.Contains(js, leak) || strings.Contains(jsonOut, leak) {
			t.Errorf("output leaks %q:\n%s\n%s", leak, js, jsonOut)
		}
	}
}

// TestMergeDocumentsKeepsWorkflowsByKey: tasks with subtasks merge by
// the daemon's identity, so two sharing a name in different namespaces
// both survive.
func TestMergeDocumentsKeepsWorkflowsByKey(t *testing.T) {
	mk := func(namespace, name string) workflow.Config {
		return workflow.Config{Namespace: namespace, Name: name, Stages: []workflow.Stage{{Name: "s", Script: "true"}}}
	}
	existing := Ecosystem{Workflows: []workflow.Config{mk("Test_CI", "Build - Daily")}}
	incoming := Ecosystem{Workflows: []workflow.Config{mk("Test_CI", "Build - Daily"), mk("Test_Nightly", "Build - Daily")}}

	merged, counts := mergeDocuments(existing, incoming)
	if counts.workflowsSkipped != 1 || len(merged.Workflows) != 2 || merged.Workflows[1].Key() != "Test_Nightly:Build - Daily" {
		t.Errorf("merge: skipped=%d got %+v", counts.workflowsSkipped, merged.Workflows)
	}
}

// TestWriteEcosystemFileRejectsCycle proves the wizard refuses to write
// a file it already knows pm2 apply will reject — and writes nothing.
func TestWriteEcosystemFileRejectsCycle(t *testing.T) {
	output := filepath.Join(t.TempDir(), "ecosystem.config.js")
	doc := Ecosystem{Workflows: []workflow.Config{{Namespace: "Test_CI", Name: "Loop - Daily", Stages: []workflow.Stage{
		{Name: "a", Script: "x", DependsOn: []string{"b"}},
		{Name: "b", Script: "x"},
	}}}}
	ctx := WizardContext{In: strings.NewReader(""), Out: &bytes.Buffer{}, ErrOut: &bytes.Buffer{}, YesAll: true}

	err := WriteEcosystemFile(ctx, doc, WriteOptions{Output: output})
	if err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("want a cycle error, got %v", err)
	}
	if _, statErr := os.Stat(output); !os.IsNotExist(statErr) {
		t.Errorf("invalid document was written anyway: %v", statErr)
	}
}

// TestRenderedHooksReload: hooks are user-authored configuration, so a
// rendered file must reload with them intact in both formats.
func TestRenderedHooksReload(t *testing.T) {
	doc := Ecosystem{
		Apps: []process.AppConfig{{Name: "Backup - Daily", Namespace: "Default", Script: "true", Instances: 1, Cron: "0 3 * * *",
			Hooks: hook.Commands{hook.PhaseFailed: {"./page.sh", "echo \"x\""}}}},
		Workflows: []workflow.Config{{Name: "ETL - Daily", Namespace: "Default",
			Hooks:  hook.Commands{hook.PhaseEnd: {"echo done"}},
			Stages: []workflow.Stage{{Name: "a", Script: "true"}}}},
	}
	for _, format := range []struct {
		ext    string
		render func(Ecosystem) string
	}{{".js", renderEcosystemJS}, {".json", func(d Ecosystem) string { s, _ := renderEcosystemJSON(d); return s }}} {
		path := filepath.Join(t.TempDir(), "ecosystem.config"+format.ext)
		if err := os.WriteFile(path, []byte(format.render(doc)), 0o644); err != nil {
			t.Fatal(err)
		}
		cfg, err := config.Load(path)
		if err != nil {
			t.Fatalf("%s: reload: %v", format.ext, err)
		}
		if got := cfg.Apps[0].Hooks[hook.PhaseFailed]; len(got) != 2 || got[1] != `echo "x"` {
			t.Errorf("%s: app hooks: %v", format.ext, cfg.Apps[0].Hooks)
		}
		if got := cfg.Workflows[0].Hooks[hook.PhaseEnd]; len(got) != 1 {
			t.Errorf("%s: task hooks: %v", format.ext, cfg.Workflows[0].Hooks)
		}
	}
}
