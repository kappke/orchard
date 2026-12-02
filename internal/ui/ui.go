package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"orchard/internal/config"
	"orchard/internal/git"
	"orchard/internal/inbox"
	"orchard/internal/launch"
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
	confirming
	filtering
	help
)

type row struct {
	repo  int    // -1 for folder rows
	wt    int    // -1 for the repo header
	dir   string // folder path relative to root, for folder rows
	guide string // tree connectors drawn before the row (├── , │   , …)
}

func (r row) isDir() bool { return r.repo < 0 }

type (
	reposMsg     []git.Repo
	tickMsg      struct{}
	worktreeTick struct{}
	worktreesMsg map[string][]git.Worktree // repo path → worktrees
	snapshotMsg  struct {
		sessions map[string]bool
		states   map[string]status.State
		current  string
		parents  map[string]string // spawned session → session that spawned it
		unread   map[string]int    // session → queued messages
	}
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
	states   map[string]status.State
	current  string
	parents  map[string]string
	unread   map[string]int
	scanned  bool
	unknown  map[string]bool // sessions seen that match no known worktree
	focus    string          // row key to select after the next scan
	picked   map[string]bool // repo paths shown in the sidebar; empty = all
	showAll  bool

	cursor, offset int
	width, height  int

	mode   mode
	input  string
	filter string
	prompt string         // question shown while confirming
	onYes  func() tea.Cmd // action run when the answer is y
	msg    string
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
	}
	_, err = tea.NewProgram(m, tea.WithAltScreen()).Run()
	return err
}

func (m *Model) Init() tea.Cmd {
	return tea.Batch(m.scan(), m.snapshot(), tick(), worktreeTimer())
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
	root, prune := m.cfg.Root, m.cfg.Prune
	return func() tea.Msg { return reposMsg(git.Scan(root, prune)) }
}

func (m *Model) snapshot() tea.Cmd {
	srv := m.srv
	return func() tea.Msg {
		snap := snapshotMsg{
			sessions: srv.Sessions(), states: status.ReadAll(),
			parents: map[string]string{}, unread: map[string]int{},
		}
		for name := range snap.sessions {
			key := status.Key(srv.Socket, name)
			if meta, ok := inbox.LoadMeta(key); ok && meta.Parent != "" {
				_, snap.parents[name], _ = strings.Cut(meta.Parent, "/")
			}
			if n := inbox.Count(key); n > 0 {
				snap.unread[name] = n
			}
		}
		if tty := innerClient(); tty != "" {
			snap.current = srv.ClientSession(tty)
		}
		return snap
	}
}

func innerClient() string {
	for _, tty := range innerClients() {
		return tty
	}
	return ""
}

func innerClients() []string {
	_, others := tmux.OuterPaneTTYs()
	var ttys []string
	for _, tty := range others {
		ttys = append(ttys, tty)
	}
	return ttys
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tickMsg:
		return m, tea.Batch(m.snapshot(), tick())
	case worktreeTick:
		return m, tea.Batch(m.refreshWorktrees(false), worktreeTimer())
	case worktreesMsg:
		key := m.selectedKey()
		for i, r := range m.repos {
			if wts, ok := msg[r.Path]; ok {
				m.repos[i].Worktrees = wts
			}
		}
		// Open repos whose sessions only now match a worktree (just spawned).
		for _, r := range m.repos {
			for _, wt := range r.Worktrees {
				if m.unknown[tmux.SessionName(r.Name, wt)] {
					m.expanded[r.Path] = true
					m.openDirsFor(r.Path)
				}
			}
		}
		m.unknown = m.unknownSessions(m.sessions)
		m.restore(key)
	case snapshotMsg:
		// A session for a worktree we don't know yet (e.g. just spawned):
		// re-list every repo's worktrees so it can be placed.
		refresh := m.scanned && m.hasNewUnknown(msg.sessions)
		m.expandNewSessions(msg.sessions)
		m.sessions, m.states, m.current = msg.sessions, msg.states, msg.current
		m.parents, m.unread = msg.parents, msg.unread
		if refresh {
			m.unknown = m.unknownSessions(m.sessions)
			return m, m.refreshWorktrees(true)
		}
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
			cmds = append(cmds, m.scan())
		}
		return m, tea.Batch(cmds...)
	case tea.KeyMsg:
		return m, m.key(msg)
	}
	return m, nil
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
	m.scanned = true
	if m.msg == "scanning…" {
		m.msg = fmt.Sprintf("%d repos", len(repos))
	}
	if m.focus != "" {
		key, m.focus = m.focus, ""
	}
	m.restore(key)
}

func (m *Model) unknownSessions(sessions map[string]bool) map[string]bool {
	known := map[string]bool{}
	for _, r := range m.repos {
		for _, wt := range r.Worktrees {
			known[tmux.SessionName(r.Name, wt)] = true
		}
	}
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
		if k.String() == "y" {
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

	rows := m.rows()
	switch k.String() {
	case "q", "ctrl+c":
		return quit(false)
	case "Q":
		return quit(true)
	case "?":
		m.mode = help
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
	case " ", "tab":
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
	case tea.KeyRunes:
		m.input += string(k.Runes)
	}
	return nil
}

func (m *Model) open(repo git.Repo, wt git.Worktree) tea.Cmd {
	cfg, srv := m.cfg, m.srv
	return func() tea.Msg {
		name, _, err := workspace.Ensure(cfg, srv, repo, wt, "")
		if err != nil {
			return doneMsg{err: err}
		}
		_, others := tmux.OuterPaneTTYs()
		for id, tty := range others {
			if err := srv.Switch(tty, name); err != nil {
				return doneMsg{err: err}
			}
			tmux.SelectOuterPane(id)
			return doneMsg{msg: "→ " + name}
		}
		return doneMsg{msg: "created " + name + " (no inner client)"}
	}
}

func (m *Model) addWorktree(branch string) tea.Cmd {
	r, ok := m.selected()
	if !ok || r.isDir() {
		return nil
	}
	repo := m.repos[r.repo]
	m.msg = "adding " + branch + "…"
	m.expanded[repo.Path] = true
	m.focus = git.WorktreeDir(repo.Path, branch) + "\x00wt"
	open := func(path string) tea.Cmd {
		return m.open(repo, git.Worktree{Path: path, Branch: branch})
	}
	return func() tea.Msg {
		path, err := git.AddWorktree(repo.Path, branch)
		if err != nil {
			return doneMsg{err: err}
		}
		msg := open(path)()
		if d, ok := msg.(doneMsg); ok {
			d.rescan = true
			return d
		}
		return msg
	}
}

func (m *Model) confirm(prompt string, onYes func() tea.Cmd) {
	m.mode, m.prompt, m.onYes = confirming, prompt, onYes
}

// deleteWorktree runs `git worktree remove`, which refuses when the worktree
// has changes; the branch is kept.
func (m *Model) deleteWorktree(repo git.Repo, wt git.Worktree) tea.Cmd {
	key := status.Key(m.cfg.Socket, tmux.SessionName(repo.Name, wt))
	return func() tea.Msg {
		if err := git.RemoveWorktree(repo.Path, wt.Path); err != nil {
			return doneMsg{err: err}
		}
		inbox.Forget(key)
		return doneMsg{msg: "deleted worktree " + wt.Label() + " (branch kept)", rescan: true}
	}
}

// sessionOrder lists running sessions in sidebar order, including those
// inside collapsed repos and folders.
func (m *Model) sessionOrder() []row {
	var order []row
	seen := map[int]bool{}
	for _, r := range m.allRows() {
		if r.isDir() || r.wt >= 0 || seen[r.repo] {
			continue
		}
		seen[r.repo] = true
		repo := m.repos[r.repo]
		for j, wt := range repo.Worktrees {
			if m.sessions[tmux.SessionName(repo.Name, wt)] {
				order = append(order, row{repo: r.repo, wt: j})
			}
		}
	}
	return order
}

// allRows is rows() with every folder open, for ordering.
func (m *Model) allRows() []row {
	saved := m.dirOpen
	m.dirOpen = map[string]bool{}
	for _, r := range m.repos {
		for d := relDir(m.cfg.Root, r.Path); d != ""; d = parentDir(d) {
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
	order := m.sessionOrder()
	if len(order) == 0 {
		return nil
	}
	i := -1
	for j, r := range order {
		if tmux.SessionName(m.repos[r.repo].Name, m.repos[r.repo].Worktrees[r.wt]) == m.current {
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
	repo := m.repos[target.repo]
	name := tmux.SessionName(repo.Name, repo.Worktrees[target.wt])
	m.current = name
	m.expanded[repo.Path] = true
	m.openDirsFor(repo.Path)
	m.restore(m.rowKey(target))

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

func (m *Model) kill(name string) tea.Cmd {
	srv, key := m.srv, status.Key(m.cfg.Socket, name)
	return func() tea.Msg {
		err := srv.Kill(name)
		status.Remove(key)
		inbox.Forget(key)
		return doneMsg{msg: "killed " + name, err: err}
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

// quit detaches from the outer orchard tmux (sessions keep running), or with
// kill=true shuts the outer tmux down. Outside orchard's layout it just exits.
func quit(kill bool) tea.Cmd {
	if !tmux.InsideSocket(launch.OuterSocket) {
		return tea.Quit
	}
	return func() tea.Msg {
		if kill {
			tmux.Current("kill-server")
		} else {
			tmux.Current("detach-client", "-s", launch.OuterSession)
		}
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
	return m.appendDir(rows, buildTree(m.cfg.Root, m.repos, idx), "", true)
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
			parent = relDir(m.cfg.Root, m.repos[r.repo].Path)
		}
		if parent != "" {
			m.restore(dirKey(parent))
		}
	}
}

// openDirsFor opens every folder above repoPath in the tree.
func (m *Model) openDirsFor(repoPath string) {
	for d := relDir(m.cfg.Root, repoPath); d != ""; d = parentDir(d) {
		m.dirOpen[d] = true
	}
}

// togglePickedDir picks every repo in the folder, or unpicks them all when
// they are already all picked.
func (m *Model) togglePickedDir(dir string) tea.Cmd {
	var inside []string
	all := true
	for _, r := range m.repos {
		if inDir(m.cfg.Root, dir, r.Path) {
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

// glyph: ● working, ! waiting, ○ session idle, blank = no session.
func (m *Model) glyph(name string) string {
	if !m.sessions[name] {
		return " "
	}
	switch m.states[status.Key(m.cfg.Socket, name)].State {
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

const helpText = `enter  open session
j / k  move
h / l  collapse / expand
w      new worktree
x      kill session, or delete
       a worktree with no session
Alt+↑↓ previous / next session
s      pick / unpick repo
       (on a folder: all in it)
a      show all (tree) / picked
/      filter   esc clear
< / >  narrower / wider
r      rescan
q      detach (keeps running)
Q      quit orchard
Alt+B  focus / hide sidebar
Alt+S  same as Alt+B

● working  ! waiting
○ idle     ✓ picked
✉ unread   ↳ spawned by`

var (
	workingStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
	waitingStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("1")).Bold(true)
	idleStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	dimStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	currentStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("4")).Bold(true)
	selectedStyle = lipgloss.NewStyle().Reverse(true)
	dirStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("6"))
)

func (m *Model) View() string {
	if m.width == 0 {
		return ""
	}
	rows := m.rows()
	listHeight := max(m.height-2, 1)
	if m.cursor < m.offset {
		m.offset = m.cursor
	}
	if m.cursor >= m.offset+listHeight {
		m.offset = m.cursor - listHeight + 1
	}
	m.offset = min(m.offset, max(len(rows)-listHeight, 0))

	var b strings.Builder
	if m.mode == help {
		lines := strings.Split(helpText, "\n")
		for i := 0; i < listHeight+1; i++ {
			if i < len(lines) {
				b.WriteString(truncate(lines[i], m.width))
			}
			b.WriteByte('\n')
		}
		return b.String() + m.footer()
	}
	for i := m.offset; i < len(rows) && i < m.offset+listHeight; i++ {
		b.WriteString(m.renderRow(rows[i], i == m.cursor))
		b.WriteByte('\n')
	}
	for i := len(rows) - m.offset; i < listHeight; i++ {
		b.WriteByte('\n')
	}
	b.WriteString(m.footer())
	return b.String()
}

func (m *Model) renderRow(r row, selected bool) string {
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
			if inDir(m.cfg.Root, r.dir, repo.Path) {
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
		name := truncate(filepath.Base(r.dir)+"/", m.width-gw-4-lipgloss.Width(right))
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
		left = guide + arrow + truncate(name, m.width-gw-2-lipgloss.Width(right))
	default:
		repo := m.repos[r.repo]
		wt := repo.Worktrees[r.wt]
		name := tmux.SessionName(repo.Name, wt)
		if n := m.unread[name]; n > 0 {
			right += " " + waitingStyle.Render(fmt.Sprintf("✉%d", n))
		}
		if p := m.parents[name]; p != "" {
			right += " " + dimStyle.Render("↳"+p)
		}
		suffix := ""
		if wt.Base {
			suffix = " (base)"
		}
		label := truncate(wt.Label(), m.width-gw-2-lipgloss.Width(right)-len(suffix))
		switch {
		case name == m.current:
			label = currentStyle.Render(label)
		case wt.Base:
			label = dimStyle.Render(label)
		}
		left = guide + m.glyph(name) + " " + label + dimStyle.Render(suffix)
	}

	pad := strings.Repeat(" ", max(m.width-lipgloss.Width(left)-lipgloss.Width(right), 0))
	line := left + pad + right
	if selected {
		return selectedStyle.Render(stripANSI(line))
	}
	return line
}

func (m *Model) footer() string {
	switch m.mode {
	case newWorktree:
		return "branch: " + m.input + "█\n" + dimStyle.Render("enter create · esc cancel")
	case confirming:
		return waitingStyle.Render(truncate(m.prompt+" y/N", m.width)) + "\n"
	case help:
		return dimStyle.Render("any key to close")
	case filtering:
		return "/" + m.filter + "█\n" + dimStyle.Render("enter keep · esc clear")
	}
	hint := "⏎ open · s pick · ? keys"
	if m.filter != "" {
		hint = "filter: " + m.filter + " (esc)"
	}
	return dimStyle.Render(truncate(m.msg, m.width)) + "\n" + dimStyle.Render(truncate(hint, m.width))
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
