package process

import "path/filepath"

const (
	// DefaultNamespace is assigned when an app does not declare a namespace.
	DefaultNamespace = "Default"
	// DefaultInstances is the fallback process instance count.
	DefaultInstances = 1
	// DefaultMaxRestarts is the fallback crash-restart limit.
	DefaultMaxRestarts = 15
)

// TaskLogsDir returns the directory a managed task logs into. When
// configFolder is set, an absolute path writes to <configFolder>/logs and a
// relative name writes to ~/.config/<configFolder>/logs (derived as a sibling
// of root, which is ~/.config/pm2). Otherwise it uses
// ~/.config/<cwd last folder>/logs when cwd has a folder name, falling back to
// <root>/tasks/logs when cwd is empty or root ("/").
func TaskLogsDir(root, cwd, configFolder string) string {
	if configFolder != "" {
		cleaned := filepath.Clean(configFolder)
		if filepath.IsAbs(cleaned) {
			return filepath.Join(cleaned, "logs")
		}
		if cleaned != "." && cleaned != string(filepath.Separator) {
			return filepath.Join(filepath.Dir(root), cleaned, "logs")
		}
	}
	if cwd != "" {
		if appDir := filepath.Base(filepath.Clean(cwd)); appDir != "" && appDir != "." && appDir != string(filepath.Separator) {
			return filepath.Join(filepath.Dir(root), appDir, "logs")
		}
	}
	return filepath.Join(root, "tasks", "logs")
}

// SocketPath returns the daemon's Unix socket under the state root's run/
// directory (runtime files, gosdk config layout); daemon.lock sits beside it. The
// CLI dials it, and the daemon hands it to every task it spawns
// ($PM2_SOCKET) so the task can raise an alert.
func SocketPath(root string) string {
	return filepath.Join(root, "run", "pm2.sock")
}

// TaskLogPath returns the stdout log path for a task.
func TaskLogPath(root, cwd, configFolder, name string) string {
	return filepath.Join(TaskLogsDir(root, cwd, configFolder), NormalizeName(name)+".log")
}

// TaskErrPath returns the stderr log path for a task.
func TaskErrPath(root, cwd, configFolder, name string) string {
	return filepath.Join(TaskLogsDir(root, cwd, configFolder), NormalizeName(name)+".err")
}
