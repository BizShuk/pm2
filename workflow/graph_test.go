package workflow

import (
	"strings"
	"testing"
)

func wf(namespace, name string) Config {
	return Config{Namespace: namespace, Name: name, Stages: []Stage{{Name: "work", Script: "./work.sh"}}}
}

func defsOf(cfgs ...Config) map[string]Config {
	m := make(map[string]Config, len(cfgs))
	for _, c := range cfgs {
		m[c.Key()] = c
	}
	return m
}

func TestSiblingCycleRejected(t *testing.T) {
	cfg := Config{Namespace: "ci", Name: "w", Stages: []Stage{
		{Name: "g", Subtasks: []Stage{
			{Name: "a", Script: "x", DependsOn: []string{"b"}},
			{Name: "b", Script: "x"}, // implicitly depends on a
		}},
	}}
	err := cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "g/a -> g/b -> g/a") {
		t.Errorf("want the loop named by full path, got %v", err)
	}
}

func TestResolve(t *testing.T) {
	defs := defsOf(wf("Default", "deploy"), wf("CI", "deploy"), wf("CI", "unique"))
	tests := []struct {
		ref  string
		want string
		ok   bool
	}{
		{"CI:deploy", "CI:deploy", true},
		{"CI:missing", "", false},
		{"deploy", "Default:deploy", true},
		{"unique", "CI:unique", true},
		{"nosuch", "", false},
	}
	for _, tt := range tests {
		got, ok := Resolve(defs, tt.ref)
		if got != tt.want || ok != tt.ok {
			t.Errorf("Resolve(%q) = (%q, %v), want (%q, %v)", tt.ref, got, ok, tt.want, tt.ok)
		}
	}
}

// TestResolveAmbiguousBareNameFails: picking one of two same-named tasks
// would be a coin flip the caller cannot see.
func TestResolveAmbiguousBareNameFails(t *testing.T) {
	defs := defsOf(wf("ci", "build"), wf("prod", "build"))
	if _, ok := Resolve(defs, "build"); ok {
		t.Error("an ambiguous bare name must not resolve")
	}
	if c := AmbiguousRef(defs, "build"); len(c) != 2 || c[0] != "ci:build" || c[1] != "prod:build" {
		t.Errorf("want the sorted candidates, got %v", c)
	}
}

func TestKeysAreSorted(t *testing.T) {
	got := Keys(defsOf(wf("z", "a"), wf("a", "z"), wf("m", "m")))
	want := []string{"a:z", "m:m", "z:a"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("want %v, got %v", want, got)
		}
	}
}
