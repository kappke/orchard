package workspace

import (
	"strings"
	"testing"

	"orchard/internal/config"
	"orchard/internal/git"
)

func TestResolve(t *testing.T) {
	repos := []git.Repo{
		{Name: "api", Path: "/p/api"},
		{Name: "auth-api", Path: "/p/work/auth-api"},
		{Name: "work/web", Path: "/p/work/web"},
		{Name: "me/web", Path: "/p/me/web"},
		{Name: "frontend", Path: "/p/frontend"},
	}
	cases := map[string]string{
		"api":              "/p/api", // exact name beats substring of auth-api
		"/p/work/auth-api": "/p/work/auth-api",
		"work/web":         "/p/work/web",
		"front":            "/p/frontend",
		"auth":             "/p/work/auth-api",
	}
	for q, want := range cases {
		got, err := Resolve(repos, q)
		if err != nil || got.Path != want {
			t.Errorf("Resolve(%q) = %v, %v; want %s", q, got.Path, err, want)
		}
	}
	if _, err := Resolve(repos, "web"); err == nil || !strings.Contains(err.Error(), "me/web, work/web") {
		t.Errorf("ambiguous basename: err = %v", err)
	}
	if _, err := Resolve(repos, "nope"); err == nil {
		t.Error("missing repo resolved")
	}
}

func TestClaudeWindow(t *testing.T) {
	w := []config.Window{{Name: "term"}, {Name: "ai", Cmd: "claude --continue"}, {Name: "code", Cmd: "nvim ."}}
	if got := ClaudeWindow(w); got != 1 {
		t.Errorf("got %d", got)
	}
	if got := ClaudeWindow([]config.Window{{Name: "term"}}); got != 0 {
		t.Errorf("fallback got %d", got)
	}
}

func TestWorktreeForBranch(t *testing.T) {
	r := git.Repo{Worktrees: []git.Worktree{{Path: "/a", Branch: "main"}, {Path: "/b", Branch: "feat/x"}}}
	if wt, ok := WorktreeForBranch(r, "feat/x"); !ok || wt.Path != "/b" {
		t.Errorf("got %v %v", wt, ok)
	}
	if _, ok := WorktreeForBranch(r, "other"); ok {
		t.Error("found missing branch")
	}
}
