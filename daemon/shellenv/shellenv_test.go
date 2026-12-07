package shellenv

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func writeProfile(t *testing.T, home, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(home, ".bash_profile"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestEnvironReadsInteractiveProfile: exports behind the usual
// "return unless interactive" guard are found, and output the profile
// prints or multi-line values do not corrupt the result.
func TestEnvironReadsInteractiveProfile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SHELL", "/bin/bash")
	writeProfile(t, home, "echo NOISE=1\ncase $- in *i*) ;; *) return;; esac\nexport PM2_T_TOKEN=$'a\\nb'\n")

	env := New().Environ()
	if !slices.Contains(env, "PM2_T_TOKEN=a\nb") {
		t.Error("profile export missing")
	}
	if slices.Contains(env, "NOISE=1") {
		t.Error("profile output read as a variable")
	}
}

// TestEnvironPicksUpRotatedCredential: once the cache expires a changed
// profile is read again, with no daemon restart.
func TestEnvironPicksUpRotatedCredential(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SHELL", "/bin/bash")
	writeProfile(t, home, "export PM2_T_TOKEN=old\n")
	s := New()
	s.Environ()

	writeProfile(t, home, "export PM2_T_TOKEN=new\n")
	if !slices.Contains(s.Environ(), "PM2_T_TOKEN=old") {
		t.Error("cache not used within its TTL")
	}
	s.asOf = time.Now().Add(-cacheTTL)
	if !slices.Contains(s.Environ(), "PM2_T_TOKEN=new") {
		t.Error("rotated value not read after the TTL")
	}
}

func TestEnvironFallsBackToDaemonEnvironment(t *testing.T) {
	t.Setenv("SHELL", "/nonexistent/shell")
	t.Setenv("PM2_T_DAEMON", "yes")
	if !slices.Contains(New().Environ(), "PM2_T_DAEMON=yes") {
		t.Error("a broken shell must fall back to the daemon's environment")
	}
}
