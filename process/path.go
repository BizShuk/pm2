package process

import (
	"os"
	"path/filepath"
	"strings"
)

// NormalizeName returns a filesystem-safe form of a process name for
// use as a path component: lowercased with spaces rewritten to hyphens.
// It names a task's log files (e.g. process "My App" → "my-app" →
// ~/.config/pm2/tasks/logs/my-app.log).
func NormalizeName(name string) string {
	return strings.ToLower(strings.ReplaceAll(name, " ", "-"))
}

// ResolveScriptPath resolves a possibly-relative script path against
// baseDir. Absolute paths pass through unchanged. A bare command that is
// not a file in baseDir (e.g. "go") is kept exactly as declared: the
// spawned `bash -c` resolves it through the task's own PATH at launch,
// so the stored script — and therefore task identity — never depends on
// which binary the applying shell's PATH happened to find first. Lives
// in the process package so the AppConfig normalizer can call it
// without creating an import cycle.
func ResolveScriptPath(baseDir, script string) string {
	if script == "" || filepath.IsAbs(script) {
		return script
	}
	if filepath.Base(script) != script || strings.Contains(script, "/") || strings.Contains(script, string(filepath.Separator)) {
		return filepath.Join(baseDir, script)
	}
	targetPath := filepath.Join(baseDir, script)
	if _, err := os.Stat(targetPath); err == nil {
		return targetPath
	}
	return script
}
