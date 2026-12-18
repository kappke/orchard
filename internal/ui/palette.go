package ui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"orchard/internal/config"
	"orchard/internal/git"
	"orchard/internal/launch"
	"orchard/internal/notice"
	"orchard/internal/routine"
	"orchard/internal/selfupdate"
	"orchard/internal/status"
	"orchard/internal/tmux"
	"orchard/internal/workspace"
)

// Palette is the Ctrl+P popup: the commands, first "Jump to session…" (fuzzy
// search over sessions and worktrees), and a quick "new chat" with the typed
// text.
// It runs in a tmux popup on the outer server and exits once an action ran.
type Palette struct {
	cfg *config.Config
	srv tmux.Server

	repos    []git.Repo
	sessions map[string]bool
	states   map[string]status.State
	paths    map[string]string // session → start directory
	parents  map[string]string
	sleeping map[string]string // sleeping session → session that spawned it
	current  string

	executions []routine.Execution // past routine runs, newest first
	notices    []notice.Notice
	closed     []workspace.ClosedTree // newest first

	query          string
	queryBack      int  // cursor position in query, from its end (edit)
	jump           bool // listing sessions and worktrees ("Jump to session…") instead of the commands
	cursor, offset int
	width, height  int

	ask       string // label of the text asked before an action runs
	askHint   string // footer while asking: what to type
	input     string
	inputBack int
	onInput   func(string) tea.Cmd
	prompt    string // confirmation question
	onYes     func() tea.Cmd
	msg       string

	head     int   // lines the query or input took as last drawn
	lineItem []int // item index of each list line as last drawn, -1 for headers
	hover    int   // item under the mouse, -1 for none

	// A sub-list picked from before an action runs (e.g. the repo of a new
	// worktree); esc goes back to the commands.
	sub      []paletteItem
	subLabel string
	subTyped func(query string) (paletteItem, bool) // extra row made from the query
	subBack  func() tea.Cmd                         // what esc goes back to, when not the commands

	// The chat being started: the message prompt for it is open, or the
	// "Ask Claude" row is in the list. Tab cycles its account, which
	// defaults to the one the config picks for the folder.
	chatDir string
	account string

	updating bool // "Update orchard" is running; enter backgrounds it
	subOnly  bool // opened on a sub-list (the changelog, notifications): esc closes
	spin     int
}

type paletteItem struct {
	name    string
	detail  string // second column: branch, or the chat text
	hint    string
	glyph   string
	section string // header drawn above the item in the unfiltered list
	running bool
	pinned  bool           // listed first, in list order, whenever it matches
	style   lipgloss.Style // of the name (and glyph, for commands)
	act     func() tea.Cmd
	pos     []int // matched rune positions in matchText
	score   int
}

func (it paletteItem) matchText() string {
	if it.detail == "" {
		return it.name
	}
	return it.name + " " + it.detail
}

type paletteSnapshot struct {
	sessions map[string]bool
	states   map[string]status.State
	paths    map[string]string
	parents  map[string]string // spawned session → session that spawned it
	sleeping map[string]string // sleeping session → session that spawned it
	current  string

	executions []routine.Execution
	notices    []notice.Notice
	closed     []workspace.ClosedTree
}

// Palette views RunPalette can open on instead of the default list.
const (
	ChangelogView = "changelog" // what the last update pulled
	NoticesView   = "notices"   // the notifications
)

// RunPalette runs the palette, on view when it names one.
func RunPalette(cfg *config.Config, view string) error {
	p := &Palette{cfg: cfg, srv: tmux.Server{Socket: cfg.Socket}, sessions: map[string]bool{}, hover: -1}
	switch view {
	case ChangelogView:
		p.showChangelog(selfupdate.Load().Commits)
		p.subOnly = true
	case NoticesView:
		p.showNotices()
		p.subOnly = true
	case "":
	default:
		return fmt.Errorf("no palette view %q", view)
	}
	_, err := tea.NewProgram(p, tea.WithAltScreen(), tea.WithMouseAllMotion()).Run()
	return err
}

func (p *Palette) Init() tea.Cmd {
	srv, roots, prune := p.srv, p.cfg.Roots, p.cfg.Prune
	return tea.Batch(
		func() tea.Msg {
			snap := paletteSnapshot{sessions: srv.Sessions(), states: status.ReadAll(), paths: srv.SessionPaths(),
				executions: routine.LoadExecutions(), notices: notice.List(), closed: workspace.Closed(srv.Socket)}
			snap.parents, _ = loadInbox(srv, snap.sessions)
			snap.sleeping = loadSleeping(srv.Socket, snap.sessions)
			if tty := innerClient(); tty != "" {
				snap.current = srv.ClientSession(tty)
			}
			return snap
		},
		func() tea.Msg { return reposMsg(git.Scan(roots, prune)) },
	)
}

func (p *Palette) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		p.width, p.height = msg.Width, msg.Height
	case paletteSnapshot:
		p.sessions, p.states, p.paths, p.current = msg.sessions, msg.states, msg.paths, msg.current
		p.sleeping = msg.sleeping
		p.parents, p.executions, p.notices, p.closed = msg.parents, msg.executions, msg.notices, msg.closed
	case reposMsg:
		p.repos = msg
	case configErrMsg:
		first, _, _ := strings.Cut(msg.err.Error(), "\n")
		return p, p.confirm("config error: "+first+" · edit again?", p.editConfig)
	case spinMsg:
		if p.updating {
			return p, p.updateTick()
		}
	case doneMsg:
		if msg.err != nil {
			first, _, _ := strings.Cut(msg.err.Error(), "\n")
			p.msg = "error: " + strings.TrimPrefix(first, "fatal: ")
			return p, nil
		}
		return p, tea.Quit
	case tea.KeyMsg:
		p.hover = -1
		return p, p.key(msg)
	case tea.MouseMsg:
		return p, p.mouse(msg)
	}
	return p, nil
}

// listTop is the screen line of the first list line: below the query
// lines and their rule.
func (p *Palette) listTop() int { return max(p.head, 1) + 1 }

// mouse: hovering highlights an item, a click runs it, the wheel moves the
// cursor. Ignored while a prompt or confirmation is open.
func (p *Palette) mouse(msg tea.MouseMsg) tea.Cmd {
	if p.onInput != nil || p.onYes != nil {
		return nil
	}
	item := -1
	if line := msg.Y - p.listTop(); line >= 0 && line < len(p.lineItem) {
		item = p.lineItem[line]
	}
	switch {
	case msg.Action == tea.MouseActionMotion:
		p.hover = item
	case msg.Action != tea.MouseActionPress:
	case msg.Button == tea.MouseButtonWheelUp:
		return p.key(tea.KeyMsg{Type: tea.KeyUp})
	case msg.Button == tea.MouseButtonWheelDown:
		return p.key(tea.KeyMsg{Type: tea.KeyDown})
	case msg.Button == tea.MouseButtonLeft && item >= 0:
		p.cursor = item
		return p.key(tea.KeyMsg{Type: tea.KeyEnter})
	}
	return nil
}

func (p *Palette) key(k tea.KeyMsg) tea.Cmd {
	switch {
	case p.updating:
		if k.Type == tea.KeyEnter || k.Type == tea.KeyEsc || k.Type == tea.KeyCtrlC {
			return tea.Quit
		}
		return nil
	case p.onYes != nil:
		yes := p.onYes
		p.onYes, p.prompt = nil, ""
		if confirmed(p.cfg, k) {
			return yes()
		}
		return nil
	case p.onInput != nil:
		switch k.Type {
		case tea.KeyEnter:
			submit := p.onInput
			p.onInput, p.chatDir, p.askHint = nil, "", ""
			return submit(strings.TrimSpace(p.input))
		case tea.KeyEsc:
			p.onInput, p.chatDir, p.askHint = nil, "", ""
		case tea.KeyTab, tea.KeyShiftTab:
			p.cycleAccount(k.Type == tea.KeyTab)
		default:
			p.input, p.inputBack, _ = edit(p.input, p.inputBack, k)
		}
		return nil
	}

	items := p.items()
	switch k.String() {
	// The popup also receives the Ctrl+P that opened it, so it can't close
	// the palette.
	case "esc":
		if back := p.subBack; back != nil {
			p.subBack = nil
			return back()
		}
		if (p.sub != nil || p.jump) && !p.subOnly {
			p.sub, p.subTyped, p.jump, p.query, p.cursor = nil, nil, false, "", 0
			return nil
		}
		return tea.Quit
	case "ctrl+c":
		return tea.Quit
	case "ctrl+p":
	case "enter":
		if p.cursor < len(items) && items[p.cursor].act != nil {
			p.msg = ""
			return items[p.cursor].act()
		}
	case "tab", "shift+tab":
		if p.chatDir != "" {
			p.cycleAccount(k.String() == "tab")
		} else if k.String() == "tab" {
			p.cursor++
		} else {
			p.cursor--
		}
	case "up", "ctrl+k":
		p.cursor--
	case "down", "ctrl+j":
		p.cursor++
	case "pgup":
		p.cursor -= p.listHeight()
	case "pgdown":
		p.cursor += p.listHeight()
	default:
		before := p.query
		p.query, p.queryBack, _ = edit(p.query, p.queryBack, k)
		if p.query != before {
			p.cursor = 0
		}
	}
	p.cursor = min(max(p.cursor, 0), max(len(p.items())-1, 0))
	return nil
}

// askFor shows an input line (prefilled with initial) and runs submit with
// the answer.
func (p *Palette) askFor(label, initial string, submit func(string) tea.Cmd) tea.Cmd {
	p.ask, p.input, p.inputBack, p.onInput, p.askHint = label, initial, 0, submit, ""
	return nil
}

func (p *Palette) confirm(prompt string, onYes func() tea.Cmd) tea.Cmd {
	p.prompt, p.onYes = prompt, onYes
	return nil
}

// items are the matches for the query, best first: the commands (a leading
// ">", from when they needed one, is ignored), or the sessions and worktrees
// after "Jump to session…", plus a new chat with the typed text (first when
// nothing else matches, or a jump query reads like a sentence).
func (p *Palette) items() []paletteItem {
	query, sub := p.query, false
	var all []paletteItem
	switch {
	case p.sub != nil:
		all, sub = p.sub, true
	case p.jump:
		all = p.targets()
	default:
		query = strings.TrimPrefix(query, ">")
		all = p.commands()
	}
	query = strings.TrimSpace(query)
	var out []paletteItem
	for _, it := range all {
		if query != "" {
			var ok bool
			if it.score, it.pos, ok = fuzzy(query, it.matchText()); !ok {
				continue
			}
			if it.running {
				it.score += 30
			}
			it.section = ""
		}
		out = append(out, it)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].pinned || out[j].pinned {
			return out[i].pinned && !out[j].pinned
		}
		return out[i].score > out[j].score
	})
	if p.sub != nil && p.subTyped != nil {
		if it, ok := p.subTyped(query); ok {
			act := it.act
			it.act = func() tea.Cmd {
				p.sub, p.subTyped = nil, nil
				return act()
			}
			out = append([]paletteItem{it}, out...)
		}
	}
	if p.onInput == nil {
		p.chatDir = ""
	}
	if sub || query == "" {
		return out
	}
	if p.onInput == nil {
		p.chatDir = p.cfg.ChatDir
	}
	hint := "→ " + workspace.ChatName(query) + " in " + tildePath(p.cfg.ChatDir)
	if len(p.cfg.Accounts) > 1 {
		hint += " as " + p.chatAccount(p.cfg.ChatDir)
	}
	chat := paletteItem{
		name:  "Ask Claude",
		glyph: focusStyle.Render("✦"),
		hint:  hint,
		act:   func() tea.Cmd { return p.chat(p.cfg.ChatDir, query) },
	}
	chat.detail = query
	// Command names hold spaces too, so only a jump query that reads like a
	// sentence puts the chat first.
	if (p.jump && strings.Contains(query, " ")) || len(out) == 0 {
		return append([]paletteItem{chat}, out...)
	}
	return append(out, chat)
}

// targets: running sessions (the current one last), then every other
// worktree.
func (p *Palette) targets() []paletteItem {
	var running, current, idle []paletteItem
	known := map[string]bool{}
	add := func(name string, it paletteItem) {
		it.glyph = stateGlyph(p.sessions[name], p.states[status.Key(p.cfg.Socket, name)])
		it.running = p.sessions[name]
		if _, ok := p.sleeping[name]; ok {
			it.glyph, it.hint = sleepGlyph, "asleep · wakes"
		}
		switch {
		case name == p.current:
			it.hint = "current"
			current = append(current, it)
		case p.sessions[name]:
			running = append(running, it)
		default:
			idle = append(idle, it)
		}
	}
	for _, repo := range p.repos {
		for _, wt := range repo.Worktrees {
			name := tmux.SessionName(repo.Name, wt)
			known[name] = true
			it := paletteItem{name: repo.Name, detail: wt.Label()}
			if wt.Missing {
				it.hint = "create worktree"
				it.act = func() tea.Cmd { return p.addWorktree(repo, wt.Branch) }
			} else {
				it.act = func() tea.Cmd { return openWorktree(p.cfg, p.srv, repo, wt) }
			}
			add(name, it)
		}
	}
	var loose []string
	for name := range p.sessions {
		if !known[name] {
			loose = append(loose, name)
		}
	}
	sort.Strings(loose)
	for _, name := range loose {
		add(name, paletteItem{name: name, act: func() tea.Cmd { return p.switchTo(name) }})
	}
	var asleep []string
	for name := range p.sleeping {
		if !known[name] {
			asleep = append(asleep, name)
		}
	}
	sort.Strings(asleep)
	for _, name := range asleep {
		add(name, paletteItem{name: name, act: func() tea.Cmd { return wakeSession(p.cfg, p.srv, name) }})
	}
	sessions := append(running, current...)
	if len(sessions) > 0 {
		sessions[0].section = "Sessions"
	}
	if len(idle) > 0 {
		idle[0].section = "Worktrees"
	}
	return append(sessions, idle...)
}

func (p *Palette) commands() []paletteItem {
	cmd := func(text string, act func() tea.Cmd) paletteItem {
		return paletteItem{name: text, glyph: dimStyle.Render("›"), act: act}
	}
	styled := func(style lipgloss.Style) func(string, func() tea.Cmd) paletteItem {
		return func(text string, act func() tea.Cmd) paletteItem {
			return paletteItem{name: text, glyph: style.Render("›"), style: style, act: act}
		}
	}
	create, destroy := styled(primaryStyle), styled(dangerStyle)
	chatIn := func(dir string) tea.Cmd {
		p.askFor("message", "", func(text string) tea.Cmd { return p.chat(dir, text) })
		p.chatDir, p.account = dir, ""
		return nil
	}
	kill := func(name string) tea.Cmd {
		return p.confirm("kill "+name+"?", func() tea.Cmd { return killSession(p.srv, name) })
	}
	// "Jump to session…" comes first, then the kills, pinned in this order:
	// the current session's tree (the session that spawned the rest, first,
	// then everything spawned from it), the current session, any session.
	jump := cmd("Jump to session…", func() tea.Cmd {
		p.jump, p.query, p.cursor = true, "", 0
		return nil
	})
	jump.style, jump.glyph = focusStyle, focusStyle.Render("›")
	items := []paletteItem{jump}
	if tree, _ := sessionTree(p.current, p.sessions, p.parents); len(tree) > 1 {
		label := fmt.Sprintf("Kill session tree (%s + %d spawned)", tree[0], len(tree)-1)
		items = append(items, destroy(label, func() tea.Cmd {
			return p.confirm(fmt.Sprintf("kill %d sessions: %s?", len(tree), strings.Join(tree, ", ")), func() tea.Cmd {
				// Spawned ones first, so the root goes last.
				order := slices.Clone(tree)
				slices.Reverse(order)
				return killSessions(p.srv, order...)
			})
		}))
	}
	if p.sessions[p.current] {
		items = append(items, destroy("Kill current session ("+p.current+")", func() tea.Cmd { return kill(p.current) }))
	}
	items = append(items, destroy("Kill session…", func() tea.Cmd {
		var names []string
		for name := range p.sessions {
			names = append(names, name)
		}
		sort.Strings(names)
		var sessions []paletteItem
		for _, name := range names {
			sessions = append(sessions, paletteItem{name: name,
				glyph: stateGlyph(true, p.states[status.Key(p.cfg.Socket, name)]),
				act:   func() tea.Cmd { return kill(name) }})
		}
		return p.pick("kill", sessions)
	}))
	if tree, _ := sessionTree(p.current, p.sessions, p.parents); len(tree) > 0 {
		label := "Sleep session (" + tree[0] + ")"
		if len(tree) > 1 {
			label = fmt.Sprintf("Sleep session tree (%s + %d spawned)", tree[0], len(tree)-1)
		}
		items = append(items, cmd(label, func() tea.Cmd { return sleepSessions(p.srv, tree...) }))
	}
	for i := range items {
		items[i].pinned = true
	}
	items = append(items, p.noticesCommand())
	if len(p.closed) > 0 {
		items = append(items, cmd("Reopen closed session…", p.showClosed))
	}
	items = append(items, create("New chat", func() tea.Cmd { return chatIn(p.cfg.ChatDir) }))
	if dir := p.paths[p.current]; dir != "" {
		items = append(items, create("New chat here ("+tildePath(dir)+")", func() tea.Cmd { return chatIn(dir) }))
	}
	items = append(items,
		create("New chat in repo…", func() tea.Cmd {
			var repos []paletteItem
			for _, repo := range p.repos {
				dir := repo.Main().Path
				repos = append(repos, paletteItem{name: repo.Name, detail: tildePath(dir), glyph: dimStyle.Render("›"),
					act: func() tea.Cmd { return chatIn(dir) }})
			}
			p.pick("repo or folder", repos)
			p.subTyped = func(query string) (paletteItem, bool) {
				if !looksLikePath(query) {
					return paletteItem{}, false
				}
				return paletteItem{name: "Folder " + query, glyph: dimStyle.Render("›"), act: func() tea.Cmd {
					dir, err := existingDir(query)
					if err != nil {
						p.msg = "error: " + err.Error()
						return nil
					}
					return chatIn(dir)
				}}, true
			}
			return nil
		}),
	)
	newWorktree := func(repo git.Repo) tea.Cmd {
		return p.askFor("branch in "+repo.Name, "", func(branch string) tea.Cmd { return p.addWorktree(repo, branch) })
	}
	repo, wt, inWorktree := p.currentWorktree()
	if inWorktree {
		items = append(items, create("New worktree here ("+repo.Name+")", func() tea.Cmd { return newWorktree(repo) }))
	}
	if inWorktree && deletable(wt) {
		items = append(items, destroy("Delete current worktree ("+p.current+")", func() tea.Cmd { return p.deleteWorktree(repo, wt) }))
	}
	items = append(items, destroy("Delete worktree…", func() tea.Cmd {
		var wts []paletteItem
		for _, repo := range p.repos {
			for _, wt := range repo.Worktrees {
				if !deletable(wt) {
					continue
				}
				it := paletteItem{name: repo.Name + " " + wt.Label(), detail: tildePath(wt.Path), glyph: dimStyle.Render("›"),
					act: func() tea.Cmd { return p.deleteWorktree(repo, wt) }}
				if p.sessions[tmux.SessionName(repo.Name, wt)] {
					it.hint = "running"
				}
				wts = append(wts, it)
			}
		}
		return p.pick("delete worktree", wts)
	}))
	items = append(items, create("New worktree in repo…", func() tea.Cmd {
		var repos []paletteItem
		for _, repo := range p.repos {
			repos = append(repos, paletteItem{name: repo.Name, glyph: dimStyle.Render("›"),
				act: func() tea.Cmd { return newWorktree(repo) }})
		}
		return p.pick("repo", repos)
	}))
	newProject := func(root string) tea.Cmd {
		return p.pick("new project in "+tildePath(root), []paletteItem{
			{name: "Empty repo", glyph: dimStyle.Render("›"), act: func() tea.Cmd {
				return p.askFor("new project in "+tildePath(root), "", func(name string) tea.Cmd { return p.newProject(root, name, "") })
			}},
			{name: "Clone repo", glyph: dimStyle.Render("›"), act: func() tea.Cmd {
				p.askFor("clone URL into "+tildePath(root), "", func(url string) tea.Cmd {
					url = strings.TrimSpace(url)
					if url == "" {
						return nil
					}
					return p.askFor("folder in "+tildePath(root), git.CloneName(url), func(name string) tea.Cmd { return p.newProject(root, name, url) })
				})
				p.askHint = "owner/repo (via gh) or a git URL"
				return nil
			}},
		})
	}
	items = append(items, create("New project…", func() tea.Cmd {
		if len(p.cfg.Roots) == 1 {
			return newProject(p.cfg.Roots[0])
		}
		var roots []paletteItem
		for _, root := range p.cfg.Roots {
			roots = append(roots, paletteItem{name: tildePath(root), glyph: dimStyle.Render("›"),
				act: func() tea.Cmd { return newProject(root) }})
		}
		return p.pick("root", roots)
	}))
	focus := func(key string) func() tea.Cmd {
		return func() tea.Cmd {
			return func() tea.Msg {
				if !tmux.FocusRole("sidebar", key) {
					return doneMsg{err: errors.New("no sidebar pane")}
				}
				_ = launch.RestoreWidth(p.cfg)
				return doneMsg{}
			}
		}
	}
	items = append(items, p.configCommands()...)
	if len(p.cfg.Agents) > 0 {
		items = append(items, cmd("Focus agents [1]", focus("1")))
	}
	items = append(items, cmd("Focus sessions [2]", focus("2")))
	return append(items,
		cmd("Focus repos [3]", focus("3")),
		cmd("Focus pull requests [4]", focus("4")),
		cmd("Focus ports [5]", focus("5")),
		destroy("Quit orchard", func() tea.Cmd {
			return p.confirm("quit orchard (sessions keep running)?", func() tea.Cmd { return quit() })
		}),
	)
}

// pick shows items as a searchable sub-list headed by label; picking one
// leaves the sub-list and runs its action. Items without one only inform.
func (p *Palette) pick(label string, items []paletteItem) tea.Cmd {
	for i, it := range items {
		act := it.act
		if act == nil {
			continue
		}
		items[i].act = func() tea.Cmd {
			p.sub, p.subTyped = nil, nil
			return act()
		}
	}
	p.sub, p.subLabel, p.subTyped, p.subBack, p.query, p.cursor = items, label, nil, nil, "", 0
	return nil
}

// looksLikePath: the query is a folder typed out rather than a filter.
func looksLikePath(query string) bool {
	return strings.HasPrefix(query, "/") || strings.HasPrefix(query, "~") || strings.HasPrefix(query, ".")
}

// currentRepo is the repo whose worktree the current session shows.
func (p *Palette) currentWorktree() (git.Repo, git.Worktree, bool) {
	for _, repo := range p.repos {
		for _, wt := range repo.Worktrees {
			if tmux.SessionName(repo.Name, wt) == p.current {
				return repo, wt, true
			}
		}
	}
	return git.Repo{}, git.Worktree{}, false
}

// deleteWorktree asks, then removes wt and kills the sessions started in it
// (its own and any spawned there), spawned ones first.
func (p *Palette) deleteWorktree(repo git.Repo, wt git.Worktree) tea.Cmd {
	var kill []string
	for name := range p.sessions {
		dir := p.paths[name]
		if dir == wt.Path || strings.HasPrefix(dir, strings.TrimSuffix(wt.Path, "/")+"/") {
			kill = append(kill, name)
		}
	}
	depth := func(name string) int {
		d := 0
		for seen := map[string]bool{}; p.parents[name] != "" && !seen[name]; d++ {
			seen[name], name = true, p.parents[name]
		}
		return d
	}
	sort.Slice(kill, func(i, j int) bool {
		if di, dj := depth(kill[i]), depth(kill[j]); di != dj {
			return di > dj
		}
		return kill[i] < kill[j]
	})
	question := "delete worktree " + repo.Name + " " + wt.Label() + "?"
	if len(kill) > 0 {
		question = fmt.Sprintf("delete worktree %s %s and kill %s?", repo.Name, wt.Label(), strings.Join(kill, ", "))
	}
	return p.confirm(question, func() tea.Cmd { return deleteWorktree(p.srv, repo, wt, kill) })
}

// deletable: linked worktrees that exist (not the main checkout, not a
// branch without one).
func deletable(wt git.Worktree) bool { return !wt.Main && !wt.Missing }

// chat opens a new session outside repos in dir with Claude started on text
// (or idle when text is empty), named after the text's first words, or chat,
// chat-2, … without text. With text, `orchard chat-name` then renames it to
// what Haiku calls it.
func (p *Palette) chat(dir, text string) tea.Cmd {
	taken := map[string]bool{}
	for name := range p.sessions {
		taken[name] = true
	}
	for _, repo := range p.repos {
		for _, wt := range repo.Worktrees {
			taken[tmux.SessionName(repo.Name, wt)] = true
		}
	}
	name := workspace.FreeName(workspace.ChatName(text), taken)
	account := p.chatAccount(dir)
	claude := "claude"
	if text != "" {
		claude += " " + workspace.ShellQuote(text)
	}
	cfg, srv := p.cfg, p.srv
	return func() tea.Msg {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return doneMsg{err: err}
		}
		if _, err := workspace.EnsureWith(cfg, srv, name, dir, cfg.Accounts[account], claude); err != nil {
			return doneMsg{err: err}
		}
		if text != "" {
			workspace.Detach("chat-name", name, account, text)
		}
		return switchWork(srv, name)
	}
}

// chatAccount is the account a chat in dir opens with: the one picked with
// Tab, else the one the config assigns to dir.
func (p *Palette) chatAccount(dir string) string {
	if _, ok := p.cfg.Accounts[p.account]; ok {
		return p.account
	}
	name, _ := p.cfg.AccountFor(dir)
	return name
}

// cycleAccount moves the chat being started to the next (or previous)
// account.
func (p *Palette) cycleAccount(forward bool) {
	names := p.cfg.AccountNames()
	if p.chatDir == "" || len(names) < 2 {
		return
	}
	i := 0
	for j, n := range names {
		if n == p.chatAccount(p.chatDir) {
			i = j
		}
	}
	step := 1
	if !forward {
		step = len(names) - 1
	}
	p.account = names[(i+step)%len(names)]
}

func (p *Palette) addWorktree(repo git.Repo, branch string) tea.Cmd {
	if branch == "" {
		return nil
	}
	p.msg = "adding " + branch + "…"
	cfg, srv := p.cfg, p.srv
	return func() tea.Msg {
		path, setupErr := workspace.AddWorktree(cfg, repo, branch)
		if path == "" {
			return doneMsg{err: setupErr}
		}
		d := openWorktree(cfg, srv, repo, git.Worktree{Path: path, Branch: branch})().(doneMsg)
		if d.err == nil {
			d.err = setupErr
		}
		return d
	}
}

// newProject creates the repo root/name (name may hold subfolders), empty or
// cloned from url, and opens its session.
func (p *Palette) newProject(root, name, url string) tea.Cmd {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil
	}
	dir := filepath.Join(root, name)
	if rel, err := filepath.Rel(root, dir); err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
		p.msg = "error: " + name + " is not inside " + tildePath(root)
		return nil
	}
	paths := []string{dir}
	for _, repo := range p.repos {
		paths = append(paths, repo.Path)
	}
	repo := git.Repo{Name: git.RepoNames(p.cfg.Roots, paths)[dir], Path: dir}
	p.msg = "creating " + tildePath(dir) + "…"
	create := func() error { return git.Init(dir) }
	if url != "" {
		p.msg = "cloning into " + tildePath(dir) + "…"
		create = func() error { return git.Clone(url, dir) }
	}
	cfg, srv := p.cfg, p.srv
	return func() tea.Msg {
		if err := create(); err != nil {
			return doneMsg{err: err}
		}
		return openWorktree(cfg, srv, repo, repo.Main())()
	}
}

func (p *Palette) switchTo(name string) tea.Cmd {
	srv := p.srv
	return func() tea.Msg { return switchWork(srv, name) }
}

func homeDir() string {
	home, _ := os.UserHomeDir()
	return home
}

func tildePath(path string) string {
	if home := homeDir(); home != "" && strings.HasPrefix(path, home) {
		return "~" + strings.TrimPrefix(path, home)
	}
	return path
}

// fuzzy matches query's runes in order within text, ignoring case and spaces
// in the query. Consecutive runs and word starts score higher; long texts
// score a little lower so tighter matches win.
func fuzzy(query, text string) (score int, pos []int, ok bool) {
	q := []rune(strings.ToLower(strings.ReplaceAll(query, " ", "")))
	t := []rune(strings.ToLower(text))
	if len(q) == 0 {
		return 0, nil, true
	}
	qi, prev := 0, -2
	for i, r := range t {
		if r != q[qi] {
			continue
		}
		score++
		if i == prev+1 {
			score += 4
		}
		if i == 0 || strings.ContainsRune(" /-_.", t[i-1]) {
			score += 3
		}
		pos, prev = append(pos, i), i
		if qi++; qi == len(q) {
			return score*10 - len(t), pos, true
		}
	}
	return 0, nil, false
}

var (
	primaryStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("4"))
	dangerStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
	matchStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("3")).Bold(true)
	detailStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("6"))
	sectionStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("8")).Bold(true)
	pointerStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("4")).Bold(true)
)

// listHeight is the number of list lines: the query lines, their rule and
// the footer take the rest.
func (p *Palette) listHeight() int { return max(p.height-max(p.head, 1)-2, 1) }

// maxHead caps the lines a long query or message wraps to.
func (p *Palette) maxHead() int { return max(min(6, p.height/3), 1) }

// View: the query line and a rule, the list, then a key hint line. The box
// around it is the popup's own border (outer.tmux.conf), so it also frames
// the editor that "Edit config" runs in the popup.
func (p *Palette) View() string {
	if p.width == 0 {
		return ""
	}
	w := p.width - 2 // a space of padding on each side
	var lines []string
	switch {
	case p.onYes != nil:
		lines = append(lines, waitingStyle.Render(truncate(p.prompt+confirmHint(p.cfg), w)))
	case p.onInput != nil:
		label := focusStyle.Render(p.ask + " ")
		if p.chatDir != "" && len(p.cfg.Accounts) > 1 {
			label = focusStyle.Render(p.ask) + dimStyle.Render(" as ") + detailStyle.Render(p.chatAccount(p.chatDir)) + " "
		}
		lines = append(lines, editLines(label, p.input, p.inputBack, w, p.maxHead())...)
	default:
		prefix := pointerStyle.Render("❯ ")
		if p.sub != nil {
			prefix = focusStyle.Render(p.subLabel+" ") + prefix
		} else if p.jump {
			prefix = focusStyle.Render("session ") + prefix
		}
		lines = append(lines, editLines(prefix, p.query, p.queryBack, w, p.maxHead())...)
	}
	p.head = len(lines)
	h := p.listHeight()
	lines = append(lines, dimStyle.Render(strings.Repeat("─", w)))

	items := p.items()
	var list []string
	if p.onYes == nil && p.onInput == nil {
		list = p.renderList(items, w, h)
	}
	for len(list) < h {
		list = append(list, "")
	}
	lines = append(lines, list...)

	footer := "↑↓ move · enter run · esc close"
	if p.jump {
		footer = "↑↓ move · enter open · esc back"
	}
	if p.chatDir != "" && len(p.cfg.Accounts) > 1 {
		footer = "↑↓ move · enter open · tab account · esc"
	}
	if p.sub != nil {
		footer = "↑↓ move · enter pick · esc back"
	}
	switch {
	case p.onInput != nil && p.chatDir != "" && len(p.cfg.Accounts) > 1:
		footer = "enter start · tab account · esc back"
	case p.onInput != nil:
		footer = p.inputFooter()
	case p.onYes != nil:
		footer = "y yes · any other key no"
	}
	count := ""
	if p.onYes == nil && p.onInput == nil {
		count = fmt.Sprintf("%d/%d", min(p.cursor+1, len(items)), len(items))
	}
	if p.msg != "" {
		footer = p.msg
	}
	if p.updating {
		footer, count = spinner(p.spin)+" updating orchard… · enter background", ""
	}
	lines = append(lines, fill(dimStyle.Render(truncate(footer, w-len(count)-1)), dimStyle.Render(count), w, noCursor))

	for i, l := range lines {
		lines[i] = " " + l
	}
	return strings.Join(lines, "\n")
}

// renderList draws the items that fit in h lines around the cursor, with
// section headers, the name column aligned to the widest name shown.
func (p *Palette) renderList(items []paletteItem, w, h int) []string {
	p.lineItem = p.lineItem[:0]
	if len(items) == 0 {
		return []string{dimStyle.Render("no matches")}
	}
	p.cursor = min(p.cursor, len(items)-1)
	// Headers take lines too: count them when keeping the cursor in view.
	lineOf := make([]int, len(items))
	n := 0
	for i, it := range items {
		if it.section != "" {
			n++
		}
		lineOf[i] = n
		n++
	}
	first := lineOf[p.cursor]
	if items[p.cursor].section != "" {
		first--
	}
	if first < p.offset {
		p.offset = first
	}
	if lineOf[p.cursor] >= p.offset+h {
		p.offset = lineOf[p.cursor] - h + 1
	}
	p.offset = max(min(p.offset, n-h), 0)

	nameW := 0
	for i, it := range items {
		if lineOf[i] >= p.offset && lineOf[i] < p.offset+h && it.detail != "" {
			nameW = max(nameW, lipgloss.Width(it.name))
		}
	}
	nameW = min(nameW, w*2/5)

	var out []string
	for i, it := range items {
		if it.section != "" && lineOf[i]-1 >= p.offset && lineOf[i]-1 < p.offset+h {
			out = append(out, sectionStyle.Render(strings.ToUpper(it.section)))
			p.lineItem = append(p.lineItem, -1)
		}
		if lineOf[i] >= p.offset && lineOf[i] < p.offset+h {
			out = append(out, p.renderItem(it, i == p.cursor, i == p.hover, nameW, w))
			p.lineItem = append(p.lineItem, i)
		}
	}
	return out
}

func (p *Palette) renderItem(it paletteItem, selected, hover bool, nameW, w int) string {
	pointer := "  "
	if selected {
		pointer = pointerStyle.Render("▌ ")
	}
	glyph := it.glyph
	if glyph == "" {
		glyph = " "
	}
	right := ""
	if it.hint != "" {
		right = dimStyle.Render(it.hint)
	}
	matched := map[int]bool{}
	for _, i := range it.pos {
		matched[i] = true
	}
	room := w - 4 - lipgloss.Width(right) - 1
	width := room
	if it.detail != "" {
		width = nameW
	}
	name := highlightRunes(truncate(it.name, width), 0, matched, selected, it.style)
	left := pointer + glyph + " " + name
	if it.detail != "" {
		left += strings.Repeat(" ", max(nameW-lipgloss.Width(it.name), 0)+2)
		detail := truncate(it.detail, max(room-nameW-2, 0))
		left += highlightRunes(detail, len([]rune(it.name))+1, matched, selected, detailStyle)
	}
	return fill(left, right, w, rowLook(false, false, hover && !selected))
}

// highlightRunes renders s (which starts at rune offset off of the matched
// text) in style, with matched runes in matchStyle and everything bold on the
// selected row.
func highlightRunes(s string, off int, matched map[int]bool, selected bool, style lipgloss.Style) string {
	if selected {
		style = style.Bold(true)
	}
	var b strings.Builder
	for i, r := range []rune(s) {
		if matched[off+i] {
			b.WriteString(matchStyle.Render(string(r)))
		} else {
			b.WriteString(style.Render(string(r)))
		}
	}
	return b.String()
}

// showClosed lists the session trees closed lately, newest first; picking
// one reopens the whole tree, Claude resumed, and switches to its root.
func (p *Palette) showClosed() tea.Cmd {
	now := time.Now()
	var items []paletteItem
	for _, t := range p.closed {
		root := t.Root().Name
		it := paletteItem{name: root, detail: tildePath(t.Root().Dir), hint: noticeTime(t.Closed, now),
			glyph: dimStyle.Render("↺")}
		if n := len(t.Sessions) - 1; n > 0 {
			it.name += fmt.Sprintf(" +%d", n)
		}
		cfg, srv := p.cfg, p.srv
		it.act = func() tea.Cmd {
			return func() tea.Msg {
				opened, err := workspace.Reopen(cfg, srv, root)
				if len(opened) == 0 && err != nil {
					return doneMsg{err: err}
				}
				done := switchWork(srv, root)
				if len(opened) > 1 {
					done.msg = "reopened " + strings.Join(opened, ", ")
				}
				if done.err == nil {
					done.err = err
				}
				return done
			}
		}
		items = append(items, it)
	}
	return p.pick("reopen", items)
}
