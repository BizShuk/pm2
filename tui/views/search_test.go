package views

import (
	"strings"
	"testing"
)

func TestSearchBarShowsTheQuery(t *testing.T) {
	out := RenderSearchBar(ViewContext{Width: 80, Searching: true, Search: "ah"}, 80)
	plain := stripANSI(out)
	if !strings.Contains(plain, "/ah") {
		t.Fatalf("prompt should show /ah, got %q", plain)
	}
	if !strings.Contains(plain, "esc") {
		t.Fatalf("prompt should say how to leave, got %q", plain)
	}
}

func TestLeftPaneNamesASearchMiss(t *testing.T) {
	out := RenderLeftPane(ViewContext{Width: 40, Search: "zzz"}, 40, 8)
	if !strings.Contains(out, "no match") || !strings.Contains(out, "/zzz") {
		t.Fatalf("an empty search should name the query, got %q", out)
	}
	plain := RenderLeftPane(ViewContext{Width: 40}, 40, 8)
	if strings.Contains(plain, "no match") || !strings.Contains(plain, "no tasks") {
		t.Fatalf("no query should keep the empty-list line, got %q", plain)
	}
}

func TestFooterAdvertisesSearch(t *testing.T) {
	out := RenderFooter(ViewContext{Width: 160, SortBy: "name"})
	if !strings.Contains(out, "search") {
		t.Fatalf("footer should advertise /, got %q", out)
	}
}

func stripANSI(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			i += 2
			for i < len(s) && s[i] != 'm' {
				i++
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
