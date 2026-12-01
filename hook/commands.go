package hook

import (
	"fmt"
	"sort"
	"strings"
)

// Commands is the `hooks:` block of an ecosystem task: shell commands to
// run at each phase, in order. It lives here, beside the phases it names,
// so process and workflow carry it without knowing what a phase is.
type Commands map[Phase][]string

// Validate rejects a phase no user command may attach to and an empty
// command — both are typos, and a hook that silently never runs is worse
// than a load error.
func (c Commands) Validate() error {
	phases := make([]string, 0, len(c))
	for p := range c {
		phases = append(phases, string(p))
	}
	sort.Strings(phases)
	for _, name := range phases {
		p := Phase(name)
		if !IsUserPhase(p) {
			allowed := make([]string, 0, len(UserPhases))
			for _, u := range UserPhases {
				allowed = append(allowed, string(u))
			}
			return fmt.Errorf("hooks: unknown phase %q (allowed: %s)", name, strings.Join(allowed, ", "))
		}
		if len(c[p]) == 0 {
			return fmt.Errorf("hooks.%s: lists no command", name)
		}
		for i, cmd := range c[p] {
			if strings.TrimSpace(cmd) == "" {
				return fmt.Errorf("hooks.%s[%d]: empty command", name, i)
			}
		}
	}
	return nil
}
