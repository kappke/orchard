package ui

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"orchard/internal/config"
	"orchard/internal/git"
	"orchard/internal/inbox"
	"orchard/internal/launch"
	"orchard/internal/notice"
	"orchard/internal/status"
	"orchard/internal/tmux"
	"orchard/internal/workspace"
)

const (
	refreshEvery   = 2 * time.Second  // sessions and Claude status
	worktreesEvery = 10 * time.Second // worktree lists of the repos on screen
)

type mode int

const (
	normal mode = iota
	newWorktree
	newSession
	sessionName
	renameSession
	confirming
	filtering
	help
)

const (
	agentsPanel = iota
	sessionsPanel
	reposPanel
	prPanel
	portsPanel
)

type row struct {
	repo    int    // -1 for folder rows and repo-less sessions
	wt      int    // -1 for the repo header
	dir     string // folder path relative to root, for folder rows
	session string // name of a session outside any repo (sessions panel only)
	guide   string // tree connectors drawn before the row (├── , │   , …)
	more    int    // sleeping sessions folded under this sleeping root
	divider bool   // the line between running and sleeping sessions
}

func (r row) isDir() bool { return r.repo < 0 && r.session == "" && !r.divider }

type (
	reposMsg     []git.Repo
	tickMsg      struct{}
	worktreeTick struct{}
	worktreesMsg map[string][]git.Worktree // repo path → worktrees
	snapshotMsg  struct {
		sessions map[string]bool
		states   map[string]status.State
		paths    map[string]string // session → its folder
		parents  map[string]string // spawned session → session that spawned it
		unread   map[string]int    // session → queued messages
		notices  int               // unread notifications
		sleeping map[string]string // sleeping session → session that spawned it
		slept    []string          // put to sleep for going unused (sleep_after)
	}
	spinMsg struct{}
	doneMsg struct {
		msg    string
		err    error
		rescan bool
	}
)

type Model struct {
	cfg *config.Config
	srv tmux.Server

	repos    []git.Repo
	accounts map[string]string // repo path → account name
	expanded map[string]bool   // repo paths showing their worktrees
	dirOpen  map[string]bool   // folders open in the all-repos tree
	sessions map[string]bool
	sleeping map[string]bool // sessions put to sleep: listed dimmed, enter wakes them
	states   map[string]status.State
	current  string
	follow   bool // current changed: move the cursors to it once it is listed
	parents  map[string]string
	unread   map[string]int
	notices  int // unread notifications
	scanned  bool
	unknown  map[string]bool // sessions seen that match no known worktree
	focus    string          // row key to select after the next scan
	picked   map[string]bool // repo paths shown in the sidebar; empty = all
	showAll  bool

	panel                    int
	blurred                  bool         // the work pane has tmux focus, not the sidebar
	cursor, offset           int          // repos panel
	sessCursor, sessOffset   int          // sessions panel
	agentCursor, agentOffset int          // agents panel
	folded                   map[int]bool // panels shrunk to their title line (z)
	width, height            int
	regions                  []region // panel boxes as last drawn, for clicks
	hover                    pointer  // row under the mouse
	info                     info     // [4] and [5]

	mode   mode
	input  string
	target string // folder of the new session, or session being renamed
	filter string
	prompt string         // question shown while confirming
	onYes  func() tea.Cmd // action run when the answer is y
	msg    string
	update updateWatch
}

func Run(cfg *config.Config) error {
	picked, err := config.LoadProjects()
	if err != nil {
		return err
	}
	m := &Model{
		picked:   picked,
		cfg:      cfg,
		srv:      tmux.Server{Socket: cfg.Socket},
		expanded: map[string]bool{},
		unknown:  map[string]bool{},
		dirOpen:  map[string]bool{},
		sessions: map[string]bool{},
		states:   map[string]status.State{},
		msg:      "scanning…",
		panel:    reposPanel,
		hover:    noPointer,
		update:   newUpdateWatch(),
		info:     info{prs: loadPRCache()},
		folded:   loadFolded(),
	}
	_, err = tea.NewProgram(m, tea.WithAltScreen(), tea.WithReportFocus(), tea.WithMouseAllMotion()).Run()
	return err
}

func (m *Model) Init() tea.Cmd {
	return tea.Batch(m.scan(), m.snapshot(), tick(), worktreeTimer(), m.loadCurrent, m.loadPorts)
}

func worktreeTimer() tea.Cmd {
	return tea.Tick(worktreesEvery, func(time.Time) tea.Msg { return worktreeTick{} })
}

// refreshWorktrees re-lists worktrees without rescanning the filesystem for
// repos: only the repos on screen, or every repo with all=true.
func (m *Model) refreshWorktrees(all bool) tea.Cmd {
	var paths []string
	for _, r := range m.repos {
		if all || m.visible(r) {
			paths = append(paths, r.Path)
		}
	}
	return func() tea.Msg {
		out := make(worktreesMsg, len(paths))
		var mu sync.Mutex
		var wg sync.WaitGroup
		for _, p := range paths {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if wts, err := git.ListWorktrees(p); err == nil && len(wts) > 0 {
					mu.Lock()
					out[p] = wts
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		return out
	}
}

func tick() tea.Cmd {
	return tea.Tick(refreshEvery, func(time.Time) tea.Msg { return tickMsg{} })
}

func (m *Model) scan() tea.Cmd {
	roots, prune := m.cfg.Roots, m.cfg.Prune
	return func() tea.Msg { return reposMsg(git.Scan(roots, prune)) }
}

func (m *Model) snapshot() tea.Cmd {
	srv, cfg := m.srv, m.cfg
	return func() tea.Msg {
		// An agent's chat stays listed: killed, it comes back fresh.
		_ = workspace.EnsureAgents(cfg, srv)
		slept, _ := workspace.SleepIdle(cfg, srv, time.Now())
		_ = workspace.SaveSnapshot(srv)
		snap := snapshotMsg{sessions: srv.Sessions(), states: status.ReadAll(), paths: srv.SessionPaths(), slept: slept}
		snap.parents, snap.unread = loadInbox(srv, snap.sessions)
		snap.notices = notice.Unread()
		snap.sleeping = loadSleeping(srv.Socket, snap.sessions)
		return snap
	}
}

// loadSleeping maps each sleeping session that isn't running again (woken
// by hand, or a new session under its name) to its parent.
func loadSleeping(socket string, running map[string]bool) map[string]string {
	sleeping := map[string]string{}
	for _, s := range workspace.Sleeping(socket) {
		if !running[s.Name] {
			sleeping[s.Name] = s.Parent
		}
	}
	return sleeping
}

// loadInbox returns, for running sessions, the session that spawned each
// one and the number of queued messages.
func loadInbox(srv tmux.Server, sessions map[string]bool) (parents map[string]string, unread map[string]int) {
	parents, unread = map[string]string{}, map[string]int{}
	ids := srv.SessionIDs()
	for name := range sessions {
		key := status.Key(srv.Socket, name)
		if meta, ok := inbox.LoadMeta(key); ok && meta.Parent != "" {
			parents[name] = meta.ParentName(ids)
		}
		if n := inbox.Count(key); n > 0 {
			unread[name] = n
		}
	}
	return parents, unread
}

func innerClient() string {
	for _, tty := range innerClients() {
		return tty
	}
	return ""
}

func innerClients() []string {
	var ttys []string
	for _, tty := range tmux.WorkPanes() {
		ttys = append(ttys, tty)
	}
	return ttys
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tea.FocusMsg:
		m.blurred = false
	case tea.BlurMsg:
		m.blurred, m.hover = true, noPointer
	case tickMsg:
		return m, tea.Batch(m.snapshot(), tick())
	case spinMsg:
		return m, m.update.step(&m.msg)
	case worktreeTick:
		return m, tea.Batch(m.refreshWorktrees(false), worktreeTimer())
	case worktreesMsg:
		key := m.selectedKey()
		for i, r := range m.repos {
			if wts, ok := msg[r.Path]; ok {
				m.repos[i].Worktrees = wts
			}
		}
		m.placeUnknown()
		m.restore(key)
		m.followCurrent()
	case snapshotMsg:
		spin := m.update.check(&m.msg)
		// A session for a worktree we don't know yet (just spawned, or in a
		// project just created): rescan so it can be placed.
		refresh := m.scanned && m.hasNewUnknown(msg.sessions)
		m.expandNewSessions(msg.sessions)
		m.sessions, m.states, m.info.paths = msg.sessions, msg.states, msg.paths
		m.parents, m.unread, m.notices = msg.parents, msg.unread, msg.notices
		m.sleeping = map[string]bool{}
		for name, parent := range msg.sleeping {
			m.sleeping[name] = true
			if parent != "" {
				m.parents[name] = parent
			}
		}
		if len(msg.slept) > 0 {
			m.msg = "asleep (unused " + m.cfg.SleepAfter + "): " + strings.Join(msg.slept, ", ")
		}
		m.followCurrent()
		cmds := []tea.Cmd{spin, m.retree()}
		if refresh {
			m.unknown = m.unknownSessions(m.sessions)
			cmds = append(cmds, m.scan())
		}
		return m, tea.Batch(cmds...)
	case reposMsg:
		m.setRepos(msg)
	case doneMsg:
		m.msg = msg.msg
		if msg.err != nil {
			first, _, _ := strings.Cut(msg.err.Error(), "\n")
			m.msg = "error: " + strings.TrimPrefix(first, "fatal: ")
		}
		cmds := []tea.Cmd{m.snapshot()}
		if msg.rescan {
			m.unknown = m.unknownSessions(m.sessions)
			cmds = append(cmds, m.scan())
		}
		return m, tea.Batch(cmds...)
	case tea.KeyMsg:
		m.hover = noPointer
		return m, m.key(msg)
	case tea.MouseMsg:
		return m, m.mouse(msg)
	case currentMsg, portsMsg, prsMsg, openedMsg:
		return m, m.infoUpdate(msg)
	}
	return m, nil
}

// mouse: the wheel moves the cursor of the panel under the pointer; a click
// focuses that panel and opens the session or worktree under it (creating
// the session when needed), or opens / closes a repo or folder. In the PR
// and ports panels a click selects, and a click on the selected row opens it.
func (m *Model) mouse(msg tea.MouseMsg) tea.Cmd {
	panel, row, ok := hit(m.regions, msg.Y)
	if msg.Action == tea.MouseActionMotion {
		m.hover = noPointer
		if ok && row >= 0 {
			m.hover = pointer{panel, m.panelOffset(panel) + row}
		}
		return nil
	}
	if !ok || m.mode != normal || msg.Action != tea.MouseActionPress {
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
	if m.folded[panel] {
		m.toggleFold(panel)
		return nil
	}
	if row < 0 {
		return nil
	}
	if panel >= prPanel {
		return m.infoClick(panel, m.panelOffset(panel)+row)
	}
	if panel == sessionsPanel || panel == agentsPanel {
		order, cursor, offset := m.sessionList(panel)
		i := *offset + row
		if i >= len(order) {
			return nil
		}
		*cursor = i
		return m.key(tea.KeyMsg{Type: tea.KeyEnter})
	}
	rows := m.rows()
	i := m.offset + row
	if i >= len(rows) {
		return nil
	}
	m.cursor = i
	if rows[i].wt < 0 {
		return m.key(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}})
	}
	return m.key(tea.KeyMsg{Type: tea.KeyEnter})
}

func (m *Model) panelOffset(panel int) int {
	switch panel {
	case sessionsPanel:
		return m.sessOffset
	case agentsPanel:
		return m.agentOffset
	case reposPanel:
		return m.offset
	}
	return m.info.offset[panel-prPanel]
}

func (m *Model) setRepos(repos []git.Repo) {
	key := m.selectedKey()
	m.repos = repos
	m.accounts = map[string]string{}
	for _, r := range repos {
		m.accounts[r.Path], _ = m.cfg.AccountFor(r.Path)
		if !m.scanned && m.repoHasSession(r) {
			m.expanded[r.Path] = true
		}
	}
	if m.scanned {
		m.placeUnknown()
	}
	m.scanned = true
	if m.msg == "scanning…" {
		m.msg = fmt.Sprintf("%d repos", len(repos))
	}
	if m.focus != "" {
		key, m.focus = m.focus, ""
	}
	m.restore(key)
}

// placeUnknown opens repos whose sessions only now match a worktree (just
// spawned, or a project just created).
func (m *Model) placeUnknown() {
	for _, r := range m.repos {
		for _, wt := range r.Worktrees {
			if m.unknown[tmux.SessionName(r.Name, wt)] {
				m.expanded[r.Path] = true
				m.openDirsFor(r.Path)
			}
		}
	}
	m.unknown = m.unknownSessions(m.sessions)
}

// knownSessions is the session name of every known worktree.
func (m *Model) knownSessions() map[string]bool {
	known := map[string]bool{}
	for _, r := range m.repos {
		for _, wt := range r.Worktrees {
			known[tmux.SessionName(r.Name, wt)] = true
		}
	}
	return known
}

func (m *Model) unknownSessions(sessions map[string]bool) map[string]bool {
	known := m.knownSessions()
	unknown := map[string]bool{}
	for name := range sessions {
		if !known[name] {
			unknown[name] = true
		}
	}
	return unknown
}

// hasNewUnknown reports sessions that match no worktree and weren't seen
// before, so sessions that never match (like "home") don't refresh forever.
func (m *Model) hasNewUnknown(sessions map[string]bool) bool {
	for name := range m.unknownSessions(sessions) {
		if !m.unknown[name] {
			return true
		}
	}
	return false
}

// expandNewSessions opens repos that just gained a session, so new sessions
// are visible without overriding repos the user collapsed on purpose.
func (m *Model) expandNewSessions(next map[string]bool) {
	for _, r := range m.repos {
		for _, wt := range r.Worktrees {
			name := tmux.SessionName(r.Name, wt)
			if next[name] && !m.sessions[name] {
				m.expanded[r.Path] = true
				m.openDirsFor(r.Path)
			}
		}
	}
}

func (m *Model) key(k tea.KeyMsg) tea.Cmd {
	switch m.mode {
	case newWorktree:
		return m.promptKey(k, func(branch string) tea.Cmd { return m.addWorktree(branch) })
	case newSession:
		return m.promptKey(k, func(dir string) tea.Cmd { return m.askSessionName(dir) })
	case sessionName:
		return m.promptKey(k, func(name string) tea.Cmd { return m.newSession(m.target, name) })
	case renameSession:
		return m.promptKey(k, func(name string) tea.Cmd { return m.rename(m.target, name) })
	case filtering:
		switch k.Type {
		case tea.KeyEnter:
			m.mode = normal
		case tea.KeyEsc:
			m.mode, m.filter = normal, ""
		case tea.KeyBackspace:
			m.filter = dropLast(m.filter)
		case tea.KeyRunes, tea.KeySpace:
			m.filter += string(k.Runes)
		}
		m.cursor = 0
		return nil
	case help:
		m.mode = normal
		return nil
	case confirming:
		m.mode = normal
		m.msg = ""
		if confirmed(m.cfg, k) {
			return m.onYes()
		}
		return nil
	}

	// Fast typing can deliver several runes in one event ("jj").
	if k.Type == tea.KeyRunes && len(k.Runes) > 1 {
		var cmds []tea.Cmd
		for _, r := range k.Runes {
			cmds = append(cmds, m.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}}))
		}
		return tea.Batch(cmds...)
	}

	switch m.panel {
	case sessionsPanel, agentsPanel:
		if cmd, handled := m.sessionKey(k); handled {
			return cmd
		}
	case prPanel, portsPanel:
		if cmd, handled := m.infoKey(k); handled {
			return cmd
		}
	}

	rows := m.rows()
	switch k.String() {
	case "1", "2", "3", "4", "5":
		panel := int(k.Runes[0] - '1')
		if panel == agentsPanel && len(m.cfg.Agents) == 0 {
			break
		}
		m.panel = panel
		if m.folded[panel] {
			m.toggleFold(panel)
		}
	case "z":
		m.toggleFold(m.panel)
	case "tab":
		return focusWork
	case "q", "Q", "ctrl+c":
		return quit()
	case "?":
		m.mode = help
	case "N":
		return func() tea.Msg { return openPalette(NoticesView) }
	case "<", ">":
		return resizeSidebar(k.String() == ">")
	case "a":
		key := m.selectedKey()
		if r, ok := m.selected(); ok && !r.isDir() {
			m.openDirsFor(m.repos[r.repo].Path)
		}
		m.showAll = !m.showAll
		m.msg = "picked repos"
		if m.showAll {
			m.msg = "all repos · s to pick"
		}
		m.restore(key)
	case "s":
		if r, ok := m.selected(); ok {
			if r.isDir() {
				return m.togglePickedDir(r.dir)
			}
			return m.togglePicked(m.repos[r.repo])
		}
	case "j", "down":
		m.move(1)
	case "k", "up":
		m.move(-1)
	case "g", "home":
		m.cursor = 0
	case "G", "end":
		m.cursor = len(rows) - 1
	case "l", "right":
		if r, ok := m.selected(); ok {
			m.setOpen(r, true)
		}
	case "h", "left":
		if r, ok := m.selected(); ok {
			m.collapseOrUp(r)
		}
	case " ":
		if r, ok := m.selected(); ok && r.wt < 0 {
			m.setOpen(r, !m.isOpen(r))
		}
	case "enter":
		if r, ok := m.selected(); ok && r.isDir() {
			m.setOpen(r, !m.isOpen(r))
		} else if ok {
			wt := m.repos[r.repo].Main()
			if r.wt >= 0 {
				wt = m.repos[r.repo].Worktrees[r.wt]
			}
			m.expanded[m.repos[r.repo].Path] = true
			if wt.Missing {
				return m.addWorktree(wt.Branch)
			}
			return m.open(m.repos[r.repo], wt)
		}
	case "w":
		if r, ok := m.selected(); ok && !r.isDir() {
			m.mode, m.input = newWorktree, ""
		}
	case "n":
		m.mode, m.input = newSession, "~/"
	case "x":
		if r, ok := m.selected(); ok && r.wt >= 0 {
			repo, wt := m.repos[r.repo], m.repos[r.repo].Worktrees[r.wt]
			name := tmux.SessionName(repo.Name, wt)
			switch {
			case m.sessions[name]:
				m.confirm("kill "+name+"?", func() tea.Cmd { return m.kill(name) })
			case wt.Missing:
				m.msg = wt.Branch + " has no worktree"
			case wt.Main:
				m.msg = "can't delete the main checkout"
			default:
				m.confirm("delete worktree "+wt.Label()+"?", func() tea.Cmd { return m.deleteWorktree(repo, wt) })
			}
		}
	case "alt+up", "alt+down":
		return m.cycle(k.String() == "alt+down")
	case "r":
		m.msg = "scanning…"
		return tea.Batch(m.scan(), m.snapshot())
	case "/":
		m.mode, m.filter = filtering, ""
	case "esc":
		m.filter = ""
	}
	return nil
}

// sessionKey handles keys while the sessions or agents panel is focused.
// Keys it doesn't handle fall through to the global bindings; repo-only
// keys are swallowed.
func (m *Model) sessionKey(k tea.KeyMsg) (tea.Cmd, bool) {
	order, cursor, _ := m.sessionList(m.panel)
	selected := func() (row, bool) {
		if *cursor < 0 || *cursor >= len(order) || order[*cursor].divider {
			return row{}, false
		}
		return order[*cursor], true
	}
	step := 1
	switch k.String() {
	case "j", "down":
		*cursor++
	case "k", "up":
		*cursor--
		step = -1
	case "g", "home":
		*cursor = 0
	case "G", "end":
		*cursor = len(order) - 1
	case "enter":
		if r, ok := selected(); ok {
			if name := m.sessionNameOf(r); m.sleeping[name] {
				return m.wake(name), true
			}
			if a, ok := m.agentOf(r.session); ok {
				return m.openAgent(a), true
			}
			if r.session != "" {
				return m.switchTo(r.session), true
			}
			return m.open(m.repos[r.repo], m.repos[r.repo].Worktrees[r.wt]), true
		}
	case "s":
		if r, ok := selected(); ok {
			return m.sleep(m.sessionNameOf(r)), true
		}
	case "x":
		if r, ok := selected(); ok {
			name := m.sessionNameOf(r)
			if m.sleeping[name] {
				tree := subtree(name, m.sleeping, m.parents)
				question := "forget sleeping " + name + "? (it won't come back)"
				if len(tree) > 1 {
					question = fmt.Sprintf("forget sleeping %s and %d under it? (they won't come back)", name, len(tree)-1)
				}
				m.confirm(question, func() tea.Cmd { return m.forgetSleeping(tree...) })
				break
			}
			question := "kill " + name + "?"
			if _, ok := m.agentOf(name); ok {
				question = "restart " + name + " with a fresh chat? (s closes it)"
			}
			m.confirm(question, func() tea.Cmd { return m.kill(name) })
		}
	case "R":
		if r, ok := selected(); ok {
			switch {
			case r.session == "":
				m.msg = "only sessions outside repos can be renamed"
			case m.panel == agentsPanel:
				m.msg = "agent sessions are named by orchard"
			default:
				m.mode, m.target, m.input = renameSession, r.session, r.session
			}
		}
	case "q", "ctrl+c", "Q", "?", "<", ">", "alt+up", "alt+down", "r", "n", "N", "z", "tab", "1", "2", "3", "4", "5":
		return nil, false
	}
	clamp := func() { *cursor = min(max(*cursor, 0), max(len(order)-1, 0)) }
	clamp()
	// The divider is never selected: step over it, or off it when it is
	// the edge.
	for range 2 {
		if *cursor < len(order) && order[*cursor].divider {
			*cursor += step
			clamp()
			step = -step
		}
	}
	return nil, true
}

func (m *Model) selectedSession(order []row) (row, bool) {
	if m.sessCursor < 0 || m.sessCursor >= len(order) {
		return row{}, false
	}
	return order[m.sessCursor], true
}

// sessionList is what the sessions or agents panel lists, and its cursor
// and scroll offset.
func (m *Model) sessionList(panel int) (order []row, cursor, offset *int) {
	if panel == agentsPanel {
		return m.agentOrder(), &m.agentCursor, &m.agentOffset
	}
	return m.sessionOrder(), &m.sessCursor, &m.sessOffset
}

// agentOf is the configured agent whose chat session is name.
func (m *Model) agentOf(name string) (config.Agent, bool) {
	for _, a := range m.cfg.Agents {
		if workspace.AgentSession(a.Name) == name {
			return a, true
		}
	}
	return config.Agent{}, false
}

// openAgent shows agent's chat, starting it first when it isn't running.
func (m *Model) openAgent(a config.Agent) tea.Cmd {
	cfg, srv := m.cfg, m.srv
	return func() tea.Msg {
		name, err := workspace.EnsureAgent(cfg, srv, a)
		if err != nil {
			return doneMsg{err: err}
		}
		return switchWork(srv, name)
	}
}

// inAgentTree reports whether name is an agent's chat or descends from one:
// those are listed in [1] Agents, not [2] Sessions.
func (m *Model) inAgentTree(name string) bool {
	for i := 0; i < 32 && name != ""; i++ {
		if _, ok := m.agentOf(name); ok {
			return true
		}
		name = m.parents[name]
	}
	return false
}

// agentOrder lists the agents' chats in config order (running or not),
// each with the sessions descending from it nested under it.
func (m *Model) agentOrder() []row {
	var order []row
	for _, a := range m.cfg.Agents {
		order = append(order, row{repo: -1, wt: -1, session: workspace.AgentSession(a.Name)})
	}
	for _, r := range m.runningSessions() {
		name := m.sessionNameOf(r)
		if _, chat := m.agentOf(name); !chat && m.inAgentTree(name) {
			order = append(order, r)
		}
	}
	return m.sleepLast(order)
}

// sleepLast nests the running sessions of order, then, after a divider,
// lists each sleeping tree as its root alone, with how many it folds.
func (m *Model) sleepLast(order []row) []row {
	var awake, asleep []row
	for _, r := range order {
		name := m.sessionNameOf(r)
		_, chat := m.agentOf(name)
		switch {
		case chat && m.sleeping[name]:
			// An agent's chat keeps its place in [1], folding its tree.
			r.more = len(subtree(name, m.sleeping, m.parents)) - 1
			awake = append(awake, r)
		case !m.sleeping[name]:
			awake = append(awake, r)
		case !m.sleeping[m.parents[name]]:
			r.more = len(subtree(name, m.sleeping, m.parents)) - 1
			asleep = append(asleep, r)
		}
	}
	out := nestSessions(awake, m.sessionNameOf, m.parents)
	if len(asleep) == 0 {
		return out
	}
	out = append(out, row{repo: -1, wt: -1, divider: true})
	return append(out, asleep...)
}

// agentLabel is how [1] Agents names a session: an agent's chat by the
// agent's name, its tasks without the agent/<name>/ prefix.
func (m *Model) agentLabel(name string) string {
	if a, ok := m.agentOf(name); ok {
		return a.Name
	}
	for _, a := range m.cfg.Agents {
		if rest, ok := strings.CutPrefix(name, workspace.AgentSession(a.Name)+"/"); ok {
			return rest
		}
	}
	return name
}

func (m *Model) promptKey(k tea.KeyMsg, submit func(string) tea.Cmd) tea.Cmd {
	switch k.Type {
	case tea.KeyEnter:
		m.mode = normal
		if s := strings.TrimSpace(m.input); s != "" {
			return submit(s)
		}
	case tea.KeyEsc:
		m.mode = normal
	case tea.KeyBackspace:
		m.input = dropLast(m.input)
	case tea.KeyRunes, tea.KeySpace:
		m.input += string(k.Runes)
	}
	return nil
}

func (m *Model) open(repo git.Repo, wt git.Worktree) tea.Cmd {
	return openWorktree(m.cfg, m.srv, repo, wt)
}

// openWorktree creates wt's session when needed and shows it in the work pane.
func openWorktree(cfg *config.Config, srv tmux.Server, repo git.Repo, wt git.Worktree) tea.Cmd {
	return func() tea.Msg {
		name, _, err := workspace.Ensure(cfg, srv, repo, wt, "")
		if err != nil {
			return doneMsg{err: err}
		}
		return switchWork(srv, name)
	}
}

func (m *Model) switchTo(name string) tea.Cmd {
	srv := m.srv
	return func() tea.Msg { return switchWork(srv, name) }
}

// switchWork shows session name in the work pane and focuses that pane.
func switchWork(srv tmux.Server, name string) doneMsg {
	for id, tty := range tmux.WorkPanes() {
		if err := srv.Switch(tty, name); err != nil {
			return doneMsg{err: err}
		}
		tmux.SelectOuterPane(id)
		return doneMsg{msg: "→ " + name}
	}
	return doneMsg{msg: "created " + name + " (no inner client)"}
}

// askSessionName checks the folder for a new session and asks for its name,
// suggesting the folder's.
func (m *Model) askSessionName(input string) tea.Cmd {
	dir, err := existingDir(input)
	if err != nil {
		m.msg = "error: " + err.Error()
		return nil
	}
	m.mode, m.target, m.input = sessionName, dir, tmux.SanitizeName(filepath.Base(dir))
	return nil
}

// existingDir expands ~ in input and checks that it is a directory.
func existingDir(input string) (string, error) {
	dir, err := filepath.Abs(config.Expand(input))
	if err != nil {
		return "", err
	}
	info, err := os.Stat(dir)
	if err == nil && !info.IsDir() {
		err = fmt.Errorf("%s is not a directory", input)
	}
	return dir, err
}

// newSession opens a session outside any repo in dir with the configured
// windows. An existing session of that name is just shown.
func (m *Model) newSession(dir, name string) tea.Cmd {
	name = tmux.SanitizeName(name)
	if m.knownSessions()[name] && !m.sessions[name] {
		m.msg = "error: " + name + " is a repo session name; open it from [3] Repos"
		return nil
	}
	m.panel = sessionsPanel
	cfg, srv := m.cfg, m.srv
	return func() tea.Msg {
		if _, err := workspace.EnsureAt(cfg, srv, name, dir, dir, ""); err != nil {
			return doneMsg{err: err}
		}
		return switchWork(srv, name)
	}
}

// rename renames a session outside any repo, moving its state, inbox and
// metadata along. Repo session names are derived from their worktree, so
// those can't be renamed, nor can a session take one of their names.
func (m *Model) rename(from, to string) tea.Cmd {
	to = tmux.SanitizeName(to)
	switch {
	case to == from:
		return nil
	case m.sessions[to]:
		m.msg = "error: session " + to + " already exists"
		return nil
	case m.knownSessions()[to]:
		m.msg = "error: " + to + " is a repo session name"
		return nil
	}
	srv := m.srv
	return func() tea.Msg {
		err := workspace.RenameSession(srv, from, to)
		return doneMsg{msg: "renamed " + from + " → " + to, err: err}
	}
}

func (m *Model) addWorktree(branch string) tea.Cmd {
	r, ok := m.selected()
	if !ok || r.isDir() {
		return nil
	}
	repo := m.repos[r.repo]
	m.msg = "adding " + branch + "…"
	if len(m.cfg.SetupsFor(repo.Path)) > 0 {
		m.msg = "adding " + branch + " and running setup…"
	}
	cfg := m.cfg
	m.expanded[repo.Path] = true
	m.focus = git.WorktreeDir(repo.Path, branch) + "\x00wt"
	open := func(path string) tea.Cmd {
		return m.open(repo, git.Worktree{Path: path, Branch: branch})
	}
	return func() tea.Msg {
		path, setupErr := workspace.AddWorktree(cfg, repo, branch)
		if path == "" {
			return doneMsg{err: setupErr}
		}
		msg := open(path)()
		if d, ok := msg.(doneMsg); ok {
			d.rescan = true
			if d.err == nil {
				d.err = setupErr
			}
			return d
		}
		return msg
	}
}

// confirmed: k answers yes to a confirmation. Enter does too with
// confirm_default_yes.
func confirmed(cfg *config.Config, k tea.KeyMsg) bool {
	return k.String() == "y" || k.String() == "Y" || cfg.ConfirmYes && k.Type == tea.KeyEnter
}

func confirmHint(cfg *config.Config) string {
	if cfg.ConfirmYes {
		return " Y/n"
	}
	return " y/N"
}

func (m *Model) confirm(prompt string, onYes func() tea.Cmd) {
	m.mode, m.prompt, m.onYes = confirming, prompt, onYes
}

// deleteWorktree runs `git worktree remove`, which refuses when the worktree
// has changes; the branch is kept.
func (m *Model) deleteWorktree(repo git.Repo, wt git.Worktree) tea.Cmd {
	return deleteWorktree(m.srv, repo, wt, nil)
}

// deleteWorktree removes wt, then kills the sessions running in it (kill,
// spawned ones first), so a refused removal leaves them running.
func deleteWorktree(srv tmux.Server, repo git.Repo, wt git.Worktree, kill []string) tea.Cmd {
	key := status.Key(srv.Socket, tmux.SessionName(repo.Name, wt))
	return func() tea.Msg {
		if err := git.RemoveWorktree(repo.Path, wt.Path); err != nil {
			return doneMsg{err: err}
		}
		inbox.Forget(key)
		msg := "deleted worktree " + wt.Label() + " (branch kept)"
		if len(kill) > 0 {
			d := killSessions(srv, kill...)().(doneMsg)
			if d.err != nil {
				return doneMsg{err: fmt.Errorf("%s, but: %w", msg, d.err), rescan: true}
			}
			msg += ", " + d.msg
		}
		return doneMsg{msg: msg, rescan: true}
	}
}

// sessionOrder lists running sessions in sidebar order, including those
// inside collapsed repos and folders, then sessions outside any repo by
// name, with spawned ones nested under their parent. Agents' sessions are
// left to agentOrder.
func (m *Model) sessionOrder() []row {
	var order []row
	for _, r := range m.runningSessions() {
		if !m.inAgentTree(m.sessionNameOf(r)) {
			order = append(order, r)
		}
	}
	return m.sleepLast(order)
}

// runningSessions is every running session, repo sessions first, unnested,
// with the sleeping ones among them.
func (m *Model) runningSessions() []row {
	var order []row
	seen := map[int]bool{}
	for _, r := range m.allRows() {
		if r.isDir() || r.wt >= 0 || seen[r.repo] {
			continue
		}
		seen[r.repo] = true
		repo := m.repos[r.repo]
		for j, wt := range repo.Worktrees {
			if m.listed(tmux.SessionName(repo.Name, wt)) {
				order = append(order, row{repo: r.repo, wt: j})
			}
		}
	}
	// A repo hidden from [3] still shows while it has a session running,
	// not once that session sleeps: list those sleeping sessions anyway.
	for i, repo := range m.repos {
		if seen[i] {
			continue
		}
		for j, wt := range repo.Worktrees {
			if m.sleeping[tmux.SessionName(repo.Name, wt)] {
				order = append(order, row{repo: i, wt: j})
			}
		}
	}
	// Before the first scan every session would look repo-less.
	if m.scanned {
		listed := maps.Clone(m.sessions)
		maps.Copy(listed, m.sleeping)
		var loose []string
		for name := range m.unknownSessions(listed) {
			loose = append(loose, name)
		}
		sort.Strings(loose)
		for _, name := range loose {
			order = append(order, row{repo: -1, wt: -1, session: name})
		}
	}
	return order
}

// listed: a session [1]/[2] show, running or asleep.
func (m *Model) listed(name string) bool { return m.sessions[name] || m.sleeping[name] }

func (m *Model) sessionNameOf(r row) string {
	if r.divider {
		return ""
	}
	if r.session != "" {
		return r.session
	}
	return tmux.SessionName(m.repos[r.repo].Name, m.repos[r.repo].Worktrees[r.wt])
}

// nestSessions puts each session under the running session that spawned it,
// keeping sidebar order among siblings, and sets the tree connectors.
func nestSessions(order []row, nameOf func(row) string, parents map[string]string) []row {
	running := map[string]bool{}
	for _, r := range order {
		running[nameOf(r)] = true
	}
	children := map[string][]row{}
	var roots []row
	for _, r := range order {
		if p := parents[nameOf(r)]; running[p] && p != nameOf(r) {
			children[p] = append(children[p], r)
		} else {
			roots = append(roots, r)
		}
	}
	var out []row
	seen := map[string]bool{}
	var add func(rs []row, lead string, top bool)
	add = func(rs []row, lead string, top bool) {
		for k, r := range rs {
			name := nameOf(r)
			if seen[name] {
				continue
			}
			seen[name] = true
			childLead := ""
			if !top {
				r.guide, childLead = branch(lead, k == len(rs)-1)
			}
			out = append(out, r)
			add(children[name], childLead, false)
		}
	}
	add(roots, "", true)
	// Sessions in a parent cycle have no root; list them flat.
	for _, r := range order {
		if !seen[nameOf(r)] {
			out = append(out, r)
		}
	}
	return out
}

// allRows is rows() with every folder open, for ordering.
func (m *Model) allRows() []row {
	saved := m.dirOpen
	m.dirOpen = map[string]bool{}
	for _, r := range m.repos {
		for d := relDir(m.cfg.Roots, r.Path); d != ""; d = parentDir(d) {
			m.dirOpen[d] = true
		}
	}
	rows := m.rows()
	m.dirOpen = saved
	return rows
}

// cycle switches the work pane to the next (or previous) running session
// without moving focus, and follows it with the cursor.
func (m *Model) cycle(forward bool) tea.Cmd {
	var order []row
	for _, r := range append(m.sessionOrder(), m.agentOrder()...) {
		if m.sessions[m.sessionNameOf(r)] {
			order = append(order, r)
		}
	}
	if len(order) == 0 {
		return nil
	}
	i := -1
	for j, r := range order {
		if m.sessionNameOf(r) == m.current {
			i = j
		}
	}
	switch {
	case i < 0 && forward:
		i = 0
	case i < 0:
		i = len(order) - 1
	case forward:
		i = (i + 1) % len(order)
	default:
		i = (i - 1 + len(order)) % len(order)
	}
	target := order[i]
	name := m.sessionNameOf(target)
	m.current, m.follow = name, true
	m.followCurrent()
	if target.session == "" {
		repo := m.repos[target.repo]
		m.expanded[repo.Path] = true
		m.openDirsFor(repo.Path)
		m.restore(m.rowKey(target))
	}

	srv := m.srv
	return func() tea.Msg {
		for _, tty := range innerClients() {
			if err := srv.Switch(tty, name); err != nil {
				return doneMsg{err: err}
			}
			return doneMsg{msg: "→ " + name}
		}
		return doneMsg{msg: "no work pane"}
	}
}

func (m *Model) kill(name string) tea.Cmd { return killSession(m.srv, name) }

// sleep puts name to sleep with every running session spawned under it,
// asking first when Claude is busy in one of them.
func (m *Model) sleep(name string) tea.Cmd {
	if m.sleeping[name] {
		m.msg = name + " is already asleep · enter wakes it"
		return nil
	}
	tree := subtree(name, m.sessions, m.parents)
	do := func() tea.Cmd { return sleepSessions(m.srv, tree...) }
	for _, n := range tree {
		if st := m.states[status.Key(m.cfg.Socket, n)].State; st == status.Working || st == status.Waiting {
			m.confirm(fmt.Sprintf("Claude is %s in %s · sleep %d sessions anyway?", st, n, len(tree)), do)
			return nil
		}
	}
	return do()
}

func (m *Model) wake(name string) tea.Cmd { return wakeSession(m.cfg, m.srv, name) }

func (m *Model) forgetSleeping(names ...string) tea.Cmd {
	socket := m.srv.Socket
	return func() tea.Msg {
		return doneMsg{msg: "forgot " + strings.Join(names, ", "), err: workspace.ForgetSleeping(socket, names...)}
	}
}

// subtree is name and every running session spawned under it, each before
// the ones it spawned.
func subtree(name string, sessions map[string]bool, parents map[string]string) []string {
	children := map[string][]string{}
	for n := range sessions {
		if p := parents[n]; p != "" && p != n {
			children[p] = append(children[p], n)
		}
	}
	var tree []string
	seen := map[string]bool{}
	var add func(string)
	add = func(n string) {
		if seen[n] {
			return
		}
		seen[n] = true
		tree = append(tree, n)
		kids := children[n]
		sort.Strings(kids)
		for _, k := range kids {
			add(k)
		}
	}
	add(name)
	return tree
}

func sleepSessions(srv tmux.Server, names ...string) tea.Cmd {
	return func() tea.Msg {
		return doneMsg{msg: "asleep: " + strings.Join(names, ", ") + " · enter wakes", err: workspace.Sleep(srv, names...)}
	}
}

// wakeSession reopens sleeping session name with its tree and shows it.
func wakeSession(cfg *config.Config, srv tmux.Server, name string) tea.Cmd {
	return func() tea.Msg {
		woke, err := workspace.Wake(cfg, srv, name)
		if err != nil && !slices.Contains(woke, name) {
			return doneMsg{err: err}
		}
		done := switchWork(srv, name)
		if len(woke) > 1 {
			done.msg = "woke " + strings.Join(woke, ", ")
		}
		if done.err == nil {
			done.err = err
		}
		return done
	}
}

func killSession(srv tmux.Server, name string) tea.Cmd { return killSessions(srv, name) }

// killSessions kills the sessions in order, with their state and inbox, as
// one command so the caller sees a single result.
func killSessions(srv tmux.Server, names ...string) tea.Cmd {
	return func() tea.Msg {
		var errs []error
		for _, name := range names {
			key := status.Key(srv.Socket, name)
			if err := srv.Kill(name); err != nil {
				errs = append(errs, err)
			}
			status.Remove(key)
			inbox.Forget(key)
		}
		return doneMsg{msg: "killed " + strings.Join(names, ", "), err: errors.Join(errs...)}
	}
}

// togglePicked adds or removes a repo from the sidebar list and saves it.
func (m *Model) togglePicked(repo git.Repo) tea.Cmd {
	key := m.selectedKey()
	if m.picked[repo.Path] {
		delete(m.picked, repo.Path)
		m.msg = "hid " + repo.Name
	} else {
		m.picked[repo.Path] = true
		m.msg = "picked " + repo.Name
	}
	if !m.showAll && len(m.picked) == 1 && m.picked[repo.Path] {
		m.msg += " · a shows all"
	}
	if err := config.SaveProjects(m.picked); err != nil {
		m.msg = "error: " + err.Error()
	}
	m.restore(key)
	return nil
}

// visible: picked repos, plus any repo with a live session, so sessions
// spawned by agents in unpicked repos still show up.
func (m *Model) visible(r git.Repo) bool {
	return m.showAll || len(m.picked) == 0 || m.picked[r.Path] || m.repoHasSession(r)
}

// quit shuts the outer orchard tmux down; sessions on the inner server keep
// running and `orchard` rebuilds the layout. Outside orchard's layout it just
// exits.
func quit() tea.Cmd {
	if !tmux.InsideSocket(launch.OuterSocket) {
		return tea.Quit
	}
	return func() tea.Msg {
		tmux.Current("kill-server")
		return nil
	}
}

// rows is the flat list of picked repos, or with showAll the folder tree of
// every repo under the root. A filter opens everything that matches.
// resizeSidebar grows or shrinks our own pane and remembers the new width.
func resizeSidebar(grow bool) tea.Cmd {
	pane := os.Getenv("TMUX_PANE")
	if pane == "" {
		return nil
	}
	dir := "-L"
	if grow {
		dir = "-R"
	}
	return func() tea.Msg {
		tmux.Current("resize-pane", "-t", pane, dir, "2")
		_ = launch.SaveWidth()
		return nil
	}
}

func (m *Model) rows() []row {
	var idx []int
	f := strings.ToLower(m.filter)
	for i, r := range m.repos {
		if m.visible(r) && (f == "" || strings.Contains(strings.ToLower(r.Name), f)) {
			idx = append(idx, i)
		}
	}
	var rows []row
	if !m.showAll {
		for _, i := range idx {
			rows = m.appendRepo(rows, i, "", "")
		}
		return rows
	}
	return m.appendDir(rows, buildTree(m.cfg.Roots, m.repos, idx), "", true)
}

// appendDir adds a folder's subfolders and repos. Top-level items get no
// connectors; deeper ones get ├── / └── plus the │ continuation of each
// ancestor in lead.
func (m *Model) appendDir(rows []row, n *dirNode, lead string, top bool) []row {
	total, k := len(n.dirs)+len(n.repos), 0
	next := func() (guide, childLead string) {
		k++
		if top {
			return "", ""
		}
		return branch(lead, k == total)
	}
	for _, d := range n.dirs {
		guide, childLead := next()
		rows = append(rows, row{repo: -1, wt: -1, dir: d.path, guide: guide})
		if m.dirOpen[d.path] || m.filter != "" {
			rows = m.appendDir(rows, d, childLead, false)
		}
	}
	for _, i := range n.repos {
		guide, childLead := next()
		rows = m.appendRepo(rows, i, guide, childLead)
	}
	return rows
}

func (m *Model) appendRepo(rows []row, i int, guide, childLead string) []row {
	rows = append(rows, row{repo: i, wt: -1, guide: guide})
	if m.expanded[m.repos[i].Path] || m.filter != "" {
		wts := m.repos[i].Worktrees
		for j := range wts {
			g, _ := branch(childLead, j == len(wts)-1)
			rows = append(rows, row{repo: i, wt: j, guide: g})
		}
	}
	return rows
}

// branch returns the connector for a child under lead, and the lead its own
// children continue with.
func branch(lead string, last bool) (guide, childLead string) {
	if last {
		return lead + "└── ", lead + "    "
	}
	return lead + "├── ", lead + "│   "
}

func (m *Model) isOpen(r row) bool {
	if r.isDir() {
		return m.dirOpen[r.dir]
	}
	return m.expanded[m.repos[r.repo].Path]
}

func (m *Model) setOpen(r row, open bool) {
	if r.isDir() {
		m.dirOpen[r.dir] = open
	} else {
		m.expanded[m.repos[r.repo].Path] = open
	}
}

// collapseOrUp closes the row's node, or when already closed moves the cursor
// to the enclosing repo or folder.
func (m *Model) collapseOrUp(r row) {
	switch {
	case r.wt >= 0:
		m.expanded[m.repos[r.repo].Path] = false
		m.restore(m.repos[r.repo].Path)
	case m.isOpen(r):
		m.setOpen(r, false)
	case m.showAll:
		var parent string
		if r.isDir() {
			parent = parentDir(r.dir)
		} else {
			parent = relDir(m.cfg.Roots, m.repos[r.repo].Path)
		}
		if parent != "" {
			m.restore(dirKey(parent))
		}
	}
}

// openDirsFor opens every folder above repoPath in the tree.
func (m *Model) openDirsFor(repoPath string) {
	for d := relDir(m.cfg.Roots, repoPath); d != ""; d = parentDir(d) {
		m.dirOpen[d] = true
	}
}

// togglePickedDir picks every repo in the folder, or unpicks them all when
// they are already all picked.
func (m *Model) togglePickedDir(dir string) tea.Cmd {
	var inside []string
	all := true
	for _, r := range m.repos {
		if inDir(m.cfg.Roots, dir, r.Path) {
			inside = append(inside, r.Path)
			all = all && m.picked[r.Path]
		}
	}
	for _, p := range inside {
		if all {
			delete(m.picked, p)
		} else {
			m.picked[p] = true
		}
	}
	verb := "picked"
	if all {
		verb = "hid"
	}
	m.msg = fmt.Sprintf("%s %d in %s/", verb, len(inside), dir)
	if err := config.SaveProjects(m.picked); err != nil {
		m.msg = "error: " + err.Error()
	}
	return nil
}

func dirKey(dir string) string { return "dir\x00" + dir }

func (m *Model) selected() (row, bool) {
	rows := m.rows()
	if m.cursor < 0 || m.cursor >= len(rows) {
		return row{}, false
	}
	return rows[m.cursor], true
}

func (m *Model) rowKey(r row) string {
	if r.isDir() {
		return dirKey(r.dir)
	}
	if r.wt < 0 {
		return m.repos[r.repo].Path
	}
	return m.repos[r.repo].Worktrees[r.wt].Path + "\x00wt"
}

func (m *Model) selectedKey() string {
	if r, ok := m.selected(); ok {
		return m.rowKey(r)
	}
	return ""
}

// followCurrent puts both cursors on the current session after it changed
// (switched from the palette or a new chat), so the highlighted row and the
// current one agree. A session not listed yet (worktree still unknown) is
// retried on the next snapshot or worktree refresh.
func (m *Model) followCurrent() {
	if !m.follow || m.current == "" {
		return
	}
	found := false
	for _, panel := range []int{sessionsPanel, agentsPanel} {
		order, cursor, _ := m.sessionList(panel)
		for i, r := range order {
			if m.sessionNameOf(r) == m.current {
				*cursor, found = i, true
				if m.panel == sessionsPanel || m.panel == agentsPanel {
					m.panel = panel
				}
			}
		}
	}
	for i, r := range m.rows() {
		if r.repo >= 0 && r.wt >= 0 && m.sessionNameOf(r) == m.current {
			m.cursor = i
		}
	}
	m.follow = !found
}

func (m *Model) restore(key string) {
	for i, r := range m.rows() {
		if m.rowKey(r) == key {
			m.cursor = i
			return
		}
	}
	m.cursor = min(m.cursor, max(len(m.rows())-1, 0))
}

func (m *Model) move(d int) {
	m.cursor = min(max(m.cursor+d, 0), max(len(m.rows())-1, 0))
}

func (m *Model) repoUnread(r git.Repo) int {
	n := 0
	for _, wt := range r.Worktrees {
		n += m.unread[tmux.SessionName(r.Name, wt)]
	}
	return n
}

func (m *Model) repoHasSession(r git.Repo) bool {
	for _, wt := range r.Worktrees {
		if m.sessions[tmux.SessionName(r.Name, wt)] {
			return true
		}
	}
	return false
}

// glyph: ● working, ! waiting, ○ session idle, ✗ stopped on an API error,
// z asleep, blank = no session.
func (m *Model) glyph(name string) string {
	if m.sleeping[name] {
		return sleepGlyph
	}
	return stateGlyph(m.sessions[name], m.states[status.Key(m.cfg.Socket, name)])
}

var sleepGlyph = dimStyle.Render("z")

func stateGlyph(running bool, st status.State) string {
	if !running {
		return " "
	}
	switch {
	case st.Error != "":
		return errorStyle.Render("✗")
	}
	switch st.State {
	case status.Working:
		return workingStyle.Render("●")
	case status.Waiting:
		return waitingStyle.Render("!")
	default:
		return idleStyle.Render("○")
	}
}

// urgency ranks a session for summaries: 0 none, 1 idle, 2 working, 3 waiting.
func (m *Model) urgency(name string) int {
	if !m.sessions[name] {
		return 0
	}
	switch m.states[status.Key(m.cfg.Socket, name)].State {
	case status.Waiting:
		return 3
	case status.Working:
		return 2
	}
	return 1
}

// mostUrgent returns the session name of the most urgent worktree among
// repos, or "" when none has a session.
func (m *Model) mostUrgent(repos ...git.Repo) string {
	best, bestRank := "", 0
	for _, r := range repos {
		for _, wt := range r.Worktrees {
			name := tmux.SessionName(r.Name, wt)
			if u := m.urgency(name); u > bestRank {
				best, bestRank = name, u
			}
		}
	}
	return best
}

// summaryGlyph is the glyph shown on a collapsed repo or folder.
func (m *Model) summaryGlyph(repos ...git.Repo) string {
	if name := m.mostUrgent(repos...); name != "" {
		return " " + m.glyph(name)
	}
	return ""
}

// Nerd Font folder glyphs (nf-fa-folder / nf-fa-folder_open).
const (
	folderClosed = "\uf07b"
	folderOpen   = "\uf07c"
)

const helpText = `1 - 5  agents / sessions / repos
       / PRs / ports panel
z      fold / unfold the panel
       (its number unfolds it too)
Tab    focus the work pane
enter  open session, PR or port
       (r in PRs: refresh)
j / k  move
h / l  collapse / expand
w      new worktree
n      new session in any folder
R      rename session (outside repos)
x      kill session, or delete
       a worktree with no session
       (on an agent: a fresh chat;
       s closes it until opened)
Alt+↑↓ previous / next session
s      in [1]/[2]: sleep session +
       its spawned ones (z = asleep;
       enter wakes, Claude resumed)
       in [3]: pick / unpick repo
       (on a folder: all in it)
a      show all (tree) / picked
/      filter   esc clear
< / >  narrower / wider
r      rescan
N      notifications (routine results)
q / Q  quit orchard (sessions keep running)
Ctrl+P jump / new chat / > commands
Alt+B  focus / hide sidebar
Alt+S  same as Alt+B

● working  ! waiting
○ idle     ✗ API error
z asleep   ✓ picked
✉ unread   ↳ spawned by`

var (
	workingStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
	waitingStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("1")).Bold(true)
	idleStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	errorStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
	dimStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	currentStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("4")).Bold(true)
	selectedStyle = lipgloss.NewStyle().Reverse(true)
	// Bright black follows the terminal theme, unlike a fixed grey.
	hoverStyle = lipgloss.NewStyle().Background(lipgloss.Color("8"))
	// Magenta: blue already marks the current session.
	blurredSelStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("5")).Bold(true)
	dirStyle        = lipgloss.NewStyle().Foreground(lipgloss.Color("6"))
	// Blue bold matches the inner tmux status bar.
	focusStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("4")).Bold(true)
	borderStyle = lipgloss.NewStyle()
)

func (m *Model) View() string {
	if m.width == 0 {
		return ""
	}
	avail := max(m.height-1, 1)
	if m.mode == help {
		m.regions = nil
		lines := strings.Split(helpText, "\n")
		return box("Keys", lines, m.width, avail, !m.blurred, len(lines), 0) + "\n" + m.footer()
	}

	order, agents := m.sessionOrder(), m.agentOrder()
	m.sessCursor = min(max(m.sessCursor, 0), max(len(order)-1, 0))
	m.agentCursor = min(max(m.agentCursor, 0), max(len(agents)-1, 0))
	prs, portList := m.prItems(), m.portItems()

	// Agents, PRs and ports take what they list, up to a quarter each (no
	// agents configured, no panel); sessions up to two thirds of the rest (a
	// third hid sessions whenever the current tree had many PRs or ports);
	// repos fill what is left.
	// A folded panel is its title line, and leaves its space to repos (or
	// sessions, when repos is folded too).
	var heights [5]int
	most := max(avail/4, 3)
	size := func(p, want int) int {
		if m.folded[p] {
			return 1
		}
		return want
	}
	if len(agents) > 0 {
		heights[agentsPanel] = size(agentsPanel, min(len(agents)+2, most))
	}
	heights[prPanel] = size(prPanel, min(len(prs)+2, most))
	heights[portsPanel] = size(portsPanel, min(len(portList)+2, most))
	rest := avail - heights[agentsPanel] - heights[prPanel] - heights[portsPanel]
	switch {
	case m.folded[sessionsPanel] && m.folded[reposPanel]:
		heights[sessionsPanel], heights[reposPanel] = 1, 1
	case m.folded[sessionsPanel]:
		heights[sessionsPanel], heights[reposPanel] = 1, rest-1
	case m.folded[reposPanel]:
		heights[sessionsPanel], heights[reposPanel] = rest-1, 1
	default:
		sessRows := min(max(len(order), 1), max((rest-4)*2/3, 1))
		heights[sessionsPanel] = sessRows + 2
		heights[reposPanel] = rest - sessRows - 2
	}
	if tooShort(heights, m.folded) {
		// Too short for all: show only the focused panel.
		heights = [5]int{}
		heights[m.panel] = avail
	}

	var boxes []region
	for p, h := range heights {
		boxes = append(boxes, region{p, 0, h})
	}
	m.regions = layout(boxes...)
	var panels []string
	used := 0
	for _, r := range m.regions {
		used += r.height
		if r.height == 1 {
			panels = append(panels, m.foldedLine(r.panel))
			continue
		}
		switch r.panel {
		case sessionsPanel:
			panels = append(panels, m.sessionsBox(sessionsPanel, panelTitles[sessionsPanel], order, r.height))
		case agentsPanel:
			panels = append(panels, m.sessionsBox(agentsPanel, panelTitles[agentsPanel], agents, r.height))
		case reposPanel:
			panels = append(panels, m.reposBox(r.height))
		case prPanel:
			panels = append(panels, m.infoBox(prPanel, panelTitles[prPanel], prs, r.height))
		case portsPanel:
			panels = append(panels, m.infoBox(portsPanel, panelTitles[portsPanel], portList, r.height))
		}
	}
	last := m.regions[len(m.regions)-1].panel
	panels[len(panels)-1] = m.update.inBorder(panels[len(panels)-1], m.width, m.panel == last && !m.blurred)
	// Everything folded: keep the footer at the bottom.
	for ; used < avail; used++ {
		panels = append(panels, "")
	}
	return strings.Join(panels, "\n") + "\n" + m.footer()
}

// tooShort: an open sessions panel needs a row, an open repos panel three.
func tooShort(heights [5]int, folded map[int]bool) bool {
	return !folded[sessionsPanel] && heights[sessionsPanel] < 3 || !folded[reposPanel] && heights[reposPanel] < 3
}

var panelTitles = [...]string{"[1]─Agents", "[2]─Sessions", "[3]─Repos", "[4]─Pull requests", "[5]─Ports"}

// foldedLine draws a folded panel: its title on a single border line.
func (m *Model) foldedLine(panel int) string {
	style := borderStyle
	if m.panel == panel && !m.blurred {
		style = focusStyle
	}
	inner := max(m.width-2, 0)
	title := truncate(panelTitles[panel]+" ▸", max(inner-1, 0))
	return style.Render("╶─" + title + strings.Repeat("─", max(inner-1-lipgloss.Width(title), 0)) + "╴")
}

// toggleFold folds or unfolds panel and remembers it across restarts.
func (m *Model) toggleFold(panel int) {
	if m.folded == nil {
		m.folded = map[int]bool{}
	}
	if m.folded[panel] {
		delete(m.folded, panel)
	} else {
		m.folded[panel] = true
	}
	if err := saveFolded(m.folded); err != nil {
		m.msg = "error: " + err.Error()
	}
}

var panelNames = [...]string{"agents", "sessions", "repos", "prs", "ports"}

func foldedFile() string { return filepath.Join(config.StateDir(), "folded-panels") }

func loadFolded() map[int]bool {
	folded := map[int]bool{}
	data, _ := os.ReadFile(foldedFile())
	for _, name := range strings.Fields(string(data)) {
		for p, n := range panelNames {
			if n == name {
				folded[p] = true
			}
		}
	}
	return folded
}

func saveFolded(folded map[int]bool) error {
	var names []string
	for p, n := range panelNames {
		if folded[p] {
			names = append(names, n)
		}
	}
	if err := os.MkdirAll(filepath.Dir(foldedFile()), 0o700); err != nil {
		return err
	}
	return os.WriteFile(foldedFile(), []byte(strings.Join(names, "\n")+"\n"), 0o600)
}

// focusWork moves tmux focus to the work pane.
func focusWork() tea.Msg {
	tmux.FocusRole("work")
	return nil
}

// sessionsBox draws [1] Agents or [2] Sessions.
func (m *Model) sessionsBox(panel int, title string, order []row, height int) string {
	_, cursor, offset := m.sessionList(panel)
	h, w := max(height-2, 0), m.width-2
	*offset = scroll(*cursor, *offset, len(order), h)
	focused := m.panel == panel && !m.blurred
	var lines []string
	if len(order) == 0 {
		lines = append(lines, dimStyle.Render(truncate("no sessions", w)))
	}
	for i := *offset; i < len(order) && i < *offset+h; i++ {
		name := m.sessionNameOf(order[i])
		label := name
		if panel == agentsPanel {
			label = m.agentLabel(name)
		}
		lines = append(lines, m.renderSession(order[i], label, m.sessionLook(panel, i, *cursor, name), w))
	}
	b := box(title, lines, m.width, height, focused, len(order), *offset)
	if hidden := len(order) - h; hidden > 0 && h > 0 {
		noun := "sessions"
		if hidden == 1 {
			noun = "session"
		}
		b = labelBottom(b, fmt.Sprintf(" +%d %s ", hidden, noun), m.width, focused)
	}
	return b
}

// sessionLook: the cursor shows only in the panel last used, since the other
// list's cursor would look like a second current session. While the work
// pane has focus the cursor means nothing, so the current session takes the
// highlight instead.
func (m *Model) sessionLook(panel, i, cursor int, name string) highlight {
	if m.blurred {
		return cursorAt(name == m.current, false)
	}
	return rowLook(i == cursor && m.panel == panel, true, m.hover == pointer{panel, i})
}

func (m *Model) reposBox(height int) string {
	rows := m.rows()
	h, w := max(height-2, 0), m.width-2
	m.offset = scroll(m.cursor, m.offset, len(rows), h)
	var lines []string
	for i := m.offset; i < len(rows) && i < m.offset+h; i++ {
		lines = append(lines, m.renderRow(rows[i], rowLook(i == m.cursor, m.panel == reposPanel && !m.blurred, m.hover == pointer{reposPanel, i}), w))
	}
	title := panelTitles[reposPanel]
	if m.showAll {
		title = "[3]─All repos"
	}
	if m.filter != "" {
		title += "─/" + m.filter
	}
	return box(title, lines, m.width, height, m.panel == reposPanel && !m.blurred, len(rows), m.offset)
}

// scroll returns the offset that keeps cursor within a window of h rows.
func scroll(cursor, offset, total, h int) int {
	if cursor < offset {
		offset = cursor
	}
	if cursor >= offset+h {
		offset = cursor - h + 1
	}
	return max(min(offset, total-h), 0)
}

// region is where a panel box was drawn: its first line and height.
type region struct{ panel, top, height int }

// layout stacks the boxes that are shown (height > 0) from the top.
func layout(boxes ...region) []region {
	var out []region
	top := 0
	for _, b := range boxes {
		if b.height > 0 {
			b.top = top
			out = append(out, b)
			top += b.height
		}
	}
	return out
}

// hit finds the panel drawn at line y and the list row there, or row -1 on
// its borders.
func hit(regions []region, y int) (panel, row int, ok bool) {
	for _, r := range regions {
		if y >= r.top && y < r.top+r.height {
			row = y - r.top - 1
			if row >= r.height-2 {
				row = -1
			}
			return r.panel, row, true
		}
	}
	return 0, -1, false
}

// box draws a bordered panel with the title in its top border, and a
// scrollbar on the right border when total lines don't fit.
func box(title string, lines []string, width, height int, focused bool, total, offset int) string {
	style := borderStyle
	if focused {
		style = focusStyle
	}
	inner, h := max(width-2, 0), max(height-2, 0)
	title = truncate(title, max(inner-1, 0))
	top := "╭─" + title + strings.Repeat("─", max(inner-1-lipgloss.Width(title), 0)) + "╮"
	if inner == 0 {
		top = "╭╮"
	}

	thumbStart, thumbEnd := 0, -1
	if total > h && h > 0 {
		size := max(h*h/total, 1)
		thumbStart = offset * (h - size) / max(total-h, 1)
		thumbEnd = thumbStart + size
	}

	var b strings.Builder
	b.WriteString(style.Render(top))
	for i := 0; i < h; i++ {
		var line string
		if i < len(lines) {
			line = lines[i]
		}
		line += strings.Repeat(" ", max(inner-lipgloss.Width(line), 0))
		edge := "│"
		if i >= thumbStart && i < thumbEnd {
			edge = "┃"
		}
		b.WriteString("\n" + style.Render("│") + line + style.Render(edge))
	}
	b.WriteString("\n" + style.Render("╰"+strings.Repeat("─", inner)+"╯"))
	return b.String()
}

func (m *Model) renderRow(r row, sel highlight, w int) string {
	guide := dimStyle.Render(r.guide)
	gw := lipgloss.Width(r.guide)
	arrow := "▸ "
	if m.isOpen(r) || m.filter != "" {
		arrow = "▾ "
	}
	var left, right string
	switch {
	case r.isDir():
		var inside []git.Repo
		picked := 0
		for _, repo := range m.repos {
			if inDir(m.cfg.Roots, r.dir, repo.Path) {
				inside = append(inside, repo)
				if m.picked[repo.Path] {
					picked++
				}
			}
		}
		if arrow == "▸ " {
			right = m.summaryGlyph(inside...)
		}
		if picked > 0 {
			right += " " + idleStyle.Render(fmt.Sprintf("%d✓", picked))
		}
		icon := folderClosed
		if arrow == "▾ " {
			icon = folderOpen
		}
		name := truncate(filepath.Base(r.dir)+"/", w-gw-4-lipgloss.Width(right))
		left = guide + arrow + dirStyle.Render(icon+" "+name)
	case r.wt < 0:
		repo := m.repos[r.repo]
		if arrow == "▸ " {
			right = m.summaryGlyph(repo)
			if m.repoUnread(repo) > 0 {
				right += " " + waitingStyle.Render("✉")
			}
		}
		if m.showAll && m.picked[repo.Path] {
			right += " " + idleStyle.Render("✓")
		}
		if len(m.cfg.Accounts) > 1 {
			right += " " + dimStyle.Render(m.accounts[repo.Path])
		}
		name := repo.Name
		if m.showAll {
			name = filepath.Base(repo.Path)
		}
		left = guide + arrow + truncate(name, w-gw-2-lipgloss.Width(right))
	default:
		repo := m.repos[r.repo]
		wt := repo.Worktrees[r.wt]
		name := tmux.SessionName(repo.Name, wt)
		right = m.sessionBadges(name, w, true)
		suffix := ""
		if wt.Base {
			suffix = " (base)"
		}
		label := truncate(wt.Label(), w-gw-2-lipgloss.Width(right)-len(suffix))
		switch {
		case name == m.current:
			label = currentStyle.Render(label)
		case wt.Base:
			label = dimStyle.Render(label)
		}
		left = guide + m.glyph(name) + " " + label + dimStyle.Render(suffix)
	}

	return fill(left, right, w, sel)
}

func (m *Model) renderSession(r row, label string, sel highlight, w int) string {
	if r.divider {
		return dimStyle.Render(fillRule(" asleep ", w))
	}
	name := m.sessionNameOf(r)
	right := m.sessionBadges(name, w, !m.listed(m.parents[name]) || (m.sleeping[name] && !m.sleeping[m.parents[name]]))
	if r.more > 0 {
		right += " " + dimStyle.Render(fmt.Sprintf("+%d", r.more))
	}
	gw := lipgloss.Width(r.guide)
	label = truncate(label, w-gw-2-lipgloss.Width(right))
	switch {
	case name == m.current:
		label = currentStyle.Render(label)
	case m.sleeping[name]:
		label = dimStyle.Render(label)
	}
	return fill(dimStyle.Render(r.guide)+m.glyph(name)+" "+label, right, w, sel)
}

// fillRule centers label in a ─ rule w wide.
func fillRule(label string, w int) string {
	side := max(w-lipgloss.Width(label), 0)
	return strings.Repeat("─", side/2) + label + strings.Repeat("─", side-side/2)
}

// sessionBadges: unread messages and, with showParent, the session that
// spawned this one, kept within half of width w so the name stays readable.
func (m *Model) sessionBadges(name string, w int, showParent bool) string {
	var s string
	if n := m.unread[name]; n > 0 {
		s += " " + waitingStyle.Render(fmt.Sprintf("✉%d", n))
	}
	if p := m.parents[name]; p != "" && showParent {
		s += " " + dimStyle.Render(truncate("↳"+p, max(w/2-lipgloss.Width(s)-1, 2)))
	}
	return s
}

// highlight is how a row shows the cursor: reversed in the focused panel,
// only recolored in the others so the focused one stands out.
type highlight int

const (
	noCursor highlight = iota
	focusedCursor
	blurredCursor
	hovered // under the mouse
)

// pointer is the list row under the mouse: panel and item index.
type pointer struct{ panel, index int }

var noPointer = pointer{-1, -1}

// rowLook is cursorAt, falling back to the hover look under the mouse.
func rowLook(cursor, focused, hover bool) highlight {
	if !cursor && hover {
		return hovered
	}
	return cursorAt(cursor, focused)
}

func cursorAt(here, focused bool) highlight {
	switch {
	case !here:
		return noCursor
	case focused:
		return focusedCursor
	}
	return blurredCursor
}

// fill pads left and right apart to width w.
func fill(left, right string, w int, sel highlight) string {
	pad := strings.Repeat(" ", max(w-lipgloss.Width(left)-lipgloss.Width(right), 0))
	line := left + pad + right
	switch sel {
	case focusedCursor:
		return selectedStyle.Render(stripANSI(line))
	case blurredCursor:
		return blurredSelStyle.Render(stripANSI(line))
	case hovered:
		return hoverStyle.Render(stripANSI(line))
	}
	return line
}

func (m *Model) footer() string {
	switch m.mode {
	case newWorktree:
		return truncate("branch: "+m.input+"█ "+dimStyle.Render("enter create · esc cancel"), m.width)
	case newSession:
		return truncate("dir: "+m.input+"█ "+dimStyle.Render("enter next · esc cancel"), m.width)
	case sessionName:
		return truncate("name: "+m.input+"█ "+dimStyle.Render("enter open · esc cancel"), m.width)
	case renameSession:
		return truncate("rename: "+m.input+"█ "+dimStyle.Render("enter save · esc cancel"), m.width)
	case confirming:
		return waitingStyle.Render(truncate(m.prompt+confirmHint(m.cfg), m.width))
	case help:
		return dimStyle.Render("any key to close")
	case filtering:
		return truncate("/"+m.filter+"█ "+dimStyle.Render("enter keep · esc clear"), m.width)
	}
	hint := dimStyle.Render("? keys")
	if m.notices > 0 {
		hint = primaryStyle.Render(fmt.Sprintf("N %d new", m.notices)) + dimStyle.Render(" · ? keys")
	}
	msg := truncate(m.msg, m.width-lipgloss.Width(hint)-1)
	return fill(dimStyle.Render(msg), hint, m.width, noCursor)
}

func truncate(s string, n int) string {
	if lipgloss.Width(s) <= n {
		return s
	}
	if n <= 0 {
		return ""
	}
	r := []rune(stripANSI(s))
	if n <= 1 || len(r) <= 1 {
		return string(r[:min(len(r), n)])
	}
	return string(r[:n-1]) + "…"
}

func stripANSI(s string) string {
	var b strings.Builder
	esc := false
	for _, r := range s {
		switch {
		case r == '\x1b':
			esc = true
		case esc && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'):
			esc = false
		case !esc:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func dropLast(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return s
	}
	return string(r[:len(r)-1])
}
