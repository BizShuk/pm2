package workflow

import (
	"fmt"
	"strings"
)

// checkSiblingGraph reports the first dependency cycle among one list of
// sibling subtasks. A cycle there is a run that can never start any of
// them, which would otherwise surface only as a run that finishes
// instantly with everything pending. Nesting cannot loop — a group is
// declared inline, so the tree is a tree — and a subtask cannot name a
// subtask outside its siblings, so this is the only static cycle there
// is. Call it after every dependency name has been checked to exist.
func checkSiblingGraph(key, prefix string, stages []Stage) error {
	const (
		white = 0
		grey  = 1
		black = 2
	)
	index := make(map[string]int, len(stages))
	for i, st := range stages {
		index[st.Name] = i
	}
	colour := make([]int, len(stages))

	var stack []string
	var visit func(i int) error
	visit = func(i int) error {
		colour[i] = grey
		stack = append(stack, prefix+stages[i].Name)
		defer func() { stack = stack[:len(stack)-1] }()
		for _, dep := range siblingDeps(stages, i) {
			j := index[dep]
			switch colour[j] {
			case grey:
				return fmt.Errorf("task %q: subtask dependency cycle: %s", key, renderCycle(stack, prefix+dep))
			case white:
				if err := visit(j); err != nil {
					return err
				}
			}
		}
		colour[i] = black
		return nil
	}
	for i := range stages {
		if colour[i] == white {
			if err := visit(i); err != nil {
				return err
			}
		}
	}
	return nil
}

// renderCycle unwinds the current path back to the repeated node so the
// error names the loop itself: "a -> b -> a".
func renderCycle(stack []string, repeated string) string {
	start := 0
	for i, k := range stack {
		if k == repeated {
			start = i
			break
		}
	}
	return strings.Join(append(append([]string{}, stack[start:]...), repeated), " -> ")
}

// Resolve turns a reference into a definition key. A qualified
// "namespace:name" must match exactly; a bare name matches the default
// namespace first, then a unique name across all namespaces. An
// ambiguous bare name resolves to nothing rather than to an arbitrary
// pick — silently choosing one would be a coin flip the caller cannot
// see.
func Resolve(defs map[string]Config, ref string) (string, bool) {
	if namespace, name := ParseKey(ref); namespace != "" {
		key := namespace + ":" + name
		if _, ok := defs[key]; ok {
			return key, true
		}
		return "", false
	}

	if _, ok := defs[DefaultNamespace+":"+ref]; ok {
		return DefaultNamespace + ":" + ref, true
	}

	var match string
	var count int
	for _, key := range Keys(defs) {
		if defs[key].Name == ref {
			match, count = key, count+1
		}
	}
	if count == 1 {
		return match, true
	}
	return "", false
}

// AmbiguousRef lists every key a bare reference could have meant, for an
// error message that tells the user how to disambiguate.
func AmbiguousRef(defs map[string]Config, ref string) []string {
	var out []string
	for _, key := range Keys(defs) {
		if defs[key].Name == ref {
			out = append(out, key)
		}
	}
	return out
}
