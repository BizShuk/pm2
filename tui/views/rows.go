package views

import (
	"strings"

	"github.com/bizshuk/pm2/process"
	"github.com/bizshuk/pm2/workflow"
)

// TaskProject is the first word of a task name. Names follow
// `<Project> <Purpose> - <Frequency>`, so tasks of one project share it.
func TaskProject(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	word, _, _ := strings.Cut(name, " ")
	return word
}

// GroupKey identifies a foldable project inside one namespace. The same
// project word in two namespaces stays two groups.
func GroupKey(namespace, name string) string {
	if namespace == "" {
		namespace = process.DefaultNamespace
	}
	return namespace + "\x00" + TaskProject(name)
}

// Row is one line of the monitor task list. Full is its index into
// processes followed by workflows. Folded is the summary stand-in for a
// collapsed project: the other members of that project are omitted.
type Row struct {
	Full    int
	Folded  bool
	Project string
	Count   int
	Key     string
}

// VisibleRows projects processes and workflows into the lines the list
// draws. A project in folded is one summary row at its first member;
// every later member is skipped. Projects absent from folded stay fully
// open, which is the default.
func VisibleRows(procs []process.ProcessInfo, flows []workflow.Status, folded map[string]bool) []Row {
	type member struct {
		full int
		key  string
	}
	var members []member
	for i, p := range procs {
		members = append(members, member{i, GroupKey(p.Namespace, p.Name)})
	}
	for i, wf := range flows {
		members = append(members, member{len(procs) + i, GroupKey(wf.Namespace, wf.Name)})
	}
	counts := map[string]int{}
	for _, m := range members {
		counts[m.key]++
	}
	seen := map[string]bool{}
	var rows []Row
	for _, m := range members {
		if folded[m.key] && counts[m.key] > 1 {
			if seen[m.key] {
				continue
			}
			seen[m.key] = true
			rows = append(rows, Row{
				Full:    m.full,
				Folded:  true,
				Project: projectOfKey(m.key),
				Count:   counts[m.key],
				Key:     m.key,
			})
			continue
		}
		rows = append(rows, Row{Full: m.full, Key: m.key, Project: projectOfKey(m.key), Count: counts[m.key]})
	}
	return rows
}

func projectOfKey(key string) string {
	_, project, _ := strings.Cut(key, "\x00")
	return project
}

// RowAt returns the visible row whose Full index is full.
func RowAt(rows []Row, full int) (Row, bool) {
	for _, row := range rows {
		if row.Full == full {
			return row, true
		}
	}
	return Row{}, false
}
