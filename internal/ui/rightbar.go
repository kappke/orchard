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

// The right bar (`orchard rightbar`) shows the open PRs of the current
// session's tree and the ports each session's processes listen on.

const (
	prPanel = iota
	portsPanel
)

// Each source refreshes on its own timer, so a slow one never holds up the
// others; gh runs in the background and its results are cached on disk by
// worktree path.
const (
	currentEvery  = 300 * time.Millisecond // two local tmux calls
	sessionsEvery = 2 * time.Second
	portsEvery    = 3 * time.Second  // walks /proc
	prEvery       = 60 * time.Second // gh calls hit the network
)

type (
	currentMsg  string
	sessionsMsg struct {
		sessions       map[string]bool
		paths, parents map[string]string
	}
	portsMsg []ports.Listener
	prsMsg   struct {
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

type rightItem struct {
	guide, text string
	style       lipgloss.Style
	right       string
	url         string
}

type Rightbar struct {
	cfg *config.Config
	srv tmux.Server

	current   string
	sessions  map[string]bool
	paths     map[string]string // session → worktree
	parents   map[string]string
	listeners []ports.Listener
	tree      []string          // current session's tree, root first
	guides    map[string]string // tree connectors per session
	prs       map[string]*prState

	panel          int
	cursor, offset [2]int
	blurred        bool
	width, height  int
	regions        []region // panel boxes as last drawn, for clicks
	hover          pointer  // row under the mouse
	msg            string
	update         updateWatch
}

func RunRightbar(cfg *config.Config) error {
	m := &Rightbar{cfg: cfg, srv: tmux.Server{Socket: cfg.Socket}, prs: loadPRCache(), hover: noPointer,
		update: newUpdateWatch()}
	_, err := tea.NewProgram(m, tea.WithAltScreen(), tea.WithReportFocus(), tea.WithMouseAllMotion()).Run()
	return err
}

func prCacheFile() string { return filepath.Join(config.StateDir(), "prs.json") }

func loadPRCache() map[string]*prState {
	cache := map[string]*prState{}
	if data, err := os.ReadFile(prCacheFile()); err == nil {
		_ = json.Unmarshal(data, &cache)
	}
	return cache
}

func (m *Rightbar) savePRCache() {
	if data, err := json.Marshal(m.prs); err == nil && os.MkdirAll(config.StateDir(), 0o755) == nil {
		_ = os.WriteFile(prCacheFile(), data, 0o644)
	}
}

func (m *Rightbar) Init() tea.Cmd {
	return tea.Batch(m.loadCurrent, m.loadSessions, m.loadPorts)
}

func after(d time.Duration, load func() tea.Msg) tea.Cmd {
	return tea.Tick(d, func(time.Time) tea.Msg { return load() })
}

func (m *Rightbar) loadCurrent() tea.Msg {
	if tty := innerClient(); tty != "" {
		return currentMsg(m.srv.ClientSession(tty))
	}
	return currentMsg("")
}

func (m *Rightbar) loadSessions() tea.Msg {
	msg := sessionsMsg{sessions: m.srv.Sessions(), paths: m.srv.SessionPaths()}
	msg.parents, _ = loadInbox(m.srv, msg.sessions)
	return msg
}

func (m *Rightbar) loadPorts() tea.Msg { return portsMsg(ports.Listening()) }

func (m *Rightbar) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tea.FocusMsg:
		m.blurred = false
	case tea.BlurMsg:
		m.blurred, m.hover = true, noPointer
	case currentMsg:
		next := after(currentEvery, m.loadCurrent)
		if string(msg) == m.current {
			return m, next
		}
		m.current = string(msg)
		return m, tea.Batch(next, m.retree())
	case sessionsMsg:
		m.sessions, m.paths, m.parents = msg.sessions, msg.paths, msg.parents
		return m, tea.Batch(after(sessionsEvery, m.loadSessions), m.retree(), m.update.check(&m.msg))
	case spinMsg:
		return m, m.update.step(&m.msg)
	case portsMsg:
		m.listeners = msg
		return m, after(portsEvery, m.loadPorts)
	case prsMsg:
		st := m.prs[msg.path]
		st.PRs, st.Err, st.Fetched, st.pending = msg.prs, "", time.Now(), false
		if msg.err != nil {
			st.Err = msg.err.Error()
		}
		m.savePRCache()
	case openedMsg:
		if msg.err != nil {
			m.msg = "error: " + msg.err.Error()
		}
	case tea.KeyMsg:
		m.hover = noPointer
		return m, m.key(msg)
	case tea.MouseMsg:
		return m, m.mouse(msg)
	}
	return m, nil
}

// mouse: the wheel moves the cursor of the panel under the pointer; a click
// focuses that panel and selects the row, and a click on the selected row
// opens it.
func (m *Rightbar) mouse(msg tea.MouseMsg) tea.Cmd {
	panel, row, ok := hit(m.regions, msg.Y)
	if msg.Action == tea.MouseActionMotion {
		m.hover = noPointer
		if ok && row >= 0 {
			m.hover = pointer{panel, m.offset[panel] + row}
		}
		return nil
	}
	if !ok || msg.Action != tea.MouseActionPress {
		return nil
	}
	m.panel = panel
	switch msg.Button {
	case tea.MouseButtonWheelUp:
		return m.key(tea.KeyMsg{Type: tea.KeyUp})
	case tea.MouseButtonWheelDown:
		return m.key(tea.KeyMsg{Type: tea.KeyDown})
	case tea.MouseButtonLeft:
	default:
		return nil
	}
	i := m.offset[panel] + row
	if row < 0 || i >= len(m.items(panel)) {
		return nil
	}
	if m.cursor[panel] == i {
		return m.key(tea.KeyMsg{Type: tea.KeyEnter})
	}
	m.cursor[panel] = i
	return nil
}

func (m *Rightbar) retree() tea.Cmd {
	m.tree, m.guides = sessionTree(m.current, m.sessions, m.parents)
	return m.fetchPRs(false)
}

// fetchPRs asks gh for the PRs of tree worktrees whose cached result is
// older than prEvery, or all of them with force.
func (m *Rightbar) fetchPRs(force bool) tea.Cmd {
	var cmds []tea.Cmd
	for _, name := range m.tree {
		path := m.paths[name]
		if path == "" {
			continue
		}
		st := m.prs[path]
		if st == nil {
			st = &prState{}
			m.prs[path] = st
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

func (m *Rightbar) key(k tea.KeyMsg) tea.Cmd {
	m.msg = ""
	items := m.items(m.panel)
	c := &m.cursor[m.panel]
	switch k.String() {
	case "q", "Q", "ctrl+c":
		return quit()
	case "1", "2":
		return focusPane("sidebar", k.String())
	case "3":
		m.panel = prPanel
	case "4":
		m.panel = portsPanel
	case "tab":
		if m.panel == prPanel {
			m.panel = portsPanel
		} else {
			return focusPane("sidebar", "1")
		}
	case "shift+tab":
		if m.panel == portsPanel {
			m.panel = prPanel
		} else {
			return focusPane("work")
		}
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
			return openURL(items[*c].url)
		}
	case "r":
		m.msg = "refreshing PRs…"
		return m.fetchPRs(true)
	}
	return nil
}

func openURL(url string) tea.Cmd {
	opener := "xdg-open"
	if runtime.GOOS == "darwin" {
		opener = "open"
	}
	return func() tea.Msg { return openedMsg{err: exec.Command(opener, url).Start()} }
}

func (m *Rightbar) items(panel int) []rightItem {
	if panel == prPanel {
		return m.prItems()
	}
	return m.portItems()
}

func (m *Rightbar) prItems() []rightItem {
	if len(m.tree) == 0 {
		return []rightItem{{text: "no session", style: dimStyle}}
	}
	var items []rightItem
	for i, name := range m.tree {
		guide := m.guides[name]
		head := rightItem{guide: guide, text: name, style: lipgloss.NewStyle()}
		if name == m.current {
			head.style = currentStyle
		}
		st := m.prs[m.paths[name]]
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
			item := rightItem{guide: lead, text: fmt.Sprintf("#%d %s", pr.Number, pr.Title), url: pr.URL, style: lipgloss.NewStyle()}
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
func (m *Rightbar) childLead(i int) string {
	guide := m.guides[m.tree[i]]
	if i+1 < len(m.tree) && len(m.guides[m.tree[i+1]]) > len(guide) {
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
// ports whose process runs inside its worktree. Sessions rooted at $HOME
// can't own ports, or they would claim every process.
func (m *Rightbar) portItems() []rightItem {
	if len(m.tree) == 0 {
		return []rightItem{{text: "no session", style: dimStyle}}
	}
	home, _ := os.UserHomeDir()
	dirs := map[string]string{}
	for name, path := range m.paths {
		if path != home && path != "/" {
			dirs[name] = path
		}
	}
	bySession := map[string][]ports.Listener{}
	for _, l := range m.listeners {
		if owner := ports.Owner(l.Cwd, dirs); owner != "" {
			bySession[owner] = append(bySession[owner], l)
		}
	}
	var items []rightItem
	for i, name := range m.tree {
		head := rightItem{guide: m.guides[name], text: name, style: lipgloss.NewStyle()}
		if name == m.current {
			head.style = currentStyle
		}
		if len(bySession[name]) == 0 {
			head.right = dimStyle.Render(" no ports")
		}
		items = append(items, head)
		for _, l := range bySession[name] {
			items = append(items, rightItem{
				guide: m.childLead(i), text: fmt.Sprintf(":%d", l.Port), style: workingStyle,
				right: dimStyle.Render(" " + l.Cmd), url: fmt.Sprintf("http://localhost:%d", l.Port),
			})
		}
	}
	return items
}

func (it rightItem) render(sel highlight, w int) string {
	right := truncate(it.right, max(w/2, 0))
	label := truncate(it.text, w-lipgloss.Width(it.guide)-lipgloss.Width(right))
	return fill(dimStyle.Render(it.guide)+it.style.Render(label), right, w, sel)
}

func (m *Rightbar) View() string {
	if m.width == 0 {
		return ""
	}
	avail := max(m.height-1, 1)
	prs, portList := m.prItems(), m.portItems()

	portsHeight := min(len(portList)+2, max(avail/2, 3))
	prHeight := avail - portsHeight
	if prHeight < 3 {
		// Too short for both: show only the focused panel.
		prHeight, portsHeight = avail, avail
		if m.panel == prPanel {
			portsHeight = 0
		} else {
			prHeight = 0
		}
	}
	m.regions = layout(region{prPanel, 0, prHeight}, region{portsPanel, 0, portsHeight})
	var panels []string
	if prHeight > 0 {
		panels = append(panels, m.panelBox(prPanel, "[3]─Pull requests", prs, prHeight))
	}
	last := prPanel
	if portsHeight > 0 {
		panels = append(panels, m.panelBox(portsPanel, "[4]─Ports", portList, portsHeight))
		last = portsPanel
	}
	panels[len(panels)-1] = m.update.inBorder(panels[len(panels)-1], m.width, m.panel == last && !m.blurred)
	footer := m.msg
	if footer == "" {
		footer = "⏎ open · r refresh · tab next panel"
	}
	return strings.Join(panels, "\n") + "\n" + dimStyle.Render(truncate(footer, m.width))
}

func (m *Rightbar) panelBox(panel int, title string, items []rightItem, height int) string {
	h, w := max(height-2, 0), m.width-2
	focused := m.panel == panel
	m.cursor[panel] = min(m.cursor[panel], max(len(items)-1, 0))
	m.offset[panel] = scroll(m.cursor[panel], m.offset[panel], len(items), h)
	var lines []string
	for i := m.offset[panel]; i < len(items) && i < m.offset[panel]+h; i++ {
		lines = append(lines, items[i].render(rowLook(i == m.cursor[panel], focused && !m.blurred, m.hover == pointer{panel, i}), w))
	}
	return box(title, lines, m.width, height, focused && !m.blurred, len(items), m.offset[panel])
}
