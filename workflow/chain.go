package workflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
)

// ChainEnv is the environment variable that carries a run's ancestry —
// the keys of the tasks whose runs led to this one — into every subtask
// process.
//
// It exists for the cycle no static check can see: a subtask whose shell
// runs `pm2 task restart` on its own task, or on another task whose
// subtask restarts this one back. That call reaches the daemon as a
// brand-new request; with the chain read back from its own environment,
// it arrives knowing which runs it descends from. Two fire-and-forget
// runs never overlap, so single flight never sees the loop — this is the
// only guard against it. A chain can only ever make the daemon refuse a
// run, so a caller that forges one only hurts itself.
const ChainEnv = "PM2_WORKFLOW_CHAIN"

// ErrCycle reports a run that would start a task already on its own
// ancestry.
var ErrCycle = errors.New("task cycle")

// CheckChain reports whether starting key from a run descending through
// chain would loop. The message names the loop itself:
// "ci:a -> ci:b -> ci:a".
func CheckChain(chain []string, key string) error {
	for i, seen := range chain {
		if seen == key {
			loop := append(append([]string{}, chain[i:]...), key)
			return fmt.Errorf("%w: %s", ErrCycle, strings.Join(loop, " -> "))
		}
	}
	return nil
}

// EncodeChain renders a chain as the ChainEnv value. JSON, because a
// task name may contain any separator a plain list would use.
func EncodeChain(chain []string) string {
	data, _ := json.Marshal(chain)
	return string(data)
}

// ChainFromEnv reads the ancestry a subtask process inherited. Outside a
// subtask, or with an unreadable value, it is empty: an unparsable chain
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
