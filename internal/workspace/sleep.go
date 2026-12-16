package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"orchard/internal/config"
	"orchard/internal/inbox"
	"orchard/internal/status"
	"orchard/internal/tmux"
)

// SleepingSession is a session Sleep closed, as Wake reopens it.
type SleepingSession struct {
	SavedSession
	Slept time.Time `json:"slept"`
}

// HomeSession is the session the launcher opens on a fresh work server.
// Sleep opens it again rather than leave the server without sessions,
// which would end it.
const HomeSession = "home"

func sleepingFile(socket string) string {
	return filepath.Join(config.StateDir(), "sleeping", url.PathEscape(socket)+".json")
}

// Sleeping lists the sessions asleep on socket, in the order they were put
// to sleep.
func Sleeping(socket string) []SleepingSession {
	var list []SleepingSession
	if data, err := os.ReadFile(sleepingFile(socket)); err == nil {
		_ = json.Unmarshal(data, &list)
	}
	return list
}

func saveSleeping(socket string, list []SleepingSession) error {
	path := sleepingFile(socket)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, _ := json.MarshalIndent(list, "", "  ")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Sleep closes the running sessions names, keeping what Wake needs to reopen
// them where they were, Claude conversation included. Routine sessions are
// refused: they close themselves. An agent's chat stays closed while asleep
// (EnsureAgents skips it) and wakes when opened or sent a task.
func Sleep(srv tmux.Server, names ...string) error {
	paths := srv.SessionPaths()
	ids := srv.SessionIDs()
	var asleep []SleepingSession
	for _, name := range names {
		dir, ok := paths[name]
		if !ok {
			return fmt.Errorf("no session %s", name)
		}
		s, ok := saveSession(srv.Socket, ids, name, dir)
		if !ok {
			return fmt.Errorf("%s is a routine session", name)
		}
		asleep = append(asleep, SleepingSession{SavedSession: s, Slept: time.Now()})
	}
	list := slices.DeleteFunc(Sleeping(srv.Socket), func(s SleepingSession) bool { return slices.Contains(names, s.Name) })
	if err := saveSleeping(srv.Socket, append(list, asleep...)); err != nil {
		return err
	}
	if remaining := len(paths) - len(names); remaining <= 0 {
		home, _ := os.UserHomeDir()
		_ = srv.NewSession("-d", "-s", HomeSession, "-c", home)
	}
	var errs []error
	// Spawned sessions first, as killSessions does, so the root goes last.
	for i := len(names) - 1; i >= 0; i-- {
		key := status.Key(srv.Socket, names[i])
		if err := srv.Kill(names[i]); err != nil {
			errs = append(errs, err)
		}
		status.Remove(key)
		inbox.Forget(key)
	}
	return errors.Join(errs...)
}

func isAgentChat(name string) bool {
	rest, ok := strings.CutPrefix(name, "agent/")
	return ok && !strings.Contains(rest, "/")
}

// Wake reopens sleeping session name together with the rest of its sleeping
// tree (the sleeping session its parents lead up to, and everything
// spawned under that), root first. Returns the names it opened; none when
// name isn't asleep.
func Wake(cfg *config.Config, srv tmux.Server, name string) ([]string, error) {
	list := Sleeping(srv.Socket)
	tree := sleepingTree(list, name)
	if len(tree) == 0 {
		return nil, nil
	}
	running := srv.Sessions()
	var woke []string
	var errs []error
	for _, s := range tree {
		if !running[s.Name] {
			if err := recreate(cfg, srv, s.SavedSession); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", s.Name, err))
				continue
			}
			woke = append(woke, s.Name)
		}
		list = slices.DeleteFunc(list, func(o SleepingSession) bool { return o.Name == s.Name })
	}
	if err := saveSleeping(srv.Socket, list); err != nil {
		errs = append(errs, err)
	}
	return woke, errors.Join(errs...)
}

// ForgetSleeping drops sleeping sessions without reopening them.
func ForgetSleeping(socket string, names ...string) error {
	list := Sleeping(socket)
	n := len(list)
	list = slices.DeleteFunc(list, func(s SleepingSession) bool { return slices.Contains(names, s.Name) })
	if len(list) == n {
		return nil
	}
	return saveSleeping(socket, list)
}

// sleepingTree is the sleeping tree holding name, root first, each session
// before the ones it spawned.
func sleepingTree(list []SleepingSession, name string) []SleepingSession {
	byName := map[string]SleepingSession{}
	children := map[string][]string{}
	for _, s := range list {
		byName[s.Name] = s
	}
	if _, ok := byName[name]; !ok {
		return nil
	}
	for _, s := range list {
		if _, ok := byName[s.Parent]; ok && s.Parent != s.Name {
			children[s.Parent] = append(children[s.Parent], s.Name)
		}
	}
	root := name
	for i := 0; i < 64; i++ {
		p := byName[root].Parent
		if _, ok := byName[p]; !ok || p == root {
			break
		}
		root = p
	}
	var tree []SleepingSession
	seen := map[string]bool{}
	var add func(string)
	add = func(n string) {
		if seen[n] {
			return
		}
		seen[n] = true
		tree = append(tree, byName[n])
		kids := children[n]
		sort.Strings(kids)
		for _, k := range kids {
			add(k)
		}
	}
	add(root)
	return tree
}

// SleepIdle puts to sleep every session tree that has gone cfg.SleepAfter
// without anyone looking at it, typing in it or Claude working in it.
// A tree sleeps whole or not at all; agents' chats, routine sessions,
// home and trees with queued messages stay. Returns what it put to sleep.
func SleepIdle(cfg *config.Config, srv tmux.Server, now time.Time) ([]string, error) {
	after := cfg.SleepAfterDuration()
	if after <= 0 {
		return nil, nil
	}
	out, err := srv.Output("list-sessions", "-F", "#{session_name}\t#{session_attached}\t#{session_activity}\t#{session_last_attached}")
	if err != nil {
		return nil, nil
	}
	ids := srv.SessionIDs()
	type info struct {
		parent     string
		awake      bool // must stay open: in use, busy, or never sleeps
		claudePane string
	}
	sessions := map[string]*info{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 4 {
			continue
		}
		name := f[0]
		key := status.Key(srv.Socket, name)
		in := &info{}
		last := unixTime(f[2])
		if t := unixTime(f[3]); t.After(last) {
			last = t
		}
		meta, hasMeta := inbox.LoadMeta(key)
		if hasMeta {
			in.parent = meta.ParentName(ids)
		}
		st, hasStatus := status.Read(key)
		if hasStatus && st.Updated.After(last) {
			last = st.Updated
		}
		in.awake = f[1] != "0" || name == HomeSession || isAgentChat(name) ||
			(hasMeta && meta.Routine != "") ||
			(hasStatus && (st.State == status.Working || st.State == status.Waiting || st.Background)) ||
			inbox.Count(key) > 0 || now.Sub(last) < after
		in.claudePane = st.Pane
		sessions[name] = in
	}
	// Agents' chats are kept open, so their spawned sessions form trees of
	// their own.
	rootOf := func(name string) string {
		for i := 0; i < 64; i++ {
			p := sessions[name].parent
			if _, ok := sessions[p]; !ok || p == name || isAgentChat(p) {
				break
			}
			name = p
		}
		return name
	}
	trees := map[string][]string{}
	for name := range sessions {
		if !isAgentChat(name) {
			r := rootOf(name)
			trees[r] = append(trees[r], name)
		}
	}
	var slept []string
	var errs []error
	var parents map[int]bool
	roots := make([]string, 0, len(trees))
	for r := range trees {
		roots = append(roots, r)
	}
	sort.Strings(roots)
	for _, root := range roots {
		tree := trees[root]
		if slices.ContainsFunc(tree, func(n string) bool { return sessions[n].awake }) {
			continue
		}
		// Checked last, only for trees that would sleep: it lists processes.
		if parents == nil {
			parents = tmux.ProcessParents()
		}
		if slices.ContainsFunc(tree, func(n string) bool { return runsSomething(cfg, srv, n, sessions[n].claudePane, parents) }) {
			continue
		}
		sort.Slice(tree, func(i, j int) bool { return tree[i] == root || (tree[j] != root && tree[i] < tree[j]) })
		if err := Sleep(srv, tree...); err != nil {
			errs = append(errs, err)
			continue
		}
		slept = append(slept, tree...)
	}
	return slept, errors.Join(errs...)
}

// runsSomething: a terminal of session name has a process running in it
// (in the foreground or as a background job), which sleep would kill.
// Claude's pane and windows still running their configured command (an
// editor, say) don't count: those come back on wake.
func runsSomething(cfg *config.Config, srv tmux.Server, name, claudePane string, parents map[int]bool) bool {
	panes, err := srv.SessionPanes(name)
	if err != nil {
		return false
	}
	configured := map[string]string{}
	for _, w := range cfg.Windows {
		if f := strings.Fields(w.Cmd); len(f) > 0 {
			configured[w.Name] = filepath.Base(f[0])
		}
	}
	for _, p := range panes {
		if p.ID == claudePane || p.Command == "claude" || p.Command == configured[p.Window] {
			continue
		}
		if parents[p.PID] {
			return true
		}
	}
	return false
}

func unixTime(s string) time.Time {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil || n == 0 {
		return time.Time{}
	}
	return time.Unix(n, 0)
}
