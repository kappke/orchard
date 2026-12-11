// Package delegate is the agent-facing side of orchard: an agent in one
// session spawns Claude sessions in other repos and exchanges messages with
// them (orchard list/spawn/send/report), and the Claude Code hooks deliver
// those messages.
package delegate

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"orchard/internal/config"
	"orchard/internal/git"
	"orchard/internal/inbox"
	"orchard/internal/notice"
	"orchard/internal/notify"
	"orchard/internal/status"
	"orchard/internal/tmux"
	"orchard/internal/workspace"
)

type Orchard struct {
	Cfg *config.Config
	Srv tmux.Server
	Out io.Writer
}

func New(cfg *config.Config, out io.Writer) *Orchard {
	return &Orchard{Cfg: cfg, Srv: tmux.Server{Socket: cfg.Socket}, Out: out}
}

func (o *Orchard) key(session string) string { return status.Key(o.Cfg.Socket, session) }

// caller is the orchard session this command runs in, or "" when it runs
// elsewhere (a plain terminal, another tmux server).
func (o *Orchard) caller() string {
	if socket, session, ok := tmux.CurrentSession(); ok {
		if socket == o.Cfg.Socket {
			return session
		}
		return ""
	}
	session, _ := o.Srv.SessionOfProcess(os.Getpid())
	return session
}

type SpawnOpts struct {
	Repo   string // empty: run in Dir, outside any repo (needs Session)
	Branch string
	Here   bool // use the main checkout instead of a new worktree
	Brief  string

	Dir     string
	Session string // session name when there is no Repo
	Routine string // the routine starting this session, if any
}

// target is where a spawned Claude works.
type target struct {
	session     string
	dir         string
	branch      string // "" outside a repo
	accountPath string
}

// Spawned is the session a spawn started, or sent its brief to when it was
// already open.
type Spawned struct {
	Session string
	Existed bool
}

// Spawn opens a session for repo (in a new or existing worktree for the
// branch, or the main checkout with Here) and starts Claude on the brief.
// If that session already exists, the brief is sent to it as a message.
func (o *Orchard) Spawn(opts SpawnOpts) (Spawned, error) {
	if strings.TrimSpace(opts.Brief) == "" {
		return Spawned{}, errors.New("empty brief")
	}
	t, err := o.target(opts)
	if err != nil {
		return Spawned{}, err
	}
	spawned := Spawned{Session: t.session}

	parent := ""
	if opts.Routine == "" {
		parent = o.caller()
	}
	brief := composeBrief(parent, opts.Routine, t, opts.Brief)

	if o.Srv.Sessions()[t.session] {
		from := parent
		if opts.Routine != "" {
			from = "routine " + opts.Routine
		}
		spawned.Existed = true
		if err := o.deliver(t.session, from, brief, false); err != nil {
			return spawned, err
		}
		fmt.Fprintf(o.Out, "session %s already exists; sent the brief to it as a message\n", t.session)
		return spawned, nil
	}

	briefPath, err := writeBrief(o.key(t.session), brief)
	if err != nil {
		return spawned, err
	}
	cmd := "claude \"$(cat " + workspace.ShellQuote(briefPath) + ")\""
	if _, err := workspace.EnsureAt(o.Cfg, o.Srv, t.session, t.dir, t.accountPath, cmd); err != nil {
		return spawned, err
	}
	meta := inbox.Meta{Branch: t.branch, Brief: briefPath, Created: time.Now(), Routine: opts.Routine}
	if parent != "" {
		meta.Parent, meta.ParentID = o.key(parent), o.Srv.SessionID(parent)
	}
	if err := inbox.SaveMeta(o.key(t.session), meta); err != nil {
		return spawned, err
	}

	account, _ := o.Cfg.AccountFor(t.accountPath)
	by := ""
	switch {
	case opts.Routine != "":
		by = " by routine " + opts.Routine
	case parent != "":
		by = " by " + parent
	}
	notify.Send("orchard: "+t.session+" started", "Claude spawned"+by+"\n"+firstLine(opts.Brief))
	fmt.Fprintf(o.Out, "spawned %s\n  dir:      %s\n", t.session, t.dir)
	if t.branch != "" {
		fmt.Fprintf(o.Out, "  branch:   %s\n", t.branch)
	}
	fmt.Fprintf(o.Out, "  account:  %s\n", account)
	return spawned, nil
}

// target resolves (and creates, when needed) the worktree a spawn runs in.
func (o *Orchard) target(opts SpawnOpts) (target, error) {
	if opts.Repo == "" {
		if opts.Session == "" || opts.Dir == "" {
			return target{}, errors.New("a spawn without a repo needs a session name and a directory")
		}
		name := tmux.SanitizeName(opts.Session)
		return target{session: name, dir: opts.Dir, accountPath: opts.Dir}, nil
	}
	if !opts.Here && opts.Branch == "" {
		return target{}, errors.New("--branch is required (or --here to use the main checkout)")
	}
	repos := git.Scan(o.Cfg.Roots, o.Cfg.Prune)
	repo, err := workspace.Resolve(repos, opts.Repo)
	if err != nil {
		return target{}, err
	}

	wt := repo.Main()
	if !opts.Here {
		existing, ok := workspace.WorktreeForBranch(repo, opts.Branch)
		if ok {
			wt = existing
		} else {
			path, err := workspace.AddWorktree(o.Cfg, repo, opts.Branch)
			if path == "" {
				return target{}, fmt.Errorf("creating worktree: %w", err)
			}
			if err != nil {
				fmt.Fprintf(o.Out, "warning: %v\n", err)
			}
			wt = git.Worktree{Path: path, Branch: opts.Branch}
		}
	}
	return target{session: tmux.SessionName(repo.Name, wt), dir: wt.Path, branch: wt.Label(), accountPath: repo.Path}, nil
}

func composeBrief(parent, routine string, t target, task string) string {
	var b strings.Builder
	from := "orchard"
	switch {
	case routine != "":
		from = fmt.Sprintf("the orchard routine %q", routine)
	case parent != "":
		from = fmt.Sprintf("the Claude session %q via orchard", parent)
	}
	fmt.Fprintf(&b, "You were started by %s.\n", from)
	if t.branch != "" {
		fmt.Fprintf(&b, "Work only in this repository: %s (branch %s).\n\n", t.dir, t.branch)
	} else {
		fmt.Fprintf(&b, "Working directory: %s.\n\n", t.dir)
	}
	b.WriteString("Task:\n")
	b.WriteString(strings.TrimSpace(task))
	b.WriteString("\n")
	if parent != "" {
		b.WriteString("\nWhen you finish, or if you are blocked or need a decision, report back with:\n")
		b.WriteString("  orchard report \"<short summary>\"\n")
		b.WriteString("Messages from that session may arrive later, prefixed with [orchard].\n")
	}
	if routine != "" {
		b.WriteString("\nWhen you finish, post the results to the user's orchard notifications (title: one line saying what you found; body: the details they need, in Markdown):\n")
		b.WriteString("  orchard notice \"<title>\" --body - <<'EOF'\n  <details>\n  EOF\n")
		b.WriteString("Post once, at the end. Your session closes on its own after you stop.\n")
	}
	return b.String()
}

func writeBrief(key, text string) (string, error) {
	dir := filepath.Join(status.Dir(), "briefs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, fmt.Sprintf("%s-%d.md", url.PathEscape(key), time.Now().UnixNano()))
	return path, os.WriteFile(path, []byte(text), 0o600)
}

// Send queues a message for a session and delivers it right away when that
// session's Claude is idle; otherwise the Stop hook delivers it.
func (o *Orchard) Send(target, text string) error {
	if strings.TrimSpace(text) == "" {
		return errors.New("empty message")
	}
	if !o.Srv.Sessions()[target] {
		return fmt.Errorf("no session %q (see `orchard list`)", target)
	}
	return o.deliver(target, o.caller(), text, false)
}

// Report sends a message to the session that spawned this one.
func (o *Orchard) Report(text string) error {
	me := o.caller()
	if me == "" {
		return errors.New("not running inside an orchard session")
	}
	meta, ok := inbox.LoadMeta(o.key(me))
	if !ok || meta.Parent == "" {
		return fmt.Errorf("session %q was not spawned by another session; use `orchard send <session>`", me)
	}
	parent := meta.ParentName(o.Srv.SessionIDs())
	if !o.Srv.Sessions()[parent] {
		return fmt.Errorf("parent session %q is gone", parent)
	}
	return o.deliver(parent, me, text, true)
}

// Notice posts an entry to the notifications menu, as the session it runs
// in (and its routine, for a routine's session). A routine's run gets a
// desktop notification when its session closes, other sessions now unless
// the user is watching them.
func (o *Orchard) Notice(title, body string) error {
	n := notice.Notice{Title: title, Body: body, Session: o.caller()}
	if n.Session != "" {
		if meta, ok := inbox.LoadMeta(o.key(n.Session)); ok {
			n.Routine = meta.Routine
		}
	}
	n, err := notice.Post(n)
	if err != nil {
		return err
	}
	if n.Routine == "" && (n.Session == "" || !o.Srv.Watched(n.Session)) {
		notify.Send("orchard: "+n.Title, n.From()+"\n"+firstLine(n.Body))
	}
	fmt.Fprintln(o.Out, "posted to the orchard notifications")
	return nil
}

// deliver queues text for target and types it in right away if target's
// Claude is idle. alert notifies the user (for reports coming back to them).
func (o *Orchard) deliver(target, from, text string, alert bool) error {
	if from == "" {
		from = "user"
	}
	key := o.key(target)
	if err := inbox.Put(key, inbox.Message{From: from, Text: text}); err != nil {
		return err
	}
	st, known := status.ReadAll()[key]
	switch {
	case known && st.State == status.Idle && st.Pane != "":
		msgs := inbox.Take(key)
		if len(msgs) == 0 {
			fmt.Fprintf(o.Out, "delivered to %s\n", target) // a hook got there first
			break
		}
		if err := o.Srv.Paste(st.Pane, inbox.Format(msgs)); err != nil {
			for _, m := range msgs {
				_ = inbox.Put(key, m)
			}
			return fmt.Errorf("typing into %s: %w", target, err)
		}
		fmt.Fprintf(o.Out, "delivered to %s\n", target)
	case known && (st.State == status.Working || st.State == status.Waiting):
		fmt.Fprintf(o.Out, "queued for %s (it is %s); delivered when it finishes its current turn\n", target, st.State)
	default:
		fmt.Fprintf(o.Out, "queued for %s; no Claude status for it yet, delivered when its Claude next finishes a turn\n", target)
	}
	if alert && !o.Srv.Watched(target) {
		notify.Send("orchard: "+from+" reported", firstLine(text))
	}
	return nil
}

// Entry is one worktree in `orchard list`.
type Entry struct {
	Repo     string `json:"repo"`
	RepoPath string `json:"repo_path"`
	Account  string `json:"account"`
	Branch   string `json:"branch"`
	Path     string `json:"path"`
	Main     bool   `json:"main"`
	Session  string `json:"session"`
	Running  bool   `json:"running"`
	State    string `json:"state,omitempty"`
	Parent   string `json:"parent,omitempty"`
	Inbox    int    `json:"inbox,omitempty"`
}

func (o *Orchard) List(asJSON bool) error {
	sessions := o.Srv.Sessions()
	ids := o.Srv.SessionIDs()
	states := status.ReadAll()
	var entries []Entry
	for _, r := range git.Scan(o.Cfg.Roots, o.Cfg.Prune) {
		account, _ := o.Cfg.AccountFor(r.Path)
		for _, wt := range r.Worktrees {
			if wt.Missing {
				continue
			}
			name := tmux.SessionName(r.Name, wt)
			e := Entry{
				Repo: r.Name, RepoPath: r.Path, Account: account,
				Branch: wt.Label(), Path: wt.Path, Main: wt.Main,
				Session: name, Running: sessions[name], Inbox: inbox.Count(o.key(name)),
			}
			if e.Running {
				e.State = states[o.key(name)].State
			}
			if meta, ok := inbox.LoadMeta(o.key(name)); ok && meta.Parent != "" {
				e.Parent = meta.ParentName(ids)
			}
			entries = append(entries, e)
		}
	}
	if asJSON {
		enc := json.NewEncoder(o.Out)
		enc.SetIndent("", "  ")
		return enc.Encode(entries)
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].Running && !entries[j].Running })
	for _, e := range entries {
		state := "-"
		if e.Running {
			state = e.State
			if state == "" {
				state = "running"
			}
		}
		fmt.Fprintf(o.Out, "%-30s %-10s %-8s %s\n", e.Session, state, e.Account, e.Path)
	}
	return nil
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	if len(line) > 120 {
		line = line[:117] + "…"
	}
	return line
}
