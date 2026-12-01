package metrics

import (
	"time"

	"github.com/robfig/cron/v3"
)

// cronInterval is the gap between the next two fires of expr, the
// "expected period" TaskMissedRun divides by. 0 when expr does not
// parse — the gauge is then simply not reported.
func cronInterval(expr string, now time.Time) time.Duration {
	if expr == "" {
		return 0
	}
	sched, err := cron.ParseStandard(expr)
	if err != nil {
		return 0
	}
	first := sched.Next(now)
	second := sched.Next(first)
	if first.IsZero() || second.IsZero() {
		return 0
	}
	return second.Sub(first)
}
