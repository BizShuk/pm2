package metrics

import (
	"context"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/bizshuk/pm2/hook"
)

type fakeSource struct{ snap Snapshot }

func (f fakeSource) MetricsSnapshot() Snapshot { return f.snap }

func newTest(t *testing.T, src Source) (*Handler, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	h, err := newHandler(Config{Service: "pm2", Host: "liva", Version: "1.0.0"}, sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)), src)
	if err != nil {
		t.Fatal(err)
	}
	return h, reader
}

func collect(t *testing.T, r *sdkmetric.ManualReader) map[string]metricdata.Aggregation {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := r.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	out := map[string]metricdata.Aggregation{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			out[m.Name] = m.Data
		}
	}
	return out
}

func attr(set attribute.Set, key string) string {
	v, _ := set.Value(attribute.Key(key))
	return v.Emit()
}

func sumBy(t *testing.T, agg metricdata.Aggregation, match map[string]string) int64 {
	t.Helper()
	s, ok := agg.(metricdata.Sum[int64])
	if !ok {
		t.Fatalf("not an int64 sum: %T", agg)
	}
	var total int64
	for _, dp := range s.DataPoints {
		ok := true
		for k, v := range match {
			if attr(dp.Attributes, k) != v {
				ok = false
			}
		}
		if ok {
			total += dp.Value
		}
	}
	return total
}

func TestRunsCountScheduledTasksOnly(t *testing.T) {
	h, r := newTest(t, nil)
	ctx := context.Background()
	for _, ev := range []hook.Event{
		{Phase: hook.PhaseEnd, Task: "Default:nightly", Cron: "0 3 * * *", Status: hook.StatusFailure, Trigger: "cron", Duration: 2},
		{Phase: hook.PhaseEnd, Task: "Default:nightly", Cron: "0 3 * * *", Status: hook.StatusCancelled},
		{Phase: hook.PhaseSkipped, Task: "Default:nightly", Cron: "0 3 * * *", Trigger: "cron"},
		{Phase: hook.PhaseEnd, Task: "Default:api", Status: hook.StatusFailure}, // a service exiting
		{Phase: hook.PhaseEnd, Task: "CI:etl/load", Kind: hook.KindSubtasks, Scope: hook.ScopeSubtask, Status: hook.StatusSuccess},
	} {
		if err := h.Handle(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	got := collect(t, r)
	runs := got["task_runs_total"]
	if n := sumBy(t, runs, map[string]string{"task": "Default:nightly", "status": "failure", "service": "pm2", "host": "liva"}); n != 1 {
		t.Errorf("nightly failure: want 1, got %d", n)
	}
	if n := sumBy(t, runs, map[string]string{"task": "Default:nightly", "status": "skipped"}); n != 1 {
		t.Errorf("nightly skipped: want 1, got %d", n)
	}
	if n := sumBy(t, runs, map[string]string{"status": "cancelled"}); n != 0 {
		t.Errorf("cancelled must not be counted, got %d", n)
	}
	if n := sumBy(t, runs, map[string]string{"task": "Default:api"}); n != 0 {
		t.Errorf("an unscheduled script task is not a run, got %d", n)
	}
	if n := sumBy(t, runs, map[string]string{"task": "CI:etl/load"}); n != 1 {
		t.Errorf("subtask run: want 1, got %d", n)
	}
	if _, ok := got["task_run_duration_seconds"]; !ok {
		t.Error("duration histogram missing")
	}
}

func TestRegisterSeedsLastSuccessAndInterval(t *testing.T) {
	h, r := newTest(t, nil)
	ctx := context.Background()
	_ = h.Handle(ctx, hook.Event{Phase: hook.PhaseRegistered, Scope: hook.ScopeTask, Task: "Default:hourly", Cron: "0 * * * *"})

	got := collect(t, r)
	iv := got["task_interval_seconds"].(metricdata.Gauge[float64])
	if len(iv.DataPoints) != 1 || iv.DataPoints[0].Value != 3600 {
		t.Fatalf("interval: %+v", iv.DataPoints)
	}
	ls := got["task_last_success_timestamp_seconds"].(metricdata.Gauge[float64])
	if len(ls.DataPoints) != 1 || ls.DataPoints[0].Value != float64(h.started.Unix()) {
		t.Fatalf("last success must be seeded with daemon start: %+v", ls.DataPoints)
	}

	at := time.Now().Add(time.Hour)
	_ = h.Handle(ctx, hook.Event{Phase: hook.PhaseSuccess, Scope: hook.ScopeTask, Task: "Default:hourly", Cron: "0 * * * *", Time: at})
	ls = collect(t, r)["task_last_success_timestamp_seconds"].(metricdata.Gauge[float64])
	if ls.DataPoints[0].Value != float64(at.Unix()) {
		t.Fatalf("last success not advanced: %v", ls.DataPoints[0].Value)
	}
}

func TestGaugesComeFromSource(t *testing.T) {
	src := fakeSource{Snapshot{
		Tasks: []TaskState{
			{Task: "Default:a", Kind: hook.KindScript, Status: "errored"},
			{Task: "Default:b", Kind: hook.KindScript, Status: "online", CPURatio: 0.5, MemoryBytes: 1024},
			{Task: "Default:c", Kind: hook.KindScript, Status: "online", Scheduled: true, Running: 1},
		},
		CronSchedules: map[string]int{hook.KindScript: 1},
	}}
	_, r := newTest(t, src)
	got := collect(t, r)
	if n := gaugeBy(got["pm2_tasks"], map[string]string{"status": "online"}); n != 2 {
		t.Errorf("online tasks: want 2, got %v", n)
	}
	if n := gaugeBy(got["task_running"], map[string]string{"task": "Default:c"}); n != 1 {
		t.Errorf("task_running: want 1, got %v", n)
	}
	if n := gaugeBy(got["task_running"], map[string]string{"task": "Default:b"}); n != 0 {
		t.Errorf("an unscheduled service reports no task_running, got %v", n)
	}
	if n := gaugeBy(got["service_build_info"], map[string]string{"version": "1.0.0", "service": "pm2"}); n != 1 {
		t.Errorf("build info heartbeat: %v", n)
	}
}

func gaugeBy(agg metricdata.Aggregation, match map[string]string) int64 {
	g, ok := agg.(metricdata.Gauge[int64])
	if !ok {
		return -1
	}
	var total int64
	for _, dp := range g.DataPoints {
		ok := true
		for k, v := range match {
			if attr(dp.Attributes, k) != v {
				ok = false
			}
		}
		if ok {
			total += dp.Value
		}
	}
	return total
}
func TestPausedTaskIsMarkedAndResumeRestartsTheClock(t *testing.T) {
	src := fakeSource{Snapshot{Tasks: []TaskState{
		{Task: "Default:p", Kind: hook.KindScript, Status: "paused", Scheduled: true},
		{Task: "Default:q", Kind: hook.KindScript, Status: "stopped", Scheduled: true},
	}}}
	h, r := newTest(t, src)
	got := collect(t, r)
	if n := gaugeBy(got["task_paused"], map[string]string{"task": "Default:p"}); n != 1 {
		t.Errorf("paused task: want task_paused 1, got %v", n)
	}
	if n := gaugeBy(got["task_paused"], map[string]string{"task": "Default:q"}); n != 0 {
		t.Errorf("idle task: want task_paused 0, got %v", n)
	}

	ctx := context.Background()
	_ = h.Handle(ctx, hook.Event{Phase: hook.PhaseRegistered, Scope: hook.ScopeTask, Task: "Default:p", Cron: "0 * * * *"})
	at := time.Now().Add(48 * time.Hour)
	_ = h.Handle(ctx, hook.Event{Phase: hook.PhaseResumed, Scope: hook.ScopeTask, Task: "Default:p", Time: at})
	ls := collect(t, r)["task_last_success_timestamp_seconds"].(metricdata.Gauge[float64])
	if len(ls.DataPoints) != 1 || ls.DataPoints[0].Value != float64(at.Unix()) {
		t.Fatalf("resume must restart the missed-run clock: %+v", ls.DataPoints)
	}
}

// TestAlertsCountedBySeverity: an alert is counted on its own series and
// never as a run — a task that warns and then succeeds is a success.
func TestAlertsCountedBySeverity(t *testing.T) {
	h, r := newTest(t, nil)
	ctx := context.Background()
	for _, sev := range []string{"warning", "warning", "critical"} {
		if err := h.Handle(ctx, hook.Event{Phase: hook.PhaseAlert, Task: "Default:nightly", Cron: "0 3 * * *", Severity: sev}); err != nil {
			t.Fatal(err)
		}
	}
	got := collect(t, r)
	alerts := got["pm2_task_alerts_total"]
	if n := sumBy(t, alerts, map[string]string{"task": "Default:nightly", "severity": "warning", "service": "pm2", "host": "liva"}); n != 2 {
		t.Errorf("warning: want 2, got %d", n)
	}
	if n := sumBy(t, alerts, map[string]string{"severity": "critical"}); n != 1 {
		t.Errorf("critical: want 1, got %d", n)
	}
	if _, ok := got["task_runs_total"]; ok {
		t.Error("an alert must not count as a run")
	}
}
