package ui

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"orchard/internal/config"
	"orchard/internal/git"
	"orchard/internal/github"
	"orchard/internal/ports"
	"orchard/internal/tmux"
)

// The sidebar's [4] Pull requests and [5] Ports panels show the open PRs of
// the current session's tree and the ports each session's processes listen on.

// Each source refreshes on its own timer, so a slow one never holds up the
// others; gh runs in the background and its results are cached on disk by
// worktree path.
const (
	currentEvery = 300 * time.Millisecond // two local tmux calls
	portsEvery   = 3 * time.Second        // walks /proc, or runs lsof
	prEvery      = 60 * time.Second       // gh calls hit the network
)

type (
	currentMsg string
	portsMsg   []ports.Listener
	prsMsg     struct {
		path string
		prs  []github.PR
		err  error
	}
	openedMsg struct{ err error }
)

// prState is the cached result of the last gh call for a worktree path.
type prState struct {
	PRs     []github.PR `json:"prs"`
	Err     string      `json:"err,omitempty"`
	Fetched time.Time   `json:"fetched"`
	pending bool
}

type infoItem struct {
	guide, text string
	style       lipgloss.Style
	right       string
	url         string
}

// info is the state of the PR and ports panels.
type info struct {
	paths     map[string]string // session → worktree
	listeners []ports.Listener
	tree      []string          // current session's tree, root first
	guides    map[string]string // tree connectors per session
	prs       map[string]*prState

	cursor, offset [2]int // indexed by panel - prPanel
}

func prCacheFile() string { return filepath.Join(config.StateDir(), "prs.json") }

func loadPRCache() map[string]*prState {
	cache := map[string]*prState{}
	if data, err := os.ReadFile(prCacheFile()); err == nil {
		_ = json.Unmarshal(data, &cache)
	}
	return cache
}

func (m *Model) savePRCache() {
	if data, err := json.Marshal(m.info.prs); err == nil && os.MkdirAll(config.StateDir(), 0o755) == nil {
		_ = os.WriteFile(prCacheFile(), data, 0o644)
	}
}

func after(d time.Duration, load func() tea.Msg) tea.Cmd {
	return tea.Tick(d, func(time.Time) tea.Msg { return load() })
}

func (m *Model) loadCurrent() tea.Msg {
	if tty := innerClient(); tty != "" {
		return currentMsg(m.srv.ClientSession(tty))
	}
	return currentMsg("")
}

func (m *Model) loadPorts() tea.Msg {
	listeners := ports.Listening()
	if panes, err := m.srv.PaneSessions(); err == nil {
		for i, l := range listeners {
			listeners[i].Session = listenerSession(m.srv.Socket, l, panes)
		}
	}
	return portsMsg(listeners)
}

// listenerSession is the session whose pane started l: an ancestor pane, or
// else the pane in its $TMUX_PANE when $TMUX is this server (a dev server
// run through a container runtime is reparented to it, but keeps its env).
func listenerSession(socket string, l ports.Listener, panes tmux.Panes) string {
	if name, ok := tmux.SessionOfPID(l.PID, panes.ByPID); ok {
		return name
	}
	if l.TmuxPane != "" && filepath.Base(l.TmuxSocket) == socket {
		return panes.ByID[l.TmuxPane]
	}
	return ""
}

func (m *Model) infoUpdate(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case currentMsg:
		next := after(currentEvery, m.loadCurrent)
		if string(msg) == m.current {
			return next
		}
		m.current, m.follow = string(msg), true
		m.followCurrent()
		return tea.Batch(next, m.retree())
	case portsMsg:
		m.info.listeners = msg
		return after(portsEvery, m.loadPorts)
	case prsMsg:
		st := m.info.prs[msg.path]
		st.PRs, st.Err, st.Fetched, st.pending = msg.prs, "", time.Now(), false
		if msg.err != nil {
			st.Err = msg.err.Error()
		}
		m.savePRCache()
	case openedMsg:
		if msg.err != nil {
			m.msg = "error: " + msg.err.Error()
		}
	}
	return nil
}

func (m *Model) retree() tea.Cmd {
	m.info.tree, m.info.guides = sessionTree(m.current, m.sessions, m.parents)
	return m.fetchPRs(false)
}

// fetchPRs asks gh for the PRs of tree worktrees whose cached result is
// older than prEvery, or all of them with force.
func (m *Model) fetchPRs(force bool) tea.Cmd {
	var cmds []tea.Cmd
	for _, name := range m.info.tree {
		path := m.info.paths[name]
		if path == "" {
			continue
		}
		st := m.info.prs[path]
		if st == nil {
			st = &prState{}
			m.info.prs[path] = st
		}
		if st.pending || !force && time.Since(st.Fetched) < prEvery {
			continue
		}
		st.pending = true
		cmds = append(cmds, func() tea.Msg {
			branch := git.CurrentBranch(path)
			if branch == "" {
				return prsMsg{path: path, err: errors.New("detached HEAD")}
			}
			prs, err := github.OpenPRs(path, branch)
			return prsMsg{path: path, prs: prs, err: err}
		})
	}
	return tea.Batch(cmds...)
}

// sessionTree returns the tree holding current: its root (the session that
// spawned the rest) first, in the sidebar's nesting.
func sessionTree(current string, sessions map[string]bool, parents map[string]string) ([]string, map[string]string) {
	if !sessions[current] {
		return nil, nil
	}
	names := make([]string, 0, len(sessions))
	for name := range sessions {
		names = append(names, name)
	}
	sort.Strings(names)
	rows := make([]row, len(names))
	for i := range names {
		rows[i] = row{repo: i}
	}
	nameOf := func(r row) string { return names[r.repo] }

	root := current
	for i := 0; i < 64; i++ {
		p := parents[root]
		if !sessions[p] || p == root {
			break
		}
		root = p
	}
	var tree []string
	guides := map[string]string{}
	in := false
	for _, r := range nestSessions(rows, nameOf, parents) {
		name := nameOf(r)
		if r.guide == "" {
			if in {
				break
			}
			in = name == root
		}
		if in {
			tree = append(tree, name)
			guides[name] = r.guide
		}
	}
	return tree, guides
}

// infoKey handles keys while the PR or ports panel is focused, like
// sessionKey.
func (m *Model) infoKey(k tea.KeyMsg) (tea.Cmd, bool) {
	items := m.infoItems(m.panel)
	c := &m.info.cursor[m.panel-prPanel]
	switch k.String() {
	case "j", "down":
		*c = min(*c+1, max(len(items)-1, 0))
	case "k", "up":
		*c = max(*c-1, 0)
	case "g", "home":
		*c = 0
	case "G", "end":
		*c = max(len(items)-1, 0)
	case "enter":
		if *c < len(items) && items[*c].url != "" {
			m.msg = "opening " + items[*c].url
			return openURL(items[*c].url), true
		}
	case "r":
		m.msg = "refreshing PRs…"
		return m.fetchPRs(true), true
	case "q", "ctrl+c", "Q", "?", "<", ">", "alt+up", "alt+down", "n", "N", "z", "tab", "1", "2", "3", "4", "5":
		return nil, false
	}
	return nil, true
}

// infoClick selects the row under a click, and opens it when already selected.
func (m *Model) infoClick(panel, i int) tea.Cmd {
	if i >= len(m.infoItems(panel)) {
		return nil
	}
	if m.info.cursor[panel-prPanel] == i {
		return m.key(tea.KeyMsg{Type: tea.KeyEnter})
	}
	m.info.cursor[panel-prPanel] = i
	return nil
}

func openURL(url string) tea.Cmd {
	opener := "xdg-open"
	if runtime.GOOS == "darwin" {
		opener = "open"
	}
	return func() tea.Msg { return openedMsg{err: exec.Command(opener, url).Start()} }
}

func (m *Model) infoItems(panel int) []infoItem {
	if panel == prPanel {
		return m.prItems()
	}
	return m.portItems()
}

func (m *Model) prItems() []infoItem {
	if len(m.info.tree) == 0 {
		return []infoItem{{text: "no session", style: dimStyle}}
	}
	var items []infoItem
	for i, name := range m.info.tree {
		guide := m.info.guides[name]
		head := infoItem{guide: guide, text: name, style: lipgloss.NewStyle()}
		if name == m.current {
			head.style = currentStyle
		}
		st := m.info.prs[m.info.paths[name]]
		switch {
		case st == nil || st.Fetched.IsZero():
			head.right = dimStyle.Render(" …")
		case st.Err != "":
			head.right = " " + waitingStyle.Render("!") + dimStyle.Render(truncate(st.Err, 20))
		case len(st.PRs) == 0:
			head.right = dimStyle.Render(" no PR")
		}
		items = append(items, head)
		if st == nil || st.Err != "" {
			continue
		}
		lead := m.childLead(i)
		for _, pr := range st.PRs {
			item := infoItem{guide: lead, text: fmt.Sprintf("#%d %s", pr.Number, pr.Title), url: pr.URL, style: lipgloss.NewStyle()}
			if pr.IsDraft {
				item.style = dimStyle
				item.right = dimStyle.Render(" draft")
			}
			item.right += checksGlyph(pr.Checks())
			items = append(items, item)
		}
	}
	return items
}

// childLead is the guide for detail rows under tree session i, keeping the
// tree's vertical line running past them to the session's children.
func (m *Model) childLead(i int) string {
	tree, guides := m.info.tree, m.info.guides
	guide := guides[tree[i]]
	if i+1 < len(tree) && len(guides[tree[i+1]]) > len(guide) {
		return continuation(guide) + "│ "
	}
	return continuation(guide) + "  "
}

// continuation is the lead that rows below a tree node continue with.
func continuation(guide string) string {
	if g, ok := strings.CutSuffix(guide, "├── "); ok {
		return g + "│   "
	}
	if g, ok := strings.CutSuffix(guide, "└── "); ok {
		return g + "    "
	}
	return guide
}

func checksGlyph(c github.Checks) string {
	switch c {
	case github.Passing:
		return " " + idleStyle.Render("✓")
	case github.Pending:
		return " " + workingStyle.Render("●")
	case github.Failing:
		return " " + waitingStyle.Render("✗")
	}
	return ""
}

// portItems lists, for each session of the current tree, the listening
// ports its panes started (listenerSession), or else whose process runs
// inside its worktree.
// Sessions rooted at $HOME can't own ports by folder, or they would claim
// every process.
func (m *Model) portItems() []infoItem {
	if len(m.info.tree) == 0 {
		return []infoItem{{text: "no session", style: dimStyle}}
	}
	home, _ := os.UserHomeDir()
	dirs := map[string]string{}
	for name, path := range m.info.paths {
		if path != home && path != "/" {
			dirs[name] = path
		}
	}
	bySession := map[string][]ports.Listener{}
	for _, l := range m.info.listeners {
		owner := l.Session
		if owner == "" {
			owner = ports.Owner(l.Cwd, dirs)
		}
		if owner != "" {
			bySession[owner] = append(bySession[owner], l)
		}
	}
	var items []infoItem
	for i, name := range m.info.tree {
		head := infoItem{guide: m.info.guides[name], text: name, style: lipgloss.NewStyle()}
		if name == m.current {
			head.style = currentStyle
		}
		if len(bySession[name]) == 0 {
			head.right = dimStyle.Render(" no ports")
		}
		items = append(items, head)
		for _, l := range bySession[name] {
			items = append(items, infoItem{
				guide: m.childLead(i), text: fmt.Sprintf(":%d", l.Port), style: workingStyle,
				right: dimStyle.Render(" " + l.Cmd), url: fmt.Sprintf("http://localhost:%d", l.Port),
			})
		}
	}
	return items
}

func (it infoItem) render(sel highlight, w int) string {
	right := truncate(it.right, max(w/2, 0))
	label := truncate(it.text, w-lipgloss.Width(it.guide)-lipgloss.Width(right))
	return fill(dimStyle.Render(it.guide)+it.style.Render(label), right, w, sel)
}

func (m *Model) infoBox(panel int, title string, items []infoItem, height int) string {
	h, w := max(height-2, 0), m.width-2
	focused := m.panel == panel && !m.blurred
	c, o := &m.info.cursor[panel-prPanel], &m.info.offset[panel-prPanel]
	*c = min(*c, max(len(items)-1, 0))
	*o = scroll(*c, *o, len(items), h)
	var lines []string
	for i := *o; i < len(items) && i < *o+h; i++ {
		lines = append(lines, items[i].render(rowLook(i == *c, focused, m.hover == pointer{panel, i}), w))
	}
	return box(title, lines, m.width, height, focused, len(items), *o)
}
