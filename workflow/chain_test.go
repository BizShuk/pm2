package workflow

import (
	"errors"
	"strings"
	"testing"
)

func TestCheckChain(t *testing.T) {
	if err := CheckChain(nil, "ci:a"); err != nil {
		t.Errorf("an empty chain is never a cycle: %v", err)
	}
	if err := CheckChain([]string{"ci:a", "ci:b"}, "ci:c"); err != nil {
		t.Errorf("a new key is not a cycle: %v", err)
	}
	err := CheckChain([]string{"ci:root", "ci:a", "ci:b"}, "ci:a")
	if !errors.Is(err, ErrCycle) || !strings.Contains(err.Error(), "ci:a -> ci:b -> ci:a") {
		t.Errorf("want the loop itself named, got %v", err)
	}
	deep := make([]string, MaxNestingDepth)
	for i := range deep {
		deep[i] = string(rune('a' + i))
	}
	if err := CheckChain(deep, "z"); !errors.Is(err, ErrCycle) || !strings.Contains(err.Error(), "depth") {
		t.Errorf("want a depth refusal, got %v", err)
	}
}

func TestChainRoundTripsThroughTheEnvironment(t *testing.T) {
	chain := []string{"ci:a", "odd, name:with spaces"}
	t.Setenv(ChainEnv, EncodeChain(chain))
	got := ChainFromEnv()
	if strings.Join(got, "|") != strings.Join(chain, "|") {
		t.Errorf("round trip: got %v, want %v", got, chain)
	}
	t.Setenv(ChainEnv, "not json")
	if got := ChainFromEnv(); got != nil {
		t.Errorf("an unreadable chain must be empty, got %v", got)
	}
}
