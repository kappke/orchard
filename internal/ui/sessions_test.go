package ui

import (
	"fmt"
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
	// An agent's chat put to sleep keeps its place, folding its tree.
	m.sessions = map[string]bool{"chat": true, "stray": true}
	m.sleeping = map[string]bool{"agent/reviewer": true, "agent/reviewer/chat": true, "api/feat": true}
	order := m.agentOrder()
	if got := names(order, m.agentLabel); got != "reviewer|tester" || order[0].more != 2 {
		t.Errorf("agents with reviewer asleep = %q, more %d", got, order[0].more)
	}
}

func TestBlurredHighlightsCurrent(t *testing.T) {
	m := &Model{
		cfg:      &config.Config{Agents: []config.Agent{{Name: "reviewer"}}},
		sessions: map[string]bool{"api": true, "agent/reviewer": true},
		current:  "agent/reviewer",
		scanned:  true, follow: true, width: 30, panel: sessionsPanel, blurred: true,
	}
	m.followCurrent()
	if m.panel != agentsPanel {
		t.Errorf("panel = %d after following into an agent's chat", m.panel)
	}
	m.panel = sessionsPanel // the cursor left on api must not show while blurred
	if got := m.sessionLook(sessionsPanel, 0, 0, "api"); got != noCursor {
		t.Errorf("api look = %d while the current session is the reviewer", got)
	}
	if got := m.sessionLook(agentsPanel, 0, 5, "agent/reviewer"); got != blurredCursor {
		t.Errorf("reviewer look = %d, want highlighted", got)
	}
	m.blurred = false
	if got := m.sessionLook(sessionsPanel, 0, 0, "api"); got != focusedCursor {
		t.Errorf("focused cursor look = %d", got)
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

func TestSleepingLast(t *testing.T) {
	m := &Model{
		cfg:      &config.Config{},
		sessions: map[string]bool{"a": true, "z": true},
		sleeping: map[string]bool{"b": true, "b/1": true, "b/2": true, "c": true, "z/kid": true},
		parents:  map[string]string{"b/1": "b", "b/2": "b/1", "z/kid": "z"},
		scanned:  true,
		width:    40,
	}
	order := m.sessionOrder()
	var names []string
	for _, r := range order {
		switch {
		case r.divider:
			names = append(names, "--")
		case r.more > 0:
			names = append(names, fmt.Sprintf("%s+%d", m.sessionNameOf(r), r.more))
		default:
			names = append(names, m.sessionNameOf(r))
		}
	}
	// A sleeping child of a running session is a sleeping tree of its own.
	if got := strings.Join(names, " "); got != "a z -- b+2 c z/kid" {
		t.Fatalf("order = %q", got)
	}
	if line := m.renderSession(order[3], "b", noCursor, 40); !strings.HasSuffix(strings.TrimRight(line, " "), "+2") {
		t.Errorf("folded tree row = %q", line)
	}
	if line := m.renderSession(order[5], "z/kid", noCursor, 40); !strings.Contains(line, "↳z") {
		t.Errorf("sleeping child of a running session = %q", line)
	}

	// A sleeping session of a repo hidden from [3] (not picked, and no
	// session running to show it) is still listed.
	m.repos = []git.Repo{{Name: "app", Path: "/r/app", Worktrees: []git.Worktree{{Path: "/r/app", Main: true}}}, {Name: "web", Path: "/r/web", Worktrees: []git.Worktree{{Path: "/r/web", Main: true}}}}
	m.picked = map[string]bool{"/r/web": true}
	m.sleeping["app"] = true
	var listed []string
	for _, r := range m.sessionOrder() {
		listed = append(listed, m.sessionNameOf(r))
	}
	if !strings.Contains(strings.Join(listed, " "), " app") {
		t.Errorf("sleeping session of a hidden repo not listed: %q", listed)
	}
	delete(m.sleeping, "app")
	m.repos, m.picked = nil, nil

	m.panel, m.sessCursor = sessionsPanel, 1
	m.sessionKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	if m.sessCursor != 3 {
		t.Errorf("j from z: cursor %d, want 3 (over the divider)", m.sessCursor)
	}
	m.sessionKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'k'}})
	if m.sessCursor != 1 {
		t.Errorf("k from b: cursor %d, want 1", m.sessCursor)
	}
}
