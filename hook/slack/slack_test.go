package slack

import (
	"context"
	"strings"
	"testing"

	"github.com/bizshuk/pm2/hook"
)

type capture struct{ msgs []string }

func (c *capture) Notify(_ context.Context, s string) error {
	c.msgs = append(c.msgs, s)
	return nil
}

func TestOnlyAlertsReachSlack(t *testing.T) {
	c := &capture{}
	h := New(c)
	for _, p := range []hook.Phase{hook.PhaseFailed, hook.PhaseEnd, hook.PhaseStart} {
		_ = h.Handle(context.Background(), hook.Event{Phase: p, Task: "t"})
	}
	if len(c.msgs) != 0 {
		t.Fatalf("a failure already has its own notifier: %v", c.msgs)
	}
	err := h.Handle(context.Background(), hook.Event{
		Phase: hook.PhaseAlert, Task: "Default:Sync", Host: "liva", Severity: "critical",
		Title: "upstream down", Message: "503 for ```10``` minutes",
	})
	if err != nil || len(c.msgs) != 1 {
		t.Fatalf("err %v msgs %v", err, c.msgs)
	}
	m := c.msgs[0]
	for _, want := range []string{":rotating_light:", "`critical`", "`liva`", "`Default:Sync`", "*upstream down*", "` ` `10` ` `"} {
		if !strings.Contains(m, want) {
			t.Errorf("message lacks %q:\n%s", want, m)
		}
	}
}
