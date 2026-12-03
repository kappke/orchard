package ui

import (
	"strings"
	"testing"
)

func TestNestSessions(t *testing.T) {
	names := []string{"a", "b", "c", "d", "e"}
	var order []row
	for i := range names {
		order = append(order, row{repo: i})
	}
	nameOf := func(r row) string { return names[r.repo] }
	parents := map[string]string{"c": "a", "d": "c", "b": "a", "e": "gone"}

	var got []string
	for _, r := range nestSessions(order, nameOf, parents) {
		got = append(got, r.guide+nameOf(r))
	}
	want := "a|├── b|└── c|    └── d|e"
	if strings.Join(got, "|") != want {
		t.Fatalf("got %q, want %q", strings.Join(got, "|"), want)
	}
}

func TestNestSessionsCycle(t *testing.T) {
	names := []string{"a", "b"}
	order := []row{{repo: 0}, {repo: 1}}
	got := nestSessions(order, func(r row) string { return names[r.repo] }, map[string]string{"a": "b", "b": "a"})
	if len(got) != 2 {
		t.Fatalf("got %d rows, want 2", len(got))
	}
}

func TestSessionTree(t *testing.T) {
	sessions := map[string]bool{"a": true, "b": true, "c": true, "x": true, "y": true}
	parents := map[string]string{"b": "a", "c": "b", "y": "x"}
	tree, guides := sessionTree("c", sessions, parents)
	if got := strings.Join(tree, ","); got != "a,b,c" {
		t.Fatalf("tree = %s, want a,b,c", got)
	}
	if guides["c"] != "    └── " {
		t.Fatalf("guide of c = %q", guides["c"])
	}
	if tree, _ := sessionTree("gone", sessions, parents); tree != nil {
		t.Fatalf("tree for a dead session = %v", tree)
	}
}

func TestContinuation(t *testing.T) {
	for guide, want := range map[string]string{"": "", "├── ": "│   ", "│   └── ": "│       "} {
		if got := continuation(guide); got != want {
			t.Errorf("continuation(%q) = %q, want %q", guide, got, want)
		}
	}
}
