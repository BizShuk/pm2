package workflow

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func depsCfg(stages ...Stage) Config {
	c := Config{Namespace: "ci", Name: "dag", Stages: stages}
	c.Normalize("")
	return c
}

// TestDependenciesDefaultToPreviousStage: an absent depends_on keeps
// declaration order; an explicit empty list makes a root.
func TestDependenciesDefaultToPreviousStage(t *testing.T) {
	c := depsCfg(
		Stage{Name: "a", Script: "true"},
		Stage{Name: "b", Script: "true"},
		Stage{Name: "c", Script: "true", DependsOn: []string{}},
		Stage{Name: "d", Script: "true", DependsOn: []string{"a", "c"}},
	)
	want := [][]string{nil, {"a"}, {}, {"a", "c"}}
	for i := range c.Stages {
		if got := siblingDeps(c.Stages, i); !reflect.DeepEqual(got, want[i]) {
			t.Errorf("stage %q: want %v, got %v", c.Stages[i].Name, want[i], got)
		}
	}
	if err := c.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestValidateRejectsBadDependsOn(t *testing.T) {
	tests := []struct {
		name   string
		stages []Stage
		want   string
	}{
		{"unknown", []Stage{{Name: "a", Script: "x", DependsOn: []string{"nope"}}}, `depends on "nope", which is not a sibling`},
		{"self", []Stage{{Name: "a", Script: "x", DependsOn: []string{"a"}}}, "depends on itself"},
		{"twice", []Stage{
			{Name: "a", Script: "x"},
			{Name: "b", Script: "x", DependsOn: []string{"a", "a"}},
		}, `lists dependency "a" twice`},
		{"cycle", []Stage{
			{Name: "a", Script: "x", DependsOn: []string{"b"}},
			{Name: "b", Script: "x"}, // implicitly depends on a
		}, "subtask dependency cycle: a -> b -> a"},
		{"tolerates a non-dependency", []Stage{
			{Name: "a", Script: "x"},
			{Name: "b", Script: "x", DependsOn: []string{}},
			{Name: "c", Script: "x", ContinueOnError: []string{"a"}}, // implicit dep is b
		}, `continue_on_error "a" is not one of its dependencies`},
		{"tolerates twice", []Stage{
			{Name: "a", Script: "x"},
			{Name: "b", Script: "x", ContinueOnError: []string{"a", "a"}},
		}, `lists continue_on_error "a" twice`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := depsCfg(tt.stages...).Validate()
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("want error containing %q, got %v", tt.want, err)
			}
		})
	}
}

// TestDependsOnRoundTripsNilVersusEmpty: the dump must not collapse an
// explicit root (`[]`) into the implicit previous-stage dependency.
func TestDependsOnRoundTripsNilVersusEmpty(t *testing.T) {
	in := []Stage{{Name: "a"}, {Name: "b", DependsOn: []string{}}}
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var out []Stage
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	if out[0].DependsOn != nil {
		t.Errorf("absent depends_on must stay nil, got %#v (json %s)", out[0].DependsOn, data)
	}
	if out[1].DependsOn == nil {
		t.Errorf("explicit [] must survive, got nil (json %s)", data)
	}
}
