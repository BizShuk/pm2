package hook

import "testing"

func TestCommandsValidate(t *testing.T) {
	ok := Commands{PhaseFailed: {"./page.sh"}, PhaseSuccess: {"curl -fsS x"}}
	if err := ok.Validate(); err != nil {
		t.Fatalf("valid hooks rejected: %v", err)
	}
	for name, bad := range map[string]Commands{
		"operator phase": {PhaseDeleted: {"x"}},
		"typo":           {"fialed": {"x"}},
		"no command":     {PhaseFailed: {}},
		"blank command":  {PhaseFailed: {"  "}},
	} {
		if err := bad.Validate(); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}
