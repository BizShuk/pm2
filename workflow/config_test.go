package workflow

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestStageKindIsScriptOrGroup(t *testing.T) {
	tests := []struct {
		name  string
		stage Stage
		want  StageKind
	}{
		{"script", Stage{Script: "./run.sh"}, StageScript},
		{"group", Stage{Subtasks: []Stage{{Script: "x"}}}, StageGroup},
		{"none", Stage{}, ""},
		{"both", Stage{Script: "./x", Subtasks: []Stage{{Script: "x"}}}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.stage.Kind(); got != tt.want {
				t.Errorf("want %q, got %q", tt.want, got)
			}
		})
	}
}

// TestSupervisionFieldsRejectedOnSubtask: a subtask is a one-shot
// execution, so cron, cron_restart, max_restarts, instances, and watch
// cannot take effect on one — a load error, never a silent no-op.
func TestSupervisionFieldsRejectedOnSubtask(t *testing.T) {
	for _, key := range []string{"cron", "cron_restart", "max_restarts", "instances", "watch", "task", "workflow"} {
		t.Run(key, func(t *testing.T) {
			raw := `{"name":"nightly","` + key + `":"x","script":"true"}`
			var st Stage
			err := json.Unmarshal([]byte(raw), &st)
			if err == nil || !strings.Contains(err.Error(), key) || !strings.Contains(err.Error(), `"nightly"`) {
				t.Errorf("want an error naming %q and the subtask, got %v", key, err)
			}
		})
	}
	var ok Stage
	if err := json.Unmarshal([]byte(`{"name":"a","script":"x","depends_on":[],"paused":true}`), &ok); err != nil {
		t.Errorf("a subtask's own fields must load: %v", err)
	}
}

// TestGroupIsAPureContainer: a subtask with subtasks has no command, so
// a field that configures one is rejected.
func TestGroupIsAPureContainer(t *testing.T) {
	child := []Stage{{Name: "c", Script: "true"}}
	tests := []struct {
		name  string
		stage Stage
		want  string
	}{
		{"script and subtasks", Stage{Name: "g", Script: "x", Subtasks: child}, "mutually exclusive"},
		{"args", Stage{Name: "g", Args: []string{"-x"}, Subtasks: child}, "args"},
		{"env", Stage{Name: "g", Env: map[string]string{"A": "1"}, Subtasks: child}, "env"},
		{"cwd", Stage{Name: "g", CWD: "/tmp", Subtasks: child}, "cwd"},
		{"timeout", Stage{Name: "g", Timeout: "1m", Subtasks: child}, "timeout"},
		{"neither", Stage{Name: "g"}, "either script or subtasks"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := Config{Namespace: "ci", Name: "w", Stages: []Stage{tt.stage}}
			err := cfg.Validate()
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("want message containing %q, got %v", tt.want, err)
			}
		})
	}
}

func TestValidateRejectsStructuralProblems(t *testing.T) {
	tests := []struct {
		name string
		cfg  Config
		want string
	}{
		{"unnamed task", Config{Namespace: "ci", Stages: []Stage{{Name: "a", Script: "./x"}}}, "name is required"},
		{"no subtasks", Config{Namespace: "ci", Name: "w"}, "at least one subtask"},
		{"slash in task name", Config{Namespace: "ci", Name: "a/b", Stages: []Stage{{Name: "a", Script: "x"}}}, "must not contain"},
		{"slash in subtask name", Config{Namespace: "ci", Name: "w", Stages: []Stage{{Name: "a/b", Script: "x"}}}, "must not contain"},
		{"duplicate names", Config{Namespace: "ci", Name: "w", Stages: []Stage{
			{Name: "build", Script: "./a"}, {Name: "build", Script: "./b"},
		}}, "repeats the name"},
		{"duplicate names in a group", Config{Namespace: "ci", Name: "w", Stages: []Stage{
			{Name: "g", Subtasks: []Stage{{Name: "x", Script: "a"}, {Name: "x", Script: "b"}}},
		}}, `"g/x"`},
		{"bad task timeout", Config{Namespace: "ci", Name: "w", Timeout: "30 minutes", Stages: []Stage{{Name: "a", Script: "./x"}}}, "timeout"},
		{"bad subtask timeout", Config{Namespace: "ci", Name: "w", Stages: []Stage{{Name: "a", Script: "./x", Timeout: "soon"}}}, "timeout"},
		{"dependency outside the siblings", Config{Namespace: "ci", Name: "w", Stages: []Stage{
			{Name: "a", Script: "x"},
			{Name: "g", Subtasks: []Stage{{Name: "b", Script: "x", DependsOn: []string{"a"}}}},
		}}, "not a sibling"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.cfg.Validate()
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("want message containing %q, got %v", tt.want, err)
			}
		})
	}
}

func TestValidateAcceptsANestedTask(t *testing.T) {
	cfg := Config{
		Namespace: "ci", Name: "nightly", Timeout: "30m",
		Stages: []Stage{
			{Name: "pull", Script: "./pull.sh", Args: []string{"--ff-only"}},
			{Name: "test", Subtasks: []Stage{
				{Name: "unit", Script: "go test", DependsOn: []string{}},
				{Name: "lint", Script: "golangci-lint run", DependsOn: []string{}},
			}},
			{Name: "ship", Script: "./ship.sh", Timeout: "5m"},
		},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("want valid, got %v", err)
	}
}

func TestNormalizeDefaults(t *testing.T) {
	base := t.TempDir()
	cfg := Config{Name: "w", Stages: []Stage{
		{Script: "./a"},
		{Subtasks: []Stage{{Script: "./b"}}},
	}}
	cfg.Normalize(base)

	if cfg.Namespace != DefaultNamespace || cfg.CWD != base {
		t.Errorf("namespace/cwd: got %q, %q", cfg.Namespace, cfg.CWD)
	}
	if cfg.Stages[0].Name != "subtask-1" || cfg.Stages[1].Name != "subtask-2" ||
		cfg.Stages[1].Subtasks[0].Name != "subtask-1" {
		t.Errorf("subtask names: got %+v", cfg.Stages)
	}
	if want := filepath.Join(base, "a"); cfg.Stages[0].Script != want || cfg.Stages[0].CWD != base {
		t.Errorf("script subtask: got %+v", cfg.Stages[0])
	}
	if cfg.Stages[1].CWD != "" {
		t.Errorf("a group gets no cwd of its own, got %q", cfg.Stages[1].CWD)
	}
	if nested := cfg.Stages[1].Subtasks[0]; nested.CWD != base || nested.Script != filepath.Join(base, "b") {
		t.Errorf("nested script subtask: got %+v", nested)
	}
	unnamed := Config{Stages: []Stage{{Script: "./a"}}}
	unnamed.Normalize(base)
	if unnamed.Name != "" {
		t.Errorf("Normalize must not invent a task name, got %q", unnamed.Name)
	}
}

func TestTimeoutDurationFallsBackToTask(t *testing.T) {
	cfg := Config{Timeout: "30m"}
	if got := cfg.TimeoutDuration(Stage{}); got.String() != "30m0s" {
		t.Errorf("inherit: want 30m0s, got %s", got)
	}
	if got := cfg.TimeoutDuration(Stage{Timeout: "5s"}); got.String() != "5s" {
		t.Errorf("override: want 5s, got %s", got)
	}
}

func TestValidateAllRejectsDuplicateKeys(t *testing.T) {
	cfgs := []Config{
		{Namespace: "ci", Name: "w", ConfigFile: "a.js", Stages: []Stage{{Name: "s", Script: "./x"}}},
		{Namespace: "ci", Name: "w", ConfigFile: "b.js", Stages: []Stage{{Name: "s", Script: "./y"}}},
	}
	if err := ValidateAll(cfgs); err == nil || !strings.Contains(err.Error(), "declared twice") {
		t.Errorf("want a duplicate-key error, got %v", err)
	}
}

func TestParseAndSplitRef(t *testing.T) {
	if c, n := ParseKey("ci:nightly"); c != "ci" || n != "nightly" {
		t.Errorf("qualified: got (%q, %q)", c, n)
	}
	if top, path := SplitRef("ci:build/test/unit"); top != "ci:build" || path != "test/unit" {
		t.Errorf("subtask ref: got (%q, %q)", top, path)
	}
	if top, path := SplitRef("build"); top != "build" || path != "" {
		t.Errorf("task ref: got (%q, %q)", top, path)
	}
}
