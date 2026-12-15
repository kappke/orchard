// Package workspace turns repos and worktrees into tmux sessions. Shared by
// the sidebar and the agent-facing CLI (spawn/send).
package workspace

import (
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"orchard/internal/config"
	"orchard/internal/git"
	"orchard/internal/tmux"
)

// Ensure creates the session for wt unless it already exists. A non-empty
// claudeCmd replaces the command of the Claude window.
func Ensure(cfg *config.Config, srv tmux.Server, repo git.Repo, wt git.Worktree, claudeCmd string) (name string, created bool, err error) {
	name = tmux.SessionName(repo.Name, wt)
	created, err = EnsureAt(cfg, srv, name, wt.Path, repo.Path, claudeCmd)
	return name, created, err
}

// EnsureAt creates session name in dir unless it already exists, with the
// Claude account that matches accountPath.
func EnsureAt(cfg *config.Config, srv tmux.Server, name, dir, accountPath, claudeCmd string) (created bool, err error) {
	_, acct := cfg.AccountFor(accountPath)
	return EnsureWith(cfg, srv, name, dir, acct, claudeCmd)
}

// EnsureWith is EnsureAt with the Claude account given. A sleeping session
// wakes instead, with its tree, resuming its Claude conversation; it counts
// as existing (created false), so a brief goes to it as a message.
func EnsureWith(cfg *config.Config, srv tmux.Server, name, dir string, acct config.Account, claudeCmd string) (created bool, err error) {
	if srv.Sessions()[name] {
		return false, nil
	}
	if woke, err := Wake(cfg, srv, name); err != nil || slices.Contains(woke, name) {
		return false, err
	}
	windows := cfg.Windows
	if claudeCmd != "" {
		windows = withClaudeCmd(windows, claudeCmd)
	}
	return true, create(srv, name, dir, acct, windows)
}

func create(srv tmux.Server, name, dir string, acct config.Account, windows []config.Window) error {
	// Claude reads MCP servers and project state from ~/.claude.json only
	// when CLAUDE_CONFIG_DIR is unset; set to ~/.claude it switches to
	// ~/.claude/.claude.json, which `claude mcp add` never wrote to.
	env := map[string]string{}
	if !acct.IsDefaultDir() {
		env["CLAUDE_CONFIG_DIR"] = acct.Dir
	}
	return srv.Create(name, dir, env, windows)
}

// withClaudeCmd copies windows with cmd in the Claude window.
func withClaudeCmd(windows []config.Window, cmd string) []config.Window {
	if len(windows) == 0 {
		return windows
	}
	windows = append([]config.Window(nil), windows...)
	windows[ClaudeWindow(windows)].Cmd = cmd
	return windows
}

// ClaudeWindow is the index of the window running Claude: the first whose
// command starts with "claude", else the first window.
func ClaudeWindow(windows []config.Window) int {
	for i, w := range windows {
		if w.Cmd == "claude" || strings.HasPrefix(w.Cmd, "claude ") {
			return i
		}
	}
	return 0
}

// Resolve finds a repo by sidebar name, path, basename, or unique substring.
func Resolve(repos []git.Repo, query string) (git.Repo, error) {
	abs, _ := filepath.Abs(config.Expand(query))
	tiers := []func(git.Repo) bool{
		func(r git.Repo) bool { return r.Name == query || r.Path == abs },
		func(r git.Repo) bool { return filepath.Base(r.Path) == query },
		func(r git.Repo) bool { return strings.Contains(strings.ToLower(r.Name), strings.ToLower(query)) },
	}
	for _, match := range tiers {
		var found []git.Repo
		for _, r := range repos {
			if match(r) {
				found = append(found, r)
			}
		}
		switch len(found) {
		case 0:
			continue
		case 1:
			return found[0], nil
		default:
			names := make([]string, len(found))
			for i, r := range found {
				names[i] = r.Name
			}
			sort.Strings(names)
			return git.Repo{}, fmt.Errorf("%q matches several repos: %s", query, strings.Join(names, ", "))
		}
	}
	return git.Repo{}, fmt.Errorf("no repo matches %q (see `orchard list`)", query)
}

// WorktreeForBranch returns the repo's worktree that has branch checked out.
func WorktreeForBranch(repo git.Repo, branch string) (git.Worktree, bool) {
	for _, wt := range repo.Worktrees {
		if wt.Branch == branch && !wt.Missing {
			return wt, true
		}
	}
	return git.Worktree{}, false
}

// ShellQuote quotes s as one word for sh.
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
