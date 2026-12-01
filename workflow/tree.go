package workflow

import "strings"

// Flatten projects the subtask tree onto the list of script subtasks the
// engine actually runs, each named by its full path ("test/unit") and
// carrying its dependencies as explicit full names.
//
// Groups vanish in the projection, which is what lets one check round,
// one restart rule, and one journal line per subtask serve every depth:
//
//   - a dependency on a group is a dependency on every script subtask
//     inside it — the group is done when its whole subtree is;
//   - a subtask with no dependency among its siblings inherits its
//     group's dependencies, so a group starts when its own
//     dependencies allow;
//   - continue_on_error naming a group tolerates the failure of any
//     subtask inside it; a subtask inside it that never ran still
//     blocks, exactly as a never-run dependency always does;
//   - a paused group pauses every subtask inside it.
//
// Call it on a normalized, validated config. The returned config is the
// receiver with Stages replaced; every Stage in it is a script subtask
// whose DependsOn is non-nil.
func (c Config) Flatten() Config {
	out := c
	out.Stages = flattenLevel(c.Stages, "", []string{}, nil, false)
	return out
}

// flattenLevel emits the script subtasks of one sibling list. deps and
// tolerated are what the enclosing group inherits; paused is whether it
// is paused.
func flattenLevel(stages []Stage, prefix string, deps, tolerated []string, paused bool) []Stage {
	members := make(map[string][]string, len(stages))
	for _, st := range stages {
		members[st.Name] = leafNames(st, prefix)
	}

	var out []Stage
	for i, st := range stages {
		local := siblingDeps(stages, i)
		effDeps := []string{}
		effTol := []string{}
		if len(local) == 0 {
			effDeps = append(effDeps, deps...)
			effTol = append(effTol, tolerated...)
		}
		for _, d := range local {
			effDeps = append(effDeps, members[d]...)
		}
		for _, d := range st.ContinueOnError {
			effTol = append(effTol, members[d]...)
		}

		if st.Kind() == StageGroup {
			out = append(out, flattenLevel(st.Subtasks, prefix+st.Name+PathSep, effDeps, effTol, paused || st.Paused)...)
			continue
		}
		leaf := st
		leaf.Name = prefix + st.Name
		leaf.DependsOn = effDeps
		leaf.ContinueOnError = nil
		if len(effTol) > 0 {
			leaf.ContinueOnError = effTol
		}
		leaf.Paused = paused || st.Paused
		leaf.Subtasks = nil
		out = append(out, leaf)
	}
	return out
}

// leafNames lists the full names of the script subtasks st stands for:
// itself, or every script subtask inside it.
func leafNames(st Stage, prefix string) []string {
	if st.Kind() != StageGroup {
		return []string{prefix + st.Name}
	}
	var out []string
	for _, child := range st.Subtasks {
		out = append(out, leafNames(child, prefix+st.Name+PathSep)...)
	}
	return out
}

// Members returns the full names of the script subtasks under path —
// the subtask itself, or every one inside a group — and whether path
// names a subtask at all.
func (c Config) Members(path string) ([]string, bool) {
	st, prefix, ok := c.find(path)
	if !ok {
		return nil, false
	}
	return leafNames(st, prefix), true
}

// find walks path through the tree, returning the subtask and the
// prefix of its parent.
func (c Config) find(path string) (Stage, string, bool) {
	parts := strings.Split(path, PathSep)
	level := c.Stages
	prefix := ""
	for i, part := range parts {
		idx := -1
		for j, st := range level {
			if st.Name == part {
				idx = j
				break
			}
		}
		if idx < 0 {
			return Stage{}, "", false
		}
		if i == len(parts)-1 {
			return level[idx], prefix, true
		}
		prefix += part + PathSep
		level = level[idx].Subtasks
	}
	return Stage{}, "", false
}

// WithPaused returns a copy of the config whose subtask at path has
// Paused set, and whether path names a subtask. The tree is copied
// along the path, so a run in flight holding the old config is never
// mutated underneath it.
func (c Config) WithPaused(path string, paused bool) (Config, bool) {
	stages, ok := setPaused(c.Stages, strings.Split(path, PathSep), paused)
	if !ok {
		return c, false
	}
	c.Stages = stages
	return c, true
}

func setPaused(level []Stage, parts []string, paused bool) ([]Stage, bool) {
	out := append([]Stage{}, level...)
	for i := range out {
		if out[i].Name != parts[0] {
			continue
		}
		if len(parts) == 1 {
			out[i].Paused = paused
			return out, true
		}
		children, ok := setPaused(out[i].Subtasks, parts[1:], paused)
		if !ok {
			return level, false
		}
		out[i].Subtasks = children
		return out, true
	}
	return level, false
}

// PausedPaths lists the full path of every subtask whose own Paused is
// set, at any depth.
func (c Config) PausedPaths() map[string]bool {
	out := map[string]bool{}
	var walk func(level []Stage, prefix string)
	walk = func(level []Stage, prefix string) {
		for _, st := range level {
			if st.Paused {
				out[prefix+st.Name] = true
			}
			walk(st.Subtasks, prefix+st.Name+PathSep)
		}
	}
	walk(c.Stages, "")
	return out
}

// ApplyPaused returns a copy whose subtasks are paused exactly where
// paths says, matched by full path — how a re-applied definition keeps
// the pause state the daemon holds.
func (c Config) ApplyPaused(paths map[string]bool) Config {
	var walk func(level []Stage, prefix string) []Stage
	walk = func(level []Stage, prefix string) []Stage {
		out := append([]Stage{}, level...)
		for i := range out {
			full := prefix + out[i].Name
			out[i].Paused = paths[full]
			if len(out[i].Subtasks) > 0 {
				out[i].Subtasks = walk(out[i].Subtasks, full+PathSep)
			}
		}
		return out
	}
	c.Stages = walk(c.Stages, "")
	return c
}

// The methods below act on a flattened config, whose Stages are script
// subtasks with explicit full-name dependencies.

// Dependencies returns the effective dependency names of flattened
// subtask i.
func (c Config) Dependencies(i int) []string { return c.Stages[i].DependsOn }

// StageIndex returns the position of the flattened subtask called name.
func (c Config) StageIndex(name string) (int, bool) {
	for i, st := range c.Stages {
		if st.Name == name {
			return i, true
		}
	}
	return 0, false
}

// Tolerates reports whether flattened subtask i proceeds past a failure
// of dep.
func (c Config) Tolerates(i int, dep string) bool {
	for _, name := range c.Stages[i].ContinueOnError {
		if name == dep {
			return true
		}
	}
	return false
}

// Downstream returns the named flattened subtasks and every subtask that
// transitively depends on any of them.
func (c Config) Downstream(names []string) map[string]bool {
	out := make(map[string]bool, len(names))
	for _, n := range names {
		out[n] = true
	}
	for grew := true; grew; {
		grew = false
		for j, st := range c.Stages {
			if out[st.Name] {
				continue
			}
			for _, dep := range c.Dependencies(j) {
				if out[dep] {
					out[st.Name], grew = true, true
					break
				}
			}
		}
	}
	return out
}
