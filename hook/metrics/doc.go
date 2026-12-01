// Package metrics pushes pm2's metrics to VictoriaMetrics over OTLP, in
// the workspace SRE naming (task_*, service_build_info) plus pm2's own
// pm2_* families for the daemon and the task registry.
//
// Counters and histograms are driven by hook events; gauges that describe
// "now" (how many tasks are errored, what is running) are read from a
// Source at each export, so they can never drift from the registry.
//
// Every series carries `service` and `host` as datapoint attributes. The
// OTel resource's service.name is deliberately not relied on: it lands in
// VictoriaMetrics as service_name, which no SRE dashboard or rule reads.
package metrics
