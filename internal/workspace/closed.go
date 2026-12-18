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
	"strings"
	"time"

	"orchard/internal/config"
	"orchard/internal/tmux"
)

// ClosedKeep is how many closed session trees Closed remembers.
const ClosedKeep = 15

// ClosedTree is a session tree that was closed (killed, not put to sleep),
// as Reopen brings it back: root first, each session before the ones it
// spawned.
type ClosedTree struct {
	Closed   time.Time      `json:"closed"`
	Sessions []SavedSession `json:"sessions"`
}

// Root is the session the rest of the tree was spawned from.
func (t ClosedTree) Root() SavedSession { return t.Sessions[0] }

type closedStore struct {
	// Server is the tmux server pid the list was last updated on. Sessions
	// a new server doesn't have weren't closed: the old server died, and
	// Restore brings them back.
	Server string       `json:"server"`
	Trees  []ClosedTree `json:"trees"`
}

func closedFile(socket string) string {
	return filepath.Join(config.StateDir(), "closed", url.PathEscape(socket)+".json")
}

func loadClosed(socket string) closedStore {
	var st closedStore
	if data, err := os.ReadFile(closedFile(socket)); err == nil {
		_ = json.Unmarshal(data, &st)
	}
	return st
}

func saveClosed(socket string, st closedStore) error {
	path := closedFile(socket)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, _ := json.MarshalIndent(st, "", "  ")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Closed lists the session trees closed on socket, newest first.
func Closed(socket string) []ClosedTree {
	return loadClosed(socket).Trees
}

// serverPID is the pid of the server the session ids come from.
func serverPID(ids map[string]string) string {
	for id := range ids {
		if pid, _, ok := strings.Cut(id, "$"); ok {
			return pid
		}
	}
	return ""
}

// recordClosed adds the sessions prev had and next doesn't to the closed
// list, one entry per tree. Sessions put to sleep aren't closed, and
// neither is a session renamed (its Claude conversation still runs under
// the new name). On a server other than the last one nothing is recorded.
func recordClosed(socket string, ids map[string]string, prev, next []SavedSession, asleep map[string]bool) error {
	st := loadClosed(socket)
	server := serverPID(ids)
	sameServer := st.Server == server
	st.Server = server
	running, conversations := map[string]bool{}, map[string]bool{}
	for _, s := range next {
		running[s.Name] = true
		if s.Claude != "" {
			conversations[s.Claude] = true
		}
	}
	var gone []SavedSession
	for _, s := range prev {
		if !running[s.Name] && !asleep[s.Name] && !(s.Claude != "" && conversations[s.Claude]) {
			gone = append(gone, s)
		}
	}
	if !sameServer || len(gone) == 0 {
		if sameServer {
			return nil
		}
		return saveClosed(socket, st)
	}
	now := time.Now()
	var fresh []ClosedTree
	for _, tree := range savedTrees(gone) {
		fresh = append(fresh, ClosedTree{Closed: now, Sessions: tree})
	}
	// A tree closed again replaces its older entry.
	roots := map[string]bool{}
	for _, t := range fresh {
		roots[t.Root().Name] = true
	}
	st.Trees = slices.DeleteFunc(st.Trees, func(t ClosedTree) bool { return roots[t.Root().Name] })
	st.Trees = append(fresh, st.Trees...)
	if len(st.Trees) > ClosedKeep {
		st.Trees = st.Trees[:ClosedKeep]
	}
	return saveClosed(socket, st)
}

// Reopen brings back the closed tree rooted at root, resuming each Claude,
// and drops it from the list. Sessions already running again are skipped.
// Returns the names it opened.
func Reopen(cfg *config.Config, srv tmux.Server, root string) ([]string, error) {
	st := loadClosed(srv.Socket)
	i := slices.IndexFunc(st.Trees, func(t ClosedTree) bool { return t.Root().Name == root })
	if i < 0 {
		return nil, fmt.Errorf("no closed session %s", root)
	}
	running := srv.Sessions()
	var opened []string
	var errs []error
	for _, s := range st.Trees[i].Sessions {
		if running[s.Name] {
			continue
		}
		if fi, err := os.Stat(s.Dir); err != nil || !fi.IsDir() {
			errs = append(errs, fmt.Errorf("%s: folder %s is gone", s.Name, s.Dir))
			continue
		}
		// Wake rather than duplicate one that has since been put to sleep.
		if woke, _ := Wake(cfg, srv, s.Name); len(woke) > 0 {
			opened = append(opened, woke...)
			continue
		}
		if err := recreate(cfg, srv, s); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", s.Name, err))
			continue
		}
		opened = append(opened, s.Name)
	}
	st.Trees = slices.Delete(st.Trees, i, i+1)
	if err := saveClosed(srv.Socket, st); err != nil {
		errs = append(errs, err)
	}
	return opened, errors.Join(errs...)
}

// savedTrees groups sessions into the trees their Parent links make within
// list, each root first and every session before the ones it spawned; trees
// in list order of their roots.
func savedTrees(list []SavedSession) [][]SavedSession {
	byName := map[string]SavedSession{}
	for _, s := range list {
		byName[s.Name] = s
	}
	children := map[string][]string{}
	var roots []string
	for _, s := range list {
		if _, ok := byName[s.Parent]; ok && s.Parent != s.Name {
			children[s.Parent] = append(children[s.Parent], s.Name)
		} else {
			roots = append(roots, s.Name)
		}
	}
	seen := map[string]bool{}
	var trees [][]SavedSession
	var add func(tree *[]SavedSession, n string)
	add = func(tree *[]SavedSession, n string) {
		if seen[n] {
			return
		}
		seen[n] = true
		*tree = append(*tree, byName[n])
		kids := children[n]
		sort.Strings(kids)
		for _, k := range kids {
			add(tree, k)
		}
	}
	for _, r := range roots {
		var tree []SavedSession
		add(&tree, r)
		trees = append(trees, tree)
	}
	// A parent loop has no root: each loop becomes a tree of its own.
	for _, s := range list {
		if !seen[s.Name] {
			var tree []SavedSession
			add(&tree, s.Name)
			trees = append(trees, tree)
		}
	}
	return trees
}
