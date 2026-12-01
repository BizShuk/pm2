package workflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
)

// ChainEnv is the environment variable that carries a run's ancestry —
// the workflow keys from the root run to the one a stage belongs to —
// into every stage process.
//
// It exists for the cycle the static and nested-call checks cannot see:
// a stage whose shell runs `pm2 workflow run` (or restart, retry). That
// call reaches the daemon as a brand-new request; with the chain read
// back from its own environment, it arrives knowing which workflows it
// descends from. A chain can only ever make the daemon refuse a run, so
// a caller that forges one only hurts itself.
const ChainEnv = "PM2_WORKFLOW_CHAIN"

// ErrCycle reports a run that would start a workflow already on its own
// ancestry, or nest deeper than MaxNestingDepth.
var ErrCycle = errors.New("workflow cycle")

// CheckChain reports whether starting key from a run descending through
// chain would loop or nest too deep. The message names the loop itself:
// "ci:a -> ci:b -> ci:a".
func CheckChain(chain []string, key string) error {
	for i, seen := range chain {
		if seen == key {
			loop := append(append([]string{}, chain[i:]...), key)
			return fmt.Errorf("%w: %s", ErrCycle, strings.Join(loop, " -> "))
		}
	}
	if len(chain) >= MaxNestingDepth {
		return fmt.Errorf("%w: nesting depth %d exceeded: %s",
			ErrCycle, MaxNestingDepth, strings.Join(append(append([]string{}, chain...), key), " -> "))
	}
	return nil
}

// EncodeChain renders a chain as the ChainEnv value. JSON, because a
// workflow name may contain any separator a plain list would use.
func EncodeChain(chain []string) string {
	data, _ := json.Marshal(chain)
	return string(data)
}

// ChainFromEnv reads the ancestry a stage process inherited. Outside a
// stage, or with an unreadable value, it is empty: an unparsable chain
// must not block a run nobody is looping.
func ChainFromEnv() []string {
	raw := os.Getenv(ChainEnv)
	if raw == "" {
		return nil
	}
	var chain []string
	if err := json.Unmarshal([]byte(raw), &chain); err != nil {
		return nil
	}
	return chain
}
