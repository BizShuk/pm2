package process

import (
	"path/filepath"
	"testing"
)

func TestAppConfigDefaults(t *testing.T) {
	if DefaultNamespace != "Default" {
		t.Fatalf("DefaultNamespace = %q, want Default", DefaultNamespace)
	}
	if DefaultInstances != 1 {
		t.Fatalf("DefaultInstances = %d, want 1", DefaultInstances)
	}
	if DefaultMaxRestarts != 15 {
		t.Fatalf("DefaultMaxRestarts = %d, want 15", DefaultMaxRestarts)
	}
}

func TestTaskLogPaths(t *testing.T) {
	root := filepath.Join("/home", "user", ".config", "pm2")
	cwd := filepath.Join("/home", "user", "projects", "voice")
	if want := filepath.Join("/home", "user", ".config", "voice", "logs"); TaskLogsDir(root, cwd, "") != want {
		t.Fatalf("TaskLogsDir() = %q, want %q", TaskLogsDir(root, cwd, ""), want)
	}
	// The task name is normalized into the filename, so a name with spaces
	// or capitals cannot produce a path the shell has to quote.
	if want := filepath.Join("/home", "user", ".config", "voice", "logs", "my-app.log"); TaskLogPath(root, cwd, "", "My App") != want {
		t.Fatalf("TaskLogPath() = %q, want %q", TaskLogPath(root, cwd, "", "My App"), want)
	}
	if want := filepath.Join("/home", "user", ".config", "voice", "logs", "my-app.err"); TaskErrPath(root, cwd, "", "My App") != want {
		t.Fatalf("TaskErrPath() = %q, want %q", TaskErrPath(root, cwd, "", "My App"), want)
	}
	// Empty or root cwd falls back to <root>/tasks/logs.
	if want := filepath.Join(root, "tasks", "logs"); TaskLogsDir(root, "", "") != want {
		t.Fatalf("TaskLogsDir(empty) = %q, want %q", TaskLogsDir(root, "", ""), want)
	}
	if want := filepath.Join(root, "tasks", "logs"); TaskLogsDir(root, "/", "") != want {
		t.Fatalf("TaskLogsDir(/) = %q, want %q", TaskLogsDir(root, "/", ""), want)
	}
	// ConfigFolder overrides cwd: relative name sits under ~/.config/<name>/logs,
	// absolute path writes to <path>/logs.
	if want := filepath.Join("/home", "user", ".config", "custom-app", "logs"); TaskLogsDir(root, cwd, "custom-app") != want {
		t.Fatalf("TaskLogsDir(relative configFolder) = %q, want %q", TaskLogsDir(root, cwd, "custom-app"), want)
	}
	absFolder := filepath.Join("/var", "log", "custom")
	if want := filepath.Join(absFolder, "logs"); TaskLogsDir(root, cwd, absFolder) != want {
		t.Fatalf("TaskLogsDir(abs configFolder) = %q, want %q", TaskLogsDir(root, cwd, absFolder), want)
	}
}

func TestNormalizeUsesSharedDefaults(t *testing.T) {
	app := AppConfig{Name: "My App"}
	app.Normalize("")

	if app.Namespace != DefaultNamespace {
		t.Fatalf("Namespace = %q, want %q", app.Namespace, DefaultNamespace)
	}
	if app.Instances != DefaultInstances {
		t.Fatalf("Instances = %d, want %d", app.Instances, DefaultInstances)
	}
	if app.MaxRestarts != DefaultMaxRestarts {
		t.Fatalf("MaxRestarts = %d, want %d", app.MaxRestarts, DefaultMaxRestarts)
	}
}
