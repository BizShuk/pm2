package tui

import (
	"fmt"
	"sort"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/bizshuk/pm2/process"
	"github.com/bizshuk/pm2/sysmon"
	"github.com/bizshuk/pm2/tui/views"
	"github.com/bizshuk/pm2/workflow"
)

const (
	refreshDur = 2 * time.Second
	maxLogTail = 14
)

type SortField string

const (
	SortByName      SortField = "name"
	SortByNamespace SortField = "namespace"
	SortByCPU       SortField = "cpu"
	SortByMem       SortField = "memory"
	SortByStatus    SortField = "status"
)

// ─── messages ────────────────────────────────────────────────────────────────

type (
	tickMsg    time.Time
	refreshMsg struct {
		procs     []process.ProcessInfo
		workflows []workflow.Status
		err       error
	}
)

type logsMsg struct {
	path  string
	lines []string
}

// actionMsg carries the result of a user action (restart/pause/resume/
// delete): the freshly refreshed process list plus an optional human
// notice describing an action failure to surface in the title bar.
type actionMsg struct {
	refreshMsg
	notice string
}

// ─── model ───────────────────────────────────────────────────────────────────

// Model is the `pm2 monitor` controller.
//
// A workflow is a larger task, so it is listed with the tasks: the rows
// of a namespace are its processes followed by its workflows, and one
// cursor (selected) walks both. A workflow row swaps the right pane for
// its own detail — the stages and their state — above the same log
// tail a task has.
type Model struct {
	socket       string
	procs        []process.ProcessInfo // processes of the current namespace
	allProcs     []process.ProcessInfo // unfiltered list — drives the namespace strip
	flows        []workflow.Status     // workflows of the current namespace, listed after procs
	allWorkflows []workflow.Status     // unfiltered list — drives the namespace strip too
	namespaces   []string              // ["All"] + namespaces of processes and workflows
	nsCursor     int                   // index into namespaces; 0 == All
	selected     int                   // index into procs ++ flows
	// stageFocus is a workflow row's second layer: the cursor walks the
	// stages, r / p act on the stage at stageSelected, and the log tail
	// is that stage's instead of the run's.
	stageFocus    bool
	stageSelected int
	logs          []string
	logPath       string // the file logs belong to; "" when there is none
	width         int
	height        int
	err           error
	updated       time.Time
	Detail        bool
	logFocus      bool
	hostCPU       float64
	hostMem       float64
	// hostMetrics is the shared system collector. Monitor uses only its
	// CPU and memory percentages; `pm2 dashboard` reads the rest of the
	// same sample. Host measurement has one owner (sysmon) so the two
	// commands can never disagree about what the machine is doing.
	hostMetrics *sysmon.Collector
	SortBy      SortField
	notice      string // transient message from the last action (e.g. a failure)
	// searching is the `/` prompt. query is the subsequence filter: it
	// narrows the list while the prompt is open, and Enter leaves it in
	// place until Esc.
	searching bool
	query     string
	// folded projects are collapsed to one summary row. Absent means
	// open, so the list starts fully unfolded.
	folded map[string]bool
}

func New(socket string, detail bool) Model {
	return Model{
		socket:      socket,
		width:       120,
		height:      30,
		Detail:      detail,
		hostCPU:     hostMetricsFallbackCPU,
		hostMem:     hostMetricsFallbackMem,
		hostMetrics: sysmon.New(),
		SortBy:      SortByName,
	}
}

func (m Model) Init() tea.Cmd {
	return tea.Batch(
		doRefresh(m.socket),
		tea.Tick(refreshDur, func(t time.Time) tea.Msg { return tickMsg(t) }),
		updateHostMetricsCmd(),
	)
}

// ─── update ──────────────────────────────────────────────────────────────────

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height

	case tickMsg:
		m.notice = "" // clear a stale action notice on the next tick
		return m, tea.Batch(
			doRefresh(m.socket),
			tea.Tick(refreshDur, func(t time.Time) tea.Msg { return tickMsg(t) }),
		)

	case actionMsg:
		m.notice = msg.notice
		return m.applyRefresh(msg.refreshMsg)

	case refreshMsg:
		return m.applyRefresh(msg)

	case logsMsg:
		// A tail that arrives after the cursor moved on belongs to a row
		// nobody is looking at any more.
		if msg.path == m.logPath {
			if msg.lines == nil {
				m.logs = []string{}
			} else {
				m.logs = msg.lines
			}
		}

	case hostMetricsMsg:
		m.hostCPU = msg.cpu
		m.hostMem = msg.mem
		return m, updateHostMetricsCmd()

	case triggerHostMetricsMsg:
		return m, func() tea.Msg {
			system, err := m.hostMetrics.Sample()
			if err != nil {
				// Collector failed (sandboxed /proc, missing iostat,
				// etc) — fall back to a stable cosmetic value so the
				// TUI never blanks out. The fallback constants are
				// defined in metrics.go next to the message types.
				return hostMetricsMsg{cpu: hostMetricsFallbackCPU, mem: hostMetricsFallbackMem}
			}
			return hostMetricsMsg{cpu: system.CPU.UsedPercent, mem: system.Memory.UsedPercent}
		}

	case tea.KeyMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

// applyRefresh folds a refreshMsg into the model: it records any daemon
// error, replaces the process and workflow lists while keeping the
// cursor on the same subject, and re-reads the log tail it shows.
// Shared by the periodic refreshMsg and the post-action actionMsg.
func (m Model) applyRefresh(msg refreshMsg) (tea.Model, tea.Cmd) {
	m.err = msg.err
	if msg.err != nil {
		return m, nil
	}
	subject := m.selectedSubject()
	m.allProcs = msg.procs
	m.allWorkflows = msg.workflows
	m.recomputeNamespaces()
	m.applyNamespaceFilter()
	m.sortProcs(-1)
	m.selectSubject(subject)
	m.snapVisible()
	m.clampStage()
	m.updated = time.Now()
	if m.Detail {
		return m, m.reloadLogs()
	}
	return m, nil
}

// rowCount is the length of the left list: processes, then workflows.
func (m Model) rowCount() int { return len(m.procs) + len(m.flows) }

// selectedProc returns the process under the cursor, if it is on one.
func (m Model) selectedProc() (process.ProcessInfo, bool) {
	if m.selected >= 0 && m.selected < len(m.procs) {
		return m.procs[m.selected], true
	}
	return process.ProcessInfo{}, false
}

// selectedFlow returns the workflow under the cursor, if it is on one.
func (m Model) selectedFlow() (workflow.Status, bool) {
	i := m.selected - len(m.procs)
	if i >= 0 && i < len(m.flows) {
		return m.flows[i], true
	}
	return workflow.Status{}, false
}

// selectedSubject names what the cursor is on, independent of its row
// number: a refresh re-sorts the list, and the cursor must follow the
// subject rather than the position.
func (m Model) selectedSubject() string {
	if p, ok := m.selectedProc(); ok {
		return fmt.Sprintf("p:%d", p.ID)
	}
	if wf, ok := m.selectedFlow(); ok {
		return "w:" + wf.Key()
	}
	return ""
}

// selectSubject moves the cursor back onto subject; a subject that is
// gone leaves the cursor on the same row number, clamped. Leaving a
// workflow also leaves its stage layer.
func (m *Model) selectSubject(subject string) {
	for i, p := range m.procs {
		if subject == fmt.Sprintf("p:%d", p.ID) {
			m.selected, m.stageFocus = i, false
			return
		}
	}
	for i, wf := range m.flows {
		if subject == "w:"+wf.Key() {
			m.selected = len(m.procs) + i
			return
		}
	}
	m.selected = max(0, min(m.selected, m.rowCount()-1))
	m.stageFocus = false
}

// logTarget is the file whose tail the right pane shows: a process's
// stdout log, a workflow's run log, or — in the stage layer — the
// selected stage's log in that run. "" when there is none to show.
func (m Model) logTarget() string {
	if p, ok := m.selectedProc(); ok {
		return p.LogFile
	}
	wf, ok := m.selectedFlow()
	if !ok {
		return ""
	}
	if subs := wf.Subtasks(); m.stageFocus && m.stageSelected < len(subs) {
		return wf.StageLogs[subs[m.stageSelected].Name]
	}
	return wf.LogFile
}

// reloadLogs points the log tail at the current target and reads it.
// Switching to another file clears the old lines first, so a stale tail
// never sits under a new title.
func (m *Model) reloadLogs() tea.Cmd {
	path := m.logTarget()
	if path != m.logPath {
		m.logs = nil
	}
	m.logPath = path
	if path == "" {
		m.logs = []string{}
		return nil
	}
	return readLogs(path)
}

// recomputeNamespaces rebuilds the chip strip from the unfiltered
// process and workflow lists. The "All" chip is always prepended
// (index 0). If the previously-selected namespace still exists after
// the rebuild, the cursor stays on it; otherwise the cursor falls back
// to "All".
//
// Empty namespaces are normalised to "Default" so the chip strip matches
// the daemon's Normalize behaviour and tests don't end up with a blank
// chip.
func (m *Model) recomputeNamespaces() {
	prev := ""
	if m.nsCursor >= 0 && m.nsCursor < len(m.namespaces) {
		prev = m.namespaces[m.nsCursor]
	}
	seen := make(map[string]struct{})
	for _, p := range m.allProcs {
		seen[namespaceOf(p.Namespace)] = struct{}{}
	}
	for _, wf := range m.allWorkflows {
		seen[namespaceOf(wf.Namespace)] = struct{}{}
	}
	rest := make([]string, 0, len(seen))
	for k := range seen {
		rest = append(rest, k)
	}
	sort.Strings(rest)
	m.namespaces = append([]string{"All"}, rest...)

	m.nsCursor = 0
	for i, n := range m.namespaces {
		if n == prev {
			m.nsCursor = i
			return
		}
	}
}

func namespaceOf(ns string) string {
	if ns == "" {
		return process.DefaultNamespace
	}
	return ns
}

// clampStage keeps the stage cursor inside the selected workflow, and
// leaves the stage layer when the cursor is not on a workflow with a
// stage to stand on.
func (m *Model) clampStage() {
	n := 0
	if wf, ok := m.selectedFlow(); ok {
		n = len(wf.Subtasks())
	}
	if n == 0 {
		m.stageFocus, m.stageSelected = false, 0
		return
	}
	m.stageSelected = max(0, min(m.stageSelected, n-1))
}

// applyNamespaceFilter rewrites m.procs and m.flows as the subsets of
// the unfiltered lists matching the selected namespace chip ("All"
// keeps everything), and clamps the cursor to the new row count.
func (m *Model) applyNamespaceFilter() {
	if len(m.namespaces) == 0 {
		m.procs, m.flows = nil, nil
		return
	}
	if m.nsCursor < 0 || m.nsCursor >= len(m.namespaces) {
		m.nsCursor = 0
	}
	target := m.namespaces[m.nsCursor]
	// Fresh slices: sortProcs sorts m.procs in place, which must never
	// reorder the unfiltered list underneath it.
	m.procs = make([]process.ProcessInfo, 0, len(m.allProcs))
	for _, p := range m.allProcs {
		if target == "All" || namespaceOf(p.Namespace) == target {
			m.procs = append(m.procs, p)
		}
	}
	m.flows = make([]workflow.Status, 0, len(m.allWorkflows))
	for _, wf := range m.allWorkflows {
		if target == "All" || namespaceOf(wf.Namespace) == target {
			m.flows = append(m.flows, wf)
		}
	}
	if m.query != "" {
		m.procs = filterProcs(m.procs, m.query)
		m.flows = filterFlows(m.flows, m.query)
	}
	m.selected = max(0, min(m.selected, m.rowCount()-1))
}

// cycleNamespace moves the namespace cursor by delta (positive =
// right, negative = left), wrapping at both ends, then re-applies the
// filter. The cursor is clamped defensively even though recomputeNamespaces
// keeps it in bounds under normal flow.
func (m *Model) cycleNamespace(delta int) {
	if len(m.namespaces) == 0 {
		return
	}
	n := len(m.namespaces)
	m.nsCursor = (m.nsCursor + delta) % n
	if m.nsCursor < 0 {
		m.nsCursor += n
	}
	m.applyNamespaceFilter()
	m.sortProcs(-1)
	m.selected = max(0, min(m.selected, m.rowCount()-1))
	m.snapVisible()
	m.stageFocus = false
	m.clampStage()
}

func (m *Model) sortProcs(prevSelectedID ...int) {
	if len(m.procs) == 0 {
		return
	}
	selectedID := -1
	if len(prevSelectedID) > 0 {
		selectedID = prevSelectedID[0]
	} else if m.selected >= 0 && m.selected < len(m.procs) {
		selectedID = m.procs[m.selected].ID
	}

	sort.Slice(m.procs, func(i, j int) bool {
		pi, pj := m.procs[i], m.procs[j]
		switch m.SortBy {
		case SortByName:
			if pi.Name != pj.Name {
				return pi.Name < pj.Name
			}
			return pi.ID < pj.ID
		case SortByNamespace:
			if pi.Namespace != pj.Namespace {
				return pi.Namespace < pj.Namespace
			}
			if pi.Name != pj.Name {
				return pi.Name < pj.Name
			}
			return pi.ID < pj.ID
		case SortByCPU:
			if pi.CPU != pj.CPU {
				return pi.CPU > pj.CPU
			}
			return pi.Name < pj.Name
		case SortByMem:
			if pi.Memory != pj.Memory {
				return pi.Memory > pj.Memory
			}
			return pi.Name < pj.Name
		case SortByStatus:
			if pi.Status != pj.Status {
				return pi.Status < pj.Status
			}
			return pi.Name < pj.Name
		default:
			if pi.Name != pj.Name {
				return pi.Name < pj.Name
			}
			return pi.ID < pj.ID
		}
	})

	if selectedID != -1 {
		for idx, p := range m.procs {
			if p.ID == selectedID {
				m.selected = idx
				break
			}
		}
	}
}

func (m *Model) cycleSort() {
	switch m.SortBy {
	case SortByName:
		m.SortBy = SortByNamespace
	case SortByNamespace:
		m.SortBy = SortByCPU
	case SortByCPU:
		m.SortBy = SortByMem
	case SortByMem:
		m.SortBy = SortByStatus
	case SortByStatus:
		m.SortBy = SortByName
	default:
		m.SortBy = SortByName
	}
}

// View delegates the actual rendering to the tui/views package. No
// presentation logic lives here.
func (m Model) View() string {
	return views.RenderLayout(views.ViewContext{
		Width:      m.width,
		Height:     m.height,
		Selected:   m.selected,
		Procs:      m.procs,
		Namespaces: m.namespaces,
		NsCursor:   m.nsCursor,
		Workflows:  m.flows,

		StageFocus:    m.stageFocus,
		StageSelected: m.stageSelected,
		Logs:          m.logs,
		LogPath:       m.logPath,
		Updated:       m.updated,
		HostCPU:       m.hostCPU,
		HostMem:       m.hostMem,
		SortBy:        string(m.SortBy),
		Err:           m.err,
		Notice:        m.notice,
		Detail:        m.Detail,
		LogFocus:      m.logFocus,
		Searching:     m.searching,
		Search:        m.query,
		Folded:        m.folded,
	})
}
