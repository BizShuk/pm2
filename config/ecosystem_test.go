package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bizshuk/pm2/process"
)

func TestResolveScriptPath(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "pm2-test")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	// Test 1: Absolute path should remain unchanged
	absPath := "/usr/bin/node"
	res := process.ResolveScriptPath(tempDir, absPath)
	if res != absPath {
		t.Errorf("Expected %q, got %q", absPath, res)
	}

	// Test 2: Script path with separator should be resolved to absolute path
	relPath := "./bin/server"
	expectedAbs := filepath.Join(tempDir, relPath)
	res = process.ResolveScriptPath(tempDir, relPath)
	if res != expectedAbs {
		t.Errorf("Expected %q, got %q", expectedAbs, res)
	}

	// Every non-"./" script is kept as declared, even when a file of
	// that name exists in baseDir: bash resolves it at launch.
	if err := os.WriteFile(filepath.Join(tempDir, "run.sh"), nil, 0o755); err != nil {
		t.Fatalf("failed to create dummy script: %v", err)
	}
	for _, s := range []string{"run.sh", "bin/run.sh", "~/bin/run.sh", "go", "nonexistentcommand12345"} {
		if res := process.ResolveScriptPath(tempDir, s); res != s {
			t.Errorf("%q: expected unchanged, got %q", s, res)
		}
	}
}

// TestLoadOptionalField pins the `optional` install-policy flag across
// both loader paths. The .js path crosses the goja boundary
// (exports -> JSON -> AppConfig), so a missing json tag would silently
// drop the field and make every optional app install by default.
func TestLoadOptionalField(t *testing.T) {
	dir := t.TempDir()

	jsPath := filepath.Join(dir, "ecosystem.config.js")
	js := `module.exports = { apps: [
    { name: "Daily Report - Daily", script: "/bin/echo" },
    { name: "Agent Planner - On Demand", script: "/bin/echo", optional: true }
] };`
	if err := os.WriteFile(jsPath, []byte(js), 0o644); err != nil {
		t.Fatal(err)
	}

	jsonPath := filepath.Join(dir, "ecosystem.config.json")
	jsonSrc := `{"apps":[
    {"name":"Daily Report - Daily","script":"/bin/echo"},
    {"name":"Agent Planner - On Demand","script":"/bin/echo","optional":true}
]}`
	if err := os.WriteFile(jsonPath, []byte(jsonSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{jsPath, jsonPath} {
		cfg, err := Load(path)
		if err != nil {
			t.Fatalf("Load(%s): %v", filepath.Base(path), err)
		}
		if len(cfg.Apps) != 2 {
			t.Fatalf("%s: got %d apps, want 2", filepath.Base(path), len(cfg.Apps))
		}
		if cfg.Apps[0].Optional {
			t.Errorf("%s: daily-report should default to required", filepath.Base(path))
		}
		if !cfg.Apps[1].Optional {
			t.Errorf("%s: planner should be optional", filepath.Base(path))
		}
		for _, app := range cfg.Apps {
			if app.CWD != dir {
				t.Errorf("%s: %s CWD = %q, want config directory %q",
					filepath.Base(path), app.Name, app.CWD, dir)
			}
		}
	}
}

// --- tasks with subtasks ---------------------------------------------

const treeFixtureJS = `module.exports = {
    apps: [
        { name: "Pm2 Api - Always", script: "./bin/api" },
        {
            name: "Ci Nightly - Daily",
            namespace: "Test_CI",
            cron: "0 2 * * *",
            timeout: "30m",
            env: { CI: "1" },
            subtasks: [
                { name: "pull", script: "./scripts/pull.sh", args: ["--ff-only"] },
                { name: "test", subtasks: [
                    { name: "unit", script: "go test ./...", depends_on: [] },
                    { name: "lint", script: "./scripts/lint.sh", depends_on: [] }
                ] },
                { name: "ship", script: "./scripts/push.sh", continue_on_error: ["test"] }
            ]
        }
    ]
};`

const treeFixtureJSON = `{
    "apps": [
        { "name": "Pm2 Api - Always", "script": "./bin/api" },
        {
            "name": "Ci Nightly - Daily",
            "namespace": "Test_CI",
            "cron": "0 2 * * *",
            "timeout": "30m",
            "env": { "CI": "1" },
            "subtasks": [
                { "name": "pull", "script": "./scripts/pull.sh", "args": ["--ff-only"] },
                { "name": "test", "subtasks": [
                    { "name": "unit", "script": "go test ./...", "depends_on": [] },
                    { "name": "lint", "script": "./scripts/lint.sh", "depends_on": [] }
                ] },
                { "name": "ship", "script": "./scripts/push.sh", "continue_on_error": ["test"] }
            ]
        }
    ]
}`

func writeFixture(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return path
}

// TestTasksLoadIdenticallyFromJSAndJSON keeps the two loaders converged.
func TestTasksLoadIdenticallyFromJSAndJSON(t *testing.T) {
	dir := t.TempDir()
	fromJS, err := Load(writeFixture(t, dir, "ecosystem.config.js", treeFixtureJS))
	if err != nil {
		t.Fatalf("load js: %v", err)
	}
	fromJSON, err := Load(writeFixture(t, dir, "ecosystem.config.json", treeFixtureJSON))
	if err != nil {
		t.Fatalf("load json: %v", err)
	}
	for i := range fromJS.Workflows {
		fromJS.Workflows[i].ConfigFile = ""
	}
	for i := range fromJSON.Workflows {
		fromJSON.Workflows[i].ConfigFile = ""
	}
	if !reflect.DeepEqual(fromJS.Workflows, fromJSON.Workflows) {
		t.Errorf("loaders drifted:\n  js:   %#v\n  json: %#v", fromJS.Workflows, fromJSON.Workflows)
	}
}

// TestAppsEntriesAreSortedByKind: one apps: list, two kinds — an entry
// with subtasks is a task that runs them, normalized at every depth.
func TestAppsEntriesAreSortedByKind(t *testing.T) {
	dir := t.TempDir()
	path := writeFixture(t, dir, "ecosystem.config.js", treeFixtureJS)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(cfg.Apps) != 1 || len(cfg.Workflows) != 1 {
		t.Fatalf("want 1 script task and 1 task with subtasks, got %d and %d", len(cfg.Apps), len(cfg.Workflows))
	}
	nightly := cfg.Workflows[0]
	if nightly.Key() != "Test_CI:Ci Nightly - Daily" || nightly.ConfigFile != path || nightly.CWD != dir {
		t.Errorf("task: got key=%q file=%q cwd=%q", nightly.Key(), nightly.ConfigFile, nightly.CWD)
	}
	if want := filepath.Join(dir, "scripts/pull.sh"); nightly.Stages[0].Script != want {
		t.Errorf("script path: want %q, got %q", want, nightly.Stages[0].Script)
	}
	if want := filepath.Join(dir, "scripts/lint.sh"); nightly.Stages[1].Subtasks[1].Script != want {
		t.Errorf("nested script path: want %q, got %q", want, nightly.Stages[1].Subtasks[1].Script)
	}
}

// TestInvalidTreeFailsAtLoad: a malformed subtask, a supervision field
// where it cannot take effect, or the old workflows: block must break
// `pm2 apply`, not the run that happens hours later.
func TestInvalidTreeFailsAtLoad(t *testing.T) {
	tests := []struct {
		name, body, want string
	}{
		{"cron on a subtask", `{ name: "Pm2 W - Daily", subtasks: [{ name: "s", script: "x", cron: "* * * * *" }] }`, "cron cannot be set on a subtask"},
		{"script on a task with subtasks", `{ name: "Pm2 W - Daily", script: "x", subtasks: [{ name: "s", script: "x" }] }`, "script cannot be set on a task with subtasks"},
		{"max_restarts on a task with subtasks", `{ name: "Pm2 W - Daily", max_restarts: 3, subtasks: [{ name: "s", script: "x" }] }`, "max_restarts"},
		{"a group with a script", `{ name: "Pm2 W - Daily", subtasks: [{ name: "g", script: "x", subtasks: [{ name: "s", script: "x" }] }] }`, "mutually exclusive"},
		{"slash in a name", `{ name: "W/x - Daily", subtasks: [{ name: "s", script: "x" }] }`, "must not contain"},
		{"depends_on on a script task", `{ name: "Pm2 W - Daily", script: "x", depends_on: [] }`, "depends_on only applies to a subtask"},
		{"key shared with a script task", `{ name: "Pm2 W - Daily", script: "x" }, { name: "Pm2 W - Daily", subtasks: [{ name: "s", script: "x" }] }`, "declared twice"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeFixture(t, t.TempDir(), "ecosystem.config.js", "module.exports = { apps: ["+tt.body+"] };")
			if _, err := Load(path); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("want an error containing %q, got %v", tt.want, err)
			}
		})
	}
	path := writeFixture(t, t.TempDir(), "ecosystem.config.js", `module.exports = { workflows: [{ name: "x" }] };`)
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "workflows: block is gone") {
		t.Errorf("the old block must be refused with a pointer to the new shape, got %v", err)
	}
}

// TestAppsOnlyConfigUnchanged: a file of script tasks loads exactly as
// it always did.
func TestAppsOnlyConfigUnchanged(t *testing.T) {
	dir := t.TempDir()
	path := writeFixture(t, dir, "ecosystem.config.js",
		`module.exports = { apps: [{ name: "Pm2 Api - Always", script: "./bin/api" }] };`)

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(cfg.Apps) != 1 || cfg.Apps[0].Name != "Pm2 Api - Always" {
		t.Errorf("apps: got %#v", cfg.Apps)
	}
	if cfg.Workflows != nil {
		t.Errorf("no task with subtasks declared should stay nil, got %#v", cfg.Workflows)
	}
}
