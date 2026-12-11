package ui

import (
	tea "github.com/charmbracelet/bubbletea"
	"orchard/internal/ports"
	"orchard/internal/tmux"
	"strings"
	"testing"

	"orchard/internal/config"
	"orchard/internal/git"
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

func TestFollowCurrent(t *testing.T) {
	m := &Model{
		cfg: &config.Config{Roots: []string{"/r"}},
		repos: []git.Repo{{Name: "app", Path: "/r/app", Worktrees: []git.Worktree{
			{Path: "/r/app", Main: true},
			{Path: "/r/app-feat"},
		}}},
		expanded: map[string]bool{"/r/app": true},
		sessions: map[string]bool{"app": true, "app/app-feat": true, "chat": true},
		current:  "chat",
		scanned:  true,
		follow:   true,
	}
	m.followCurrent()
	if r, _ := m.selectedSession(m.sessionOrder()); m.sessionNameOf(r) != "chat" {
		t.Fatalf("sessions cursor on %q, want chat", m.sessionNameOf(r))
	}
	if m.follow {
		t.Fatal("still following after the session was found")
	}

	m.current, m.follow = "app/app-feat", true
	m.followCurrent()
	if r, _ := m.selectedSession(m.sessionOrder()); m.sessionNameOf(r) != "app/app-feat" {
		t.Fatalf("sessions cursor on %q, want app/app-feat", m.sessionNameOf(r))
	}
	if r, _ := m.selected(); m.sessionNameOf(r) != "app/app-feat" {
		t.Fatalf("repos cursor on row %+v, want the app-feat worktree", r)
	}

	m.current, m.follow = "not-listed-yet", true
	m.followCurrent()
	if !m.follow {
		t.Fatal("stopped following a session that isn't listed yet")
	}
}

func TestListenerSession(t *testing.T) {
	panes := tmux.Panes{ByPID: map[int]string{}, ByID: map[string]string{"%55": "chat"}}
	for name, tc := range map[string]struct {
		l    ports.Listener
		want string
	}{
		"pane env on this server": {ports.Listener{PID: 1, TmuxSocket: "/run/tmux-1000/work", TmuxPane: "%55"}, "chat"},
		"pane env on another":     {ports.Listener{PID: 1, TmuxSocket: "/run/tmux-1000/default", TmuxPane: "%55"}, ""},
		"closed pane":             {ports.Listener{PID: 1, TmuxSocket: "/run/tmux-1000/work", TmuxPane: "%9"}, ""},
		"no env":                  {ports.Listener{PID: 1}, ""},
	} {
		if got := listenerSession("work", tc.l, panes); got != tc.want {
			t.Errorf("%s: got %q, want %q", name, got, tc.want)
		}
	}
}

func TestSessionsBoxCountsHidden(t *testing.T) {
	m := &Model{
		cfg:      &config.Config{},
		sessions: map[string]bool{"a": true, "b": true, "c": true, "d": true, "e": true},
		scanned:  true,
		width:    30,
	}
	order := m.sessionOrder()
	if last := lastLine(m.sessionsBox(sessionsPanel, "[2]─Sessions", order, 5)); !strings.Contains(last, "+2 sessions") {
		t.Fatalf("3 of 5 shown, bottom border = %q", last)
	}
	if last := lastLine(m.sessionsBox(sessionsPanel, "[2]─Sessions", order, 6)); !strings.Contains(last, "+1 session ") {
		t.Fatalf("4 of 5 shown, bottom border = %q", last)
	}
	if last := lastLine(m.sessionsBox(sessionsPanel, "[2]─Sessions", order, 7)); strings.Contains(last, "+") {
		t.Fatalf("all shown, bottom border = %q", last)
	}
}

func lastLine(s string) string { return s[strings.LastIndex(s, "\n")+1:] }

func TestAgentsPanel(t *testing.T) {
	m := &Model{
		cfg: &config.Config{Agents: []config.Agent{{Name: "reviewer"}, {Name: "tester"}}},
		sessions: map[string]bool{
			"chat": true, "agent/reviewer": true, "agent/reviewer/chat": true, "api/feat": true, "stray": true,
		},
		parents: map[string]string{"agent/reviewer/chat": "agent/reviewer", "api/feat": "agent/reviewer/chat", "stray": "chat"},
		scanned: true,
		width:   40,
	}
	names := func(order []row, label func(string) string) string {
		var out []string
		for _, r := range order {
			out = append(out, r.guide+label(m.sessionNameOf(r)))
		}
		return strings.Join(out, "|")
	}
	same := func(s string) string { return s }
	if got := names(m.sessionOrder(), same); got != "chat|└── stray" {
		t.Errorf("sessions = %q", got)
	}
	// tester isn't running yet: listed anyway, enter starts it.
	if got := names(m.agentOrder(), m.agentLabel); got != "reviewer|└── chat|    └── api/feat|tester" {
		t.Errorf("agents = %q", got)
	}
}

func TestFoldPanels(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	m := &Model{
		cfg:      &config.Config{},
		sessions: map[string]bool{"chat": true},
		scanned:  true, width: 30, height: 20, panel: prPanel,
		expanded: map[string]bool{}, dirOpen: map[string]bool{}, picked: map[string]bool{},
		hover: noPointer,
	}
	m.toggleFold(prPanel)
	view := m.View()
	if !strings.Contains(view, "╶─[4]─Pull requests ▸") || strings.Contains(view, "╭─[4]") {
		t.Fatalf("PRs not folded:\n%s", view)
	}
	if lines := strings.Count(view, "\n"); lines != m.height-1 {
		t.Errorf("view has %d lines, want %d", lines+1, m.height)
	}
	if got := loadFolded(); !got[prPanel] || len(got) != 1 {
		t.Errorf("saved folds = %v", got)
	}
	m.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'4'}})
	if m.folded[prPanel] || len(loadFolded()) != 0 {
		t.Errorf("4 didn't unfold [4]: %v", m.folded)
	}
}
