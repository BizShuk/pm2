package workflow

import (
	"reflect"
	"testing"
)

// treeCfg is
//
//	fetch ──► test ─┬─ unit ──► report
//	                └─ lint
//	ship (depends on test, tolerates it)
func treeCfg() Config {
	c := Config{Namespace: "ci", Name: "build", Stages: []Stage{
		{Name: "fetch", Script: "f"},
		{Name: "test", Subtasks: []Stage{
			{Name: "unit", Script: "u", DependsOn: []string{}},
			{Name: "report", Script: "r"},
			{Name: "lint", Script: "l", DependsOn: []string{}},
		}},
		{Name: "ship", Script: "s", ContinueOnError: []string{"test"}},
	}}
	c.Normalize("")
	return c
}

// TestFlattenExpandsGroups pins the projection rules: a group's roots
// inherit its dependencies, a dependency on a group is a dependency on
// every subtask inside it, and tolerating a group tolerates each one.
func TestFlattenExpandsGroups(t *testing.T) {
	c := treeCfg()
	if err := c.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	flat := c.Flatten()
	got := map[string][]string{}
	var names []string
	for _, st := range flat.Stages {
		names = append(names, st.Name)
		got[st.Name] = st.DependsOn
	}
	if want := []string{"fetch", "test/unit", "test/report", "test/lint", "ship"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("names: want %v, got %v", want, names)
	}
	want := map[string][]string{
		"fetch":       {},
		"test/unit":   {"fetch"},
		"test/report": {"test/unit"},
		"test/lint":   {"fetch"},
		"ship":        {"test/unit", "test/report", "test/lint"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("deps:\n want %v\n  got %v", want, got)
	}
	ship := flat.Stages[4]
	if !reflect.DeepEqual(ship.ContinueOnError, []string{"test/unit", "test/report", "test/lint"}) {
		t.Errorf("tolerating a group tolerates each subtask in it, got %v", ship.ContinueOnError)
	}
}

func TestMembersAndDownstream(t *testing.T) {
	c := treeCfg()
	if m, ok := c.Members("test"); !ok || !reflect.DeepEqual(m, []string{"test/unit", "test/report", "test/lint"}) {
		t.Errorf("group members: got %v %v", m, ok)
	}
	if m, ok := c.Members("test/unit"); !ok || !reflect.DeepEqual(m, []string{"test/unit"}) {
		t.Errorf("leaf members: got %v %v", m, ok)
	}
	if _, ok := c.Members("test/nope"); ok {
		t.Error("an unknown path must not resolve")
	}
	down := c.Flatten().Downstream([]string{"test/unit"})
	want := map[string]bool{"test/unit": true, "test/report": true, "ship": true}
	if !reflect.DeepEqual(down, want) {
		t.Errorf("downstream: want %v, got %v", want, down)
	}
}

// TestPausedGroupPausesItsSubtasks and is carried by full path.
func TestPausedGroupPausesItsSubtasks(t *testing.T) {
	c := treeCfg()
	paused, ok := c.WithPaused("test", true)
	if !ok {
		t.Fatal("WithPaused: path not found")
	}
	if c.Stages[1].Paused {
		t.Error("WithPaused must not mutate the receiver: a run in flight holds it")
	}
	for _, st := range paused.Flatten().Stages {
		if want := st.Name != "fetch" && st.Name != "ship"; st.Paused != want {
			t.Errorf("%s: paused %v, want %v", st.Name, st.Paused, want)
		}
	}
	carried := treeCfg().ApplyPaused(paused.PausedPaths())
	if !carried.Stages[1].Paused || carried.Stages[0].Paused {
		t.Errorf("ApplyPaused must restore by path, got %+v", carried.Stages)
	}
}
