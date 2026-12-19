package process

import (
	"path/filepath"
	"strings"
)

// NormalizeName returns a filesystem-safe form of a process name for
// use as a path component: lowercased with spaces rewritten to hyphens.
// It names a task's log files (e.g. process "My App" → "my-app" →
// ~/.config/<cwd-last-folder>/logs/my-app.log).
func NormalizeName(name string) string {
	return strings.ToLower(strings.ReplaceAll(name, " ", "-"))
}

// ResolveScriptPath resolves only a "./"-prefixed script against baseDir
// (the ecosystem file's directory). Everything else — an absolute path,
// "~/...", a bare command such as "go", or "bin/x" — is kept exactly as
// declared and left to the spawned `bash -c`, which expands "~" and looks
// bare commands up through the task's own PATH at launch. The stored
// script, and therefore task identity, never depends on the applying
// shell. Lives in the process package so the AppConfig normalizer can
// call it without creating an import cycle.
func ResolveScriptPath(baseDir, script string) string {
	if strings.HasPrefix(script, "./") {
		return filepath.Join(baseDir, script)
	}
	return script
}
