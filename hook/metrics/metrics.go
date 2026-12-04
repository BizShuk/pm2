package metrics

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	"github.com/bizshuk/pm2/hook"
)

// ExportInterval is how often metrics are pushed. It is also the
// service_build_info heartbeat period ServiceDown watches.
const ExportInterval = 10 * time.Second

// durationBuckets are the workspace standard (Prometheus defaults). The
// 0.5 bucket is load-bearing for latency SLOs and must not be dropped.
var durationBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}

// runDurationBuckets extend the standard upward: a cron task routinely
// runs for minutes, and a histogram whose top bucket is 10 s reports
// every one of them as "more than 10 s".
var runDurationBuckets = append(append([]float64{}, durationBuckets...), 30, 60, 300, 900, 1800, 3600)

// Config identifies this daemon.
type Config struct {
	URL     string // OTLP HTTP metrics endpoint
	Service string // `service` label, "pm2"
	Host    string // `host` label
	Version string
	Commit  string
}

// Handler is both a hook.Handler and the recorder for the two facts that
// are not events: RPC calls and silent persistence failures.
type Handler struct {
	cfg      Config
	base     []attribute.KeyValue
	provider *sdkmetric.MeterProvider
	started  time.Time

	runs        metric.Int64Counter
	runDuration metric.Float64Histogram
	restarts    metric.Int64Counter
	alerts      metric.Int64Counter
	ops         metric.Int64Counter
	hooks       metric.Int64Counter
	persist     metric.Int64Counter
	rpc         metric.Int64Counter
	rpcDuration metric.Float64Histogram

	mu          sync.Mutex
	lastSuccess map[string]time.Time
	interval    map[string]time.Duration
	resurrected int64
}

// New builds the exporter and every instrument. src feeds the gauges.
func New(ctx context.Context, cfg Config, src Source) (*Handler, error) {
	opts := []otlpmetrichttp.Option{otlpmetrichttp.WithEndpointURL(cfg.URL)}
	if strings.HasPrefix(cfg.URL, "http://") {
		opts = append(opts, otlpmetrichttp.WithInsecure())
	}
	exporter, err := otlpmetrichttp.New(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("create OTLP metric exporter for %s: %w", cfg.URL, err)
	}
	provider := sdkmetric.NewMeterProvider(
		sdkmetric.WithReader(sdkmetric.NewPeriodicReader(exporter, sdkmetric.WithInterval(ExportInterval))),
	)
	h, err := newHandler(cfg, provider, src)
	if err != nil {
		_ = provider.Shutdown(ctx)
		return nil, err
	}
	return h, nil
}

// newHandler wires instruments onto any provider — tests pass one backed
// by a manual reader.
func newHandler(cfg Config, provider *sdkmetric.MeterProvider, src Source) (*Handler, error) {
	h := &Handler{
		cfg:         cfg,
		base:        []attribute.KeyValue{attribute.String("service", cfg.Service), attribute.String("host", cfg.Host)},
		provider:    provider,
		started:     time.Now(),
		lastSuccess: map[string]time.Time{},
		interval:    map[string]time.Duration{},
	}
	m := provider.Meter("github.com/bizshuk/pm2")
	var err error
	must := func(e error) {
		if err == nil && e != nil {
			err = e
		}
	}
	var e error
	h.runs, e = m.Int64Counter("task_runs_total", metric.WithDescription("Finished task runs by status."))
	must(e)
	h.runDuration, e = m.Float64Histogram("task_run_duration_seconds", metric.WithUnit("s"), metric.WithExplicitBucketBoundaries(runDurationBuckets...))
	must(e)
	h.restarts, e = m.Int64Counter("pm2_task_restarts_total", metric.WithDescription("Automatic restarts of supervised processes."))
	must(e)
	h.alerts, e = m.Int64Counter("pm2_task_alerts_total", metric.WithDescription("Alerts tasks raised about themselves, by severity."))
	must(e)
	h.ops, e = m.Int64Counter("pm2_registry_ops_total", metric.WithDescription("Operator changes to the task registry."))
	must(e)
	h.hooks, e = m.Int64Counter("pm2_daemon_hooks_total", metric.WithDescription("Hook deliveries by handler and outcome."))
	must(e)
	h.persist, e = m.Int64Counter("pm2_daemon_persist_failures_total", metric.WithDescription("Best-effort writes that failed silently."))
	must(e)
	h.rpc, e = m.Int64Counter("pm2_daemon_rpc_requests_total", metric.WithDescription("RPC requests by command and status."))
	must(e)
	h.rpcDuration, e = m.Float64Histogram("pm2_daemon_rpc_duration_seconds", metric.WithUnit("s"), metric.WithExplicitBucketBoundaries(durationBuckets...))
	must(e)

	buildInfo, e := m.Int64ObservableGauge("service_build_info")
	must(e)
	startTime, e := m.Float64ObservableGauge("service_start_time_seconds", metric.WithUnit("s"))
	must(e)
	lastSuccess, e := m.Float64ObservableGauge("task_last_success_timestamp_seconds", metric.WithUnit("s"))
	must(e)
	interval, e := m.Float64ObservableGauge("task_interval_seconds", metric.WithUnit("s"))
	must(e)
	running, e := m.Int64ObservableGauge("task_running")
	must(e)
	paused, e := m.Int64ObservableGauge("task_paused", metric.WithDescription("1 while an operator has paused the task; TaskMissedRun skips it."))
	must(e)
	tasks, e := m.Int64ObservableGauge("pm2_tasks")
	must(e)
	schedules, e := m.Int64ObservableGauge("pm2_cron_schedules")
	must(e)
	cpu, e := m.Float64ObservableGauge("pm2_task_cpu_ratio")
	must(e)
	mem, e := m.Int64ObservableGauge("pm2_task_memory_bytes", metric.WithUnit("By"))
	must(e)
	resurrected, e := m.Int64ObservableGauge("pm2_daemon_resurrected_tasks")
	must(e)
	if err != nil {
		return nil, fmt.Errorf("create instrument: %w", err)
	}

	_, err = m.RegisterCallback(func(_ context.Context, o metric.Observer) error {
		o.ObserveInt64(buildInfo, 1, h.with(attribute.String("version", cfg.Version), attribute.String("commit", cfg.Commit)))
		o.ObserveFloat64(startTime, float64(h.started.Unix()), h.with())

		h.mu.Lock()
		for task, ts := range h.lastSuccess {
			o.ObserveFloat64(lastSuccess, float64(ts.Unix()), h.with(attribute.String("task", task)))
		}
		for task, d := range h.interval {
			o.ObserveFloat64(interval, d.Seconds(), h.with(attribute.String("task", task)))
		}
		o.ObserveInt64(resurrected, h.resurrected, h.with())
		h.mu.Unlock()

		if src == nil {
			return nil
		}
		snap := src.MetricsSnapshot()
		byState := map[[2]string]int64{}
		for _, t := range snap.Tasks {
			byState[[2]string{t.Kind, t.Status}]++
			taskAttr := attribute.String("task", t.Task)
			if t.Scheduled || t.Kind == hook.KindSubtasks {
				o.ObserveInt64(running, int64(t.Running), h.with(taskAttr))
				var p int64
				if t.Status == "paused" {
					p = 1
				}
				o.ObserveInt64(paused, p, h.with(taskAttr))
			}
			if t.Kind == hook.KindScript {
				o.ObserveFloat64(cpu, t.CPURatio, h.with(taskAttr))
				o.ObserveInt64(mem, int64(t.MemoryBytes), h.with(taskAttr))
			}
		}
		for k, n := range byState {
			o.ObserveInt64(tasks, n, h.with(attribute.String("kind", k[0]), attribute.String("status", k[1])))
		}
		for kind, n := range snap.CronSchedules {
			o.ObserveInt64(schedules, int64(n), h.with(attribute.String("kind", kind)))
		}
		return nil
	}, buildInfo, startTime, lastSuccess, interval, running, paused, tasks, schedules, cpu, mem, resurrected)
	if err != nil {
		return nil, fmt.Errorf("register gauge callback: %w", err)
	}
	return h, nil
}

func (h *Handler) with(kv ...attribute.KeyValue) metric.MeasurementOption {
	return metric.WithAttributes(append(append([]attribute.KeyValue{}, h.base...), kv...)...)
}

// Name implements hook.Handler.
func (h *Handler) Name() string { return "metrics" }

// reportsRuns says whether an event's task belongs on the SRE task
// dashboard: a scheduled script task, a task with subtasks, or one of
// its subtasks. A long-running service exiting is not a "run".
func reportsRuns(ev hook.Event) bool {
	return ev.Kind == hook.KindSubtasks || ev.Cron != ""
}

// Handle implements hook.Handler.
func (h *Handler) Handle(ctx context.Context, ev hook.Event) error {
	task := attribute.String("task", ev.Task)
	switch ev.Phase {
	case hook.PhaseRegistered:
		h.ops.Add(ctx, 1, h.with(attribute.String("op", "register")))
		if ev.Scope == hook.ScopeTask && reportsRuns(ev) {
			h.mu.Lock()
			// Seeded with the daemon's start, not left absent: a fresh
			// deploy must not page as a missed run, while a task that
			// never succeeds still trips TaskMissedRun two periods later.
			if _, ok := h.lastSuccess[ev.Task]; !ok {
				h.lastSuccess[ev.Task] = h.started
			}
			if d := cronInterval(ev.Cron, time.Now()); d > 0 {
				h.interval[ev.Task] = d
			} else {
				delete(h.interval, ev.Task)
			}
			h.mu.Unlock()
		}
	case hook.PhasePaused:
		h.ops.Add(ctx, 1, h.with(attribute.String("op", "pause")))
	case hook.PhaseResumed:
		h.ops.Add(ctx, 1, h.with(attribute.String("op", "resume")))
		// The pause was the operator's choice, not a missed run: restart
		// the TaskMissedRun clock from the resume, as registered does.
		h.mu.Lock()
		if _, ok := h.lastSuccess[ev.Task]; ok {
			h.lastSuccess[ev.Task] = ev.Time
		}
		h.mu.Unlock()
	case hook.PhaseDeleted:
		h.ops.Add(ctx, 1, h.with(attribute.String("op", "delete")))
		h.mu.Lock()
		delete(h.lastSuccess, ev.Task)
		delete(h.interval, ev.Task)
		h.mu.Unlock()
	case hook.PhaseRestarting:
		h.restarts.Add(ctx, 1, h.with(task))
	case hook.PhaseAlert:
		h.alerts.Add(ctx, 1, h.with(task, attribute.String("severity", ev.Severity)))
	case hook.PhaseDaemonStart:
		h.mu.Lock()
		h.resurrected = int64(ev.Count)
		h.mu.Unlock()
	case hook.PhaseSuccess:
		if ev.Scope == hook.ScopeTask && reportsRuns(ev) {
			h.mu.Lock()
			h.lastSuccess[ev.Task] = ev.Time
			h.mu.Unlock()
		}
	case hook.PhaseSkipped:
		if reportsRuns(ev) {
			h.runs.Add(ctx, 1, h.with(task, attribute.String("status", hook.StatusSkipped), attribute.String("trigger", ev.Trigger)))
		}
	case hook.PhaseEnd:
		// cancelled is outside the SRE status vocabulary: an operator
		// stopping a run is neither a success nor a failure of the task.
		if !reportsRuns(ev) || ev.Status == hook.StatusCancelled {
			return nil
		}
		h.runs.Add(ctx, 1, h.with(task, attribute.String("status", ev.Status), attribute.String("trigger", ev.Trigger)))
		if ev.Duration > 0 {
			h.runDuration.Record(ctx, ev.Duration, h.with(task))
		}
	}
	return nil
}

// ObserveHook is the hook.Bus observer: every delivery outcome.
func (h *Handler) ObserveHook(handler string, phase hook.Phase, outcome string) {
	h.hooks.Add(context.Background(), 1, h.with(
		attribute.String("handler", handler), attribute.String("phase", string(phase)), attribute.String("status", outcome)))
}

// RPC records one RPC request.
func (h *Handler) RPC(command string, ok bool, d time.Duration) {
	status := hook.StatusSuccess
	if !ok {
		status = hook.StatusFailure
	}
	ctx := context.Background()
	h.rpc.Add(ctx, 1, h.with(attribute.String("command", command), attribute.String("status", status)))
	h.rpcDuration.Record(ctx, d.Seconds(), h.with(attribute.String("command", command)))
}

// PersistFailure records a silent best-effort write failure.
func (h *Handler) PersistFailure(target string) {
	h.persist.Add(context.Background(), 1, h.with(attribute.String("target", target)))
}

// Shutdown flushes the last export.
func (h *Handler) Shutdown(ctx context.Context) error {
	return h.provider.Shutdown(ctx)
}
