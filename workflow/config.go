package workflow

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/bizshuk/pm2/hook"
	"github.com/bizshuk/pm2/process"
)

// DefaultNamespace is the namespace of a task that declares none. It is
// the process default itself, not a copy: a task with subtasks and a
// task with a script share one namespace space.
const DefaultNamespace = process.DefaultNamespace

// PathSep joins a subtask to its parent in a full name:
// "ci:build/test/unit" is subtask unit of subtask test of task ci:build.
// No task or subtask name may contain it, which is what keeps a
// subtask's full name from ever colliding with a top-level task.
const PathSep = "/"

// StageKind is which of the two forms a subtask takes.
type StageKind string

const (
	// StageScript runs one command once.
	StageScript StageKind = "script"
	// StageGroup is a pure container: it runs its own subtasks by their
	// dependencies and has no command of its own.
	StageGroup StageKind = "group"
)

// Stage is one subtask: either a script run exactly once, or a group of
// further subtasks. The Go name predates the subtask vocabulary; the
// file and wire key is `subtasks`.
//
// A subtask is never supervised. cron, cron_restart, max_restarts,
// instances, and watch describe how a long-running task is kept alive,
// and a subtask is a one-shot execution inside its top task's run —
// so a subtask that declares any of them is rejected at load rather
// than silently ignored (see UnmarshalJSON).
type Stage struct {
	Name     string            `json:"name"`
	Script   string            `json:"script,omitempty"`
	Args     []string          `json:"args,omitempty"`
	Env      map[string]string `json:"env,omitempty"`
	CWD      string            `json:"cwd,omitempty"`
	Timeout  string            `json:"timeout,omitempty"`
	Subtasks []Stage           `json:"subtasks,omitempty"`

	// DependsOn names the sibling subtasks that must finish before this
	// one starts. nil (the key absent) means "the previous sibling", so
	// a list written without it still runs in declaration order; an
	// explicit empty list makes the subtask a root that starts with its
	// parent. omitzero, not omitempty: the two must survive a dump round
	// trip as different values.
	DependsOn []string `json:"depends_on,omitzero"`

	// ContinueOnError names the dependencies whose failure this subtask
	// tolerates: it still starts once they end, success or failed. The
	// decision lives on the dependent, because one failed subtask may
	// feed one that can live without it and another that cannot. Every
	// entry must be one of the subtask's effective dependencies. The run
	// as a whole is still not a success.
	ContinueOnError []string `json:"continue_on_error,omitempty"`

	// Paused keeps this subtask — and, for a group, every subtask inside
	// it — from starting: it stays pending, and so does everything
	// downstream. Daemon state like Config.Paused: Register carries it
	// over by full name, so re-applying a file never resumes a subtask.
	Paused bool `json:"paused,omitempty"`
}

// stageFields is every key a subtask may carry. Anything else — cron,
// cron_restart, max_restarts, instances, watch, or a misspelling — is a
// load error naming the key.
var stageFields = map[string]bool{
	"name": true, "script": true, "args": true, "env": true, "cwd": true,
	"timeout": true, "subtasks": true, "depends_on": true,
	"continue_on_error": true, "paused": true,
}

// UnmarshalJSON rejects a key a subtask cannot honour. A field that
// cannot take effect is a mistake, not a nicety to ignore: someone who
// wrote `cron` on a subtask expected it to gate that subtask.
func (s *Stage) UnmarshalJSON(data []byte) error {
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil {
		return err
	}
	var unknown []string
	for k := range keys {
		if !stageFields[k] {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		var name string
		_ = json.Unmarshal(keys["name"], &name)
		return fmt.Errorf("subtask %q: %s cannot be set on a subtask (only on a top-level task, or not at all)",
			name, strings.Join(unknown, ", "))
	}
	type plain Stage
	dec := json.NewDecoder(bytes.NewReader(data))
	var out plain
	if err := dec.Decode(&out); err != nil {
		return err
	}
	*s = Stage(out)
	return nil
}

// Kind reports which form this subtask uses, or "" when it is neither
// or both.
func (s Stage) Kind() StageKind {
	switch {
	case len(s.Subtasks) > 0 && s.Script == "":
		return StageGroup
	case s.Script != "" && len(s.Subtasks) == 0:
		return StageScript
	default:
		return ""
	}
}

// Config is one task that has subtasks — a top-level entry of an
// ecosystem file's `apps:` list that declares `subtasks` instead of a
// `script`. It is a pure container: it runs its subtasks by their
// dependencies, one run at a time.
//
// The JSON tags are the dump and wire contract.
type Config struct {
	Namespace string            `json:"namespace"`
	Name      string            `json:"name"`
	Stages    []Stage           `json:"subtasks"`
	Env       map[string]string `json:"env,omitempty"`
	CWD       string            `json:"cwd,omitempty"`
	Timeout   string            `json:"timeout,omitempty"`

	// Cron starts a run on schedule. A fire that finds a run still in
	// flight is recorded as skipped: a task that runs longer than its
	// interval runs late, it is never truncated. Only the top-level task
	// has a schedule; a subtask runs when its dependencies allow.
	Cron string `json:"cron,omitempty"`
	// Watch restarts the task when a file run by one of its script
	// subtasks changes.
	Watch bool `json:"watch,omitempty"`
	// Version is display metadata, probed from the nearest package.json
	// above CWD when the file does not set it.
	Version string `json:"version,omitempty"`

	ConfigFile string `json:"config_file,omitempty"`

	// Paused disarms cron and watch — what `pm2 task pause` does to a
	// cron task. It is daemon state, not configuration: Register carries
	// it over from the registered definition, so re-applying a file
	// never resumes a task.
	Paused bool `json:"paused,omitempty"`

	// Optional registers the task paused unless `pm2 apply` is given
	// --all or names it with --with, exactly as it does for a script task.
	Optional bool `json:"optional,omitempty"`

	// Hooks run at the task's phases; a subtask's events reach its
	// task's hooks, told apart by the event's scope. Only the top level
	// declares them — Stage rejects the key like any unknown one.
	Hooks hook.Commands `json:"hooks,omitempty"`

	// BaseEnv is the CLI's os.Environ() snapshot, stamped at apply time
	// so a subtask script sees the user's PATH rather than the daemon's
	// minimal environment. Never written by hand in a config file.
	BaseEnv []string `json:"base_env,omitempty"`
}

// TopFields is every key a top-level task with subtasks may carry in an
// ecosystem file. script, args, instances, cron_restart, and
// max_restarts describe one supervised command, which a container does
// not have.
var TopFields = map[string]bool{
	"namespace": true, "name": true, "subtasks": true, "env": true,
	"cwd": true, "timeout": true, "cron": true, "watch": true,
	"version": true, "optional": true, "hooks": true,
}

// Key is the task's identity: "<namespace>:<name>".
func (c Config) Key() string { return c.Namespace + ":" + c.Name }

// ParseKey splits a reference. A bare name yields an empty namespace,
// which callers resolve against DefaultNamespace or by unique-name match.
func ParseKey(ref string) (namespace, name string) {
	if i := strings.Index(ref, ":"); i >= 0 {
		return ref[:i], ref[i+1:]
	}
	return "", ref
}

// SplitRef separates a task reference from the subtask path inside it:
// "ci:build/test/unit" is ("ci:build", "test/unit"). path is empty for
// a reference to the task itself.
func SplitRef(ref string) (top, path string) {
	if i := strings.Index(ref, PathSep); i >= 0 {
		return ref[:i], ref[i+1:]
	}
	return ref, ""
}

// Normalize fills defaults and resolves "./" script paths against
// baseDir, the directory of the ecosystem file. A subtask without a name
// is called subtask-N by its position among its siblings; a script
// subtask without a cwd runs in the task's.
//
// It deliberately does not invent the task's own name: a container has
// no script to derive one from.
func (c *Config) Normalize(baseDir string) {
	if c.Namespace == "" {
		c.Namespace = DefaultNamespace
	}
	if c.CWD == "" {
		c.CWD = baseDir
	}
	normalizeLevel(c.Stages, c.CWD, baseDir)
}

func normalizeLevel(stages []Stage, cwd, baseDir string) {
	for i := range stages {
		st := &stages[i]
		if st.Name == "" {
			st.Name = fmt.Sprintf("subtask-%d", i+1)
		}
		if st.Kind() == StageGroup {
			normalizeLevel(st.Subtasks, cwd, baseDir)
			continue
		}
		if st.CWD == "" {
			st.CWD = cwd
		}
		if st.Script != "" && baseDir != "" {
			st.Script = process.ResolveScriptPath(baseDir, st.Script)
		}
	}
}

// ValidateName rejects a task or subtask name that would break full-name
// addressing.
func ValidateName(name string) error {
	if strings.Contains(name, PathSep) {
		return fmt.Errorf("name %q must not contain %q, which separates a subtask from its parent", name, PathSep)
	}
	return nil
}

// Validate reports the first structural problem with the task. Every
// message names the task and, where relevant, the subtask's full name.
func (c Config) Validate() error {
	if c.Name == "" {
		return fmt.Errorf("task in %q: name is required", c.ConfigFile)
	}
	if err := ValidateName(c.Name); err != nil {
		return fmt.Errorf("task %q: %w", c.Key(), err)
	}
	if err := ValidateName(c.Namespace); err != nil {
		return fmt.Errorf("task %q: namespace: %w", c.Key(), err)
	}
	if len(c.Stages) == 0 {
		return fmt.Errorf("task %q: at least one subtask is required", c.Key())
	}
	if _, err := parseTimeout(c.Timeout); err != nil {
		return fmt.Errorf("task %q: timeout %q: %w", c.Key(), c.Timeout, err)
	}
	return validateLevel(c.Key(), "", c.Stages)
}

// validateLevel checks one list of siblings and recurses into groups.
func validateLevel(key, prefix string, stages []Stage) error {
	seen := make(map[string]int, len(stages))
	for i, st := range stages {
		full := prefix + st.Name
		if err := ValidateName(st.Name); err != nil {
			return fmt.Errorf("task %q: subtask %q: %w", key, full, err)
		}
		if err := validateStage(key, full, st); err != nil {
			return err
		}
		if prev, dup := seen[st.Name]; dup {
			return fmt.Errorf("task %q: subtask %d (%q) repeats the name used by subtask %d",
				key, i+1, full, prev+1)
		}
		seen[st.Name] = i
	}
	// Names are checked as a whole set first: a dependency may point at a
	// sibling declared later.
	for i, st := range stages {
		if err := validateDependsOn(key, prefix, st, seen); err != nil {
			return err
		}
		if err := validateContinueOnError(key, prefix, stages, i); err != nil {
			return err
		}
	}
	if err := checkSiblingGraph(key, prefix, stages); err != nil {
		return err
	}
	for _, st := range stages {
		if st.Kind() == StageGroup {
			if err := validateLevel(key, prefix+st.Name+PathSep, st.Subtasks); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateStage(key, full string, st Stage) error {
	switch st.Kind() {
	case StageScript:
		if _, err := parseTimeout(st.Timeout); err != nil {
			return fmt.Errorf("task %q: subtask %q: timeout %q: %w", key, full, st.Timeout, err)
		}
		return nil
	case StageGroup:
		// A group has no command, so a field that configures one would
		// silently do nothing.
		var offenders []string
		if len(st.Args) > 0 {
			offenders = append(offenders, "args")
		}
		if len(st.Env) > 0 {
			offenders = append(offenders, "env")
		}
		if st.CWD != "" {
			offenders = append(offenders, "cwd")
		}
		if st.Timeout != "" {
			offenders = append(offenders, "timeout")
		}
		if len(offenders) > 0 {
			return fmt.Errorf("task %q: subtask %q: %s only applies to a script subtask; a subtask with subtasks is a pure container",
				key, full, strings.Join(offenders, ", "))
		}
		return nil
	}
	if st.Script != "" {
		return fmt.Errorf("task %q: subtask %q: script and subtasks are mutually exclusive; a subtask with subtasks is a pure container", key, full)
	}
	return fmt.Errorf("task %q: subtask %q: either script or subtasks is required", key, full)
}

func validateContinueOnError(key, prefix string, stages []Stage, idx int) error {
	st := stages[idx]
	deps := make(map[string]bool)
	for _, dep := range siblingDeps(stages, idx) {
		deps[dep] = true
	}
	listed := make(map[string]bool, len(st.ContinueOnError))
	for _, name := range st.ContinueOnError {
		if listed[name] {
			return fmt.Errorf("task %q: subtask %q lists continue_on_error %q twice", key, prefix+st.Name, name)
		}
		if !deps[name] {
			return fmt.Errorf("task %q: subtask %q: continue_on_error %q is not one of its dependencies",
				key, prefix+st.Name, name)
		}
		listed[name] = true
	}
	return nil
}

func validateDependsOn(key, prefix string, st Stage, names map[string]int) error {
	listed := make(map[string]bool, len(st.DependsOn))
	for _, dep := range st.DependsOn {
		switch {
		case dep == st.Name:
			return fmt.Errorf("task %q: subtask %q depends on itself", key, prefix+st.Name)
		case listed[dep]:
			return fmt.Errorf("task %q: subtask %q lists dependency %q twice", key, prefix+st.Name, dep)
		}
		if _, ok := names[dep]; !ok {
			return fmt.Errorf("task %q: subtask %q depends on %q, which is not a sibling subtask",
				key, prefix+st.Name, dep)
		}
		listed[dep] = true
	}
	return nil
}

// siblingDeps returns the effective dependencies of stages[i] among its
// siblings: its DependsOn when declared, otherwise the previous sibling.
func siblingDeps(stages []Stage, i int) []string {
	if st := stages[i]; st.DependsOn != nil {
		return st.DependsOn
	}
	if i == 0 {
		return nil
	}
	return []string{stages[i-1].Name}
}

// TimeoutDuration returns the subtask's effective timeout, falling back
// to the task's. Zero means no limit.
func (c Config) TimeoutDuration(st Stage) time.Duration {
	if d, err := parseTimeout(st.Timeout); err == nil && d > 0 {
		return d
	}
	d, _ := parseTimeout(c.Timeout)
	return d
}

func parseTimeout(s string) (time.Duration, error) {
	if s == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, err
	}
	if d < 0 {
		return 0, fmt.Errorf("must not be negative")
	}
	return d, nil
}

// ValidateAll checks a whole declared set: each task individually and
// no duplicate keys.
func ValidateAll(cfgs []Config) error {
	defs := make(map[string]Config, len(cfgs))
	for _, c := range cfgs {
		if err := c.Validate(); err != nil {
			return err
		}
		if prev, dup := defs[c.Key()]; dup {
			return fmt.Errorf("task %q is declared twice (both in %q and %q)",
				c.Key(), prev.ConfigFile, c.ConfigFile)
		}
		defs[c.Key()] = c
	}
	return nil
}

// Keys returns the sorted identities of a definition set — used wherever
// output has to be deterministic.
func Keys(defs map[string]Config) []string {
	out := make([]string, 0, len(defs))
	for k := range defs {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
