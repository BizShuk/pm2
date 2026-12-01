// Package hook is the daemon's single event exit. The daemon and the
// subtask engine Emit one Event at each lifecycle point of a task run;
// every consumer — metrics, Alertmanager, a user's shell command — is a
// Handler registered on one Bus.
//
// It is a leaf package (stdlib only) so both daemon and daemon/wfengine
// can emit without importing each other, and so a handler package never
// reaches back into the daemon.
//
// Delivery is asynchronous and best-effort: Emit never blocks a run. A
// full handler queue drops the event and reports it to the Observer, the
// same contract autoSave and the run journal follow — the run already
// happened to a real process, and failing it because an observer was
// slow would misreport what occurred.
package hook
