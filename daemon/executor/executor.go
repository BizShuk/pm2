package executor

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/bizshuk/pm2/alert"

	"github.com/bizshuk/pm2/logfile"
	"github.com/bizshuk/pm2/model"
	"github.com/bizshuk/pm2/process"
	"github.com/fsnotify/fsnotify"
)

// stopTimeout is how long Stop waits for the process group to exit
// after SIGTERM before escalating to SIGKILL.
const stopTimeout = 5 * time.Second

// Executor encapsulates the OS-level operations for a single managed
// process: launch (fork+exec), watch (cmd.Wait), stop (signal+kill),
// file-watching (fsnotify).
//
// It does NOT hold any ProcessRegistry lock; state updates flow back
// to the caller via callbacks.
//
// Lock direction (Phase 4 invariant):
//   - The caller (Server) may invoke Executor methods while holding
//     the registry lock, because Executor holds NO lock during its
//     execution.
//   - Executor NEVER calls back into the registry — it only signals
//     via callbacks (onFileChanged / onExit / onStopping / onStopped).
//     The caller's callback implementations take the registry lock
//     internally (via ProcessRegistry.UpdateInfo) and never hold it
//     across any blocking call.
//
// LogPublisher receives unbuffered stdout/stderr writes from managed
// processes in real time. Implementations must not block.
type LogPublisher interface {
	Publish(namespace, name, stream string, data []byte)
}

type Executor struct {
	homeDir string
	logPub  LogPublisher
	environ func() []string
}

// NewExecutor returns a ready-to-use Executor rooted at homeDir
// (the daemon state directory used to resolve default log paths).
func NewExecutor(homeDir string) *Executor {
	return &Executor{homeDir: homeDir, environ: os.Environ}
}

// SetLogPublisher attaches a live log publisher to the Executor. Must be
// called before Start is invoked concurrently.
func (e *Executor) SetLogPublisher(pub LogPublisher) {
	e.logPub = pub
}

// SetEnviron replaces the source of the environment a task inherits (the
// daemon's own by default). It is read at each launch. Must be called
// before Start is invoked concurrently.
func (e *Executor) SetEnviron(environ func() []string) {
	e.environ = environ
}

// HomeDir returns the daemon state directory passed to NewExecutor.
// Tests use this to build paths under t.TempDir().
func (e *Executor) HomeDir() string { return e.homeDir }

// StartResult is the OS-side artifact bundle returned by Start. The
// caller stores these on its own ManagedProcess (or equivalent) and
// is responsible for closing the file handles / watcher at the right
// time (Start has already closed them on the failure paths).
//
// Fields:
//   - Cmd:     the started *exec.Cmd (Process.Pid populated after Start)
//     nil if req.Cron != "" and !req.CronTriggered (cron task)
//   - OutF:    opened logfile.Writer for stdout (caller passes to Watch)
//     nil if cron task
//   - ErrF:    opened logfile.Writer for stderr (caller passes to Watch)
//     nil if cron task
//   - Watcher: fsnotify.Watcher for the script file (caller passes to Watch)
//     nil if req.Watch == false OR cron task
//   - LogFile: resolved absolute path (always set)
//   - ErrFile: resolved absolute path (always set)
//   - CWD:     effective absolute execution folder (always set when the
//     daemon working directory can be resolved)
type StartResult struct {
	Cmd     *exec.Cmd
	OutF    io.WriteCloser
	ErrF    io.WriteCloser
	Watcher *fsnotify.Watcher
	LogFile string
	ErrFile string
	CWD     string
}

// Start resolves log paths, opens log files, builds the *exec.Cmd via
// BuildCommand, and starts the process. If req.Watch is true, also
// creates an fsnotify watcher whose debounced trigger fires onFileChanged.
//
// onFileChanged is the caller-supplied restart hook (the Server passes
// a closure that calls its restartByName). It may be nil if the caller
// does not want a hook attached — the watcher will still be created
// and events will still be logged, but no callback fires.
//
// Start does NOT add the process to any registry. The caller is
// responsible for building its ManagedProcess and registering it.
// Start does NOT spawn the Watch goroutine — the caller does that.
func (e *Executor) Start(req *model.AppStartReq, name string, onFileChanged func()) (*StartResult, error) {
	workDir := resolveWorkDir(req)
	logFile := process.TaskLogPath(e.homeDir, workDir, req.ConfigFolder, name)
	errFile := process.TaskErrPath(e.homeDir, workDir, req.ConfigFolder, name)

	if err := os.MkdirAll(process.TaskLogsDir(e.homeDir, workDir, req.ConfigFolder), 0o755); err != nil {
		return nil, fmt.Errorf("create task log directory: %w", err)
	}

	outF, err := logfile.Open(logFile)
	if err != nil {
		return nil, fmt.Errorf("open stdout log: %w", err)
	}
	errF, err := logfile.Open(errFile)
	if err != nil {
		_ = outF.Close()
		return nil, fmt.Errorf("open stderr log: %w", err)
	}

	isCronTask := req.Cron != "" && !req.CronTriggered
	isPaused := req.Paused
	if isCronTask || isPaused {
		// Cron task (idle between fires) and Paused entry (cron schedule
		// deliberately suspended — see regression test
		// TestPausedCronTaskSurvivesResurrect) both share the same
		// launch shape: no child to fork, no watch to wire up, but the
		// log file paths must still be present on mp.Info so `pm2 logs`
		// resolves them. Close outF/errF so they do not stay held
		// open while idle.
		outF.Close()
		errF.Close()
		return &StartResult{LogFile: logFile, ErrFile: errFile, CWD: workDir}, nil
	}

	ns := req.Namespace
	if ns == "" {
		ns = process.DefaultNamespace
	}

	var stdoutW, stderrW io.WriteCloser = outF, errF
	if e.logPub != nil {
		stdoutW = &tapWriteCloser{dst: outF, pub: e.logPub, ns: ns, name: name, stream: string(logfile.StreamStdout)}
		stderrW = &tapWriteCloser{dst: errF, pub: e.logPub, ns: ns, name: name, stream: string(logfile.StreamStderr)}
	}

	cmd := BuildCommand(req.Script, req.Args, e.environ(), req.Env, workDir)
	// The task's identity, so it can raise an alert without being told
	// its own name. Its run ID is not known yet (the registry assigns it
	// after the spawn); the daemon resolves it when an alert arrives.
	cmd.Env = append(cmd.Env, alert.Environ(ns+":"+name, "", process.SocketPath(e.homeDir))...)
	cmd.Stdout = stdoutW
	cmd.Stderr = stderrW

	if err := cmd.Start(); err != nil {
		_ = stdoutW.Close()
		_ = stderrW.Close()
		return nil, fmt.Errorf("start process: %w", err)
	}

	var watcher *fsnotify.Watcher
	if req.Watch {
		// NewFileWatcher returns (nil, nil) on fsnotify setup error;
		// log a warning but do NOT fail the launch — file watching is
		// a best-effort convenience, not a critical path.
		w, werr := NewFileWatcher(req.Script, onFileChanged)
		if werr != nil {
			slog.Info("file watcher create failed", "name", name, "err", werr)
		}
		watcher = w
	}

	return &StartResult{
		Cmd:     cmd,
		OutF:    stdoutW,
		ErrF:    stderrW,
		Watcher: watcher,
		LogFile: logFile,
		ErrFile: errFile,
		CWD:     workDir,
	}, nil
}

type tapWriteCloser struct {
	dst    io.WriteCloser
	pub    LogPublisher
	ns     string
	name   string
	stream string
}

func (w *tapWriteCloser) Write(p []byte) (int, error) {
	n, err := w.dst.Write(p)
	if n > 0 {
		w.pub.Publish(w.ns, w.name, w.stream, p[:n])
	}
	return n, err
}

func (w *tapWriteCloser) Close() error {
	return w.dst.Close()
}

func resolveWorkDir(req *model.AppStartReq) string {
	workDir := req.CWD
	if workDir == "" {
		workDir = filepath.Dir(req.ConfigFile)
	}
	if _, err := os.Stat(workDir); err == nil {
		if absDir, absErr := filepath.Abs(workDir); absErr == nil {
			return absDir
		}
		return workDir
	}

	// Preserve the existing fallback when a configured directory does not
	// exist, but make the inherited daemon cwd explicit so ProcessInfo and
	// `pm2 m` report the folder the child actually executes in.
	cwd, _ := os.Getwd()
	return cwd
}

// Watch blocks on cmd.Wait(), then:
//  1. Closes the log files (outF, errF) — required so the files do
//     not stay held open after the process exits.
//  2. Closes the watcher if non-nil.
//  3. Closes the done channel so Stop can unblock.
//  4. Calls onExit(ExitInfo) so the caller can update state, record
//     the outcome, and decide whether to auto-restart.
//
// Watch holds NO locks. The onExit callback may take whatever locks
// the caller wants; Watch does not care.
//
// Any of (cmd, outF, errF, watcher, done) may be nil (e.g. cron task
// where cmd is nil, or when no watch is configured) — Watch tolerates
// them. A nil cmd yields ExitInfo{Known: false}: there was no child,
// so there is no exit status, which is not the same as exiting 0.
func (e *Executor) Watch(
	cmd *exec.Cmd,
	outF, errF io.Closer,
	watcher *fsnotify.Watcher,
	done chan struct{},
	onExit func(ExitInfo),
) {
	var exit ExitInfo
	if cmd != nil {
		exit = ExitInfoFromWait(cmd.Wait())
	}
	if outF != nil {
		outF.Close()
	}
	if errF != nil {
		errF.Close()
	}
	if watcher != nil {
		_ = watcher.Close()
	}
	if done != nil {
		close(done)
	}
	if onExit != nil {
		onExit(exit)
	}
}

// Stop sends SIGTERM to the *whole process group* (negative pid =
// process group ID in kill(2)) so children of the bash leader are
// also killed. Waits up to stopTimeout for done, then escalates to SIGKILL.
//
// onStopping is called before any signal is sent (so the caller can
// set stopping=true + Status=StatusStopping). onStopped is called
// after the process is fully gone (so the caller can set
// Status=StatusStopped + PID=0). If cmd is nil or cmd.Process is nil
// (e.g. cron task), Stop returns after invoking both callbacks.
//
// Stop holds NO registry lock. The onStopping/onStopped callbacks
// may take whatever locks the caller wants.
func (e *Executor) Stop(
	cmd *exec.Cmd,
	done <-chan struct{},
	onStopping func(),
	onStopped func(),
) error {
	if onStopping != nil {
		onStopping()
	}

	if cmd != nil && cmd.Process != nil {
		pid := cmd.Process.Pid
		// Process-group kill (see BuildCommand: Setpgid: true on every
		// spawn). ESRCH = group already gone.
		if err := syscall.Kill(-pid, syscall.SIGTERM); err != nil {
			if !errors.Is(err, syscall.ESRCH) {
				_ = cmd.Process.Kill()
			}
		}

		// Wait with timeout, then escalate to the process group.
		if done != nil {
			select {
			case <-done:
			case <-time.After(stopTimeout):
				if cmd != nil && cmd.Process != nil {
					_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
				}
			}
		}
	}

	if onStopped != nil {
		onStopped()
	}
	return nil
}
