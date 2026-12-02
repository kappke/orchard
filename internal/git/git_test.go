package git

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestParseWorktrees(t *testing.T) {
	out := `worktree /code/api
HEAD 1111111111111111111111111111111111111111
branch refs/heads/main

worktree /code/api.worktrees/feat-auth
HEAD 2222222222222222222222222222222222222222
branch refs/heads/feat/auth
locked

worktree /code/api.worktrees/hotfix
HEAD 3333333333333333333333333333333333333333
detached
prunable gitdir file points to non-existent location

`
	got := ParseWorktrees(out)
	want := []Worktree{
		{Path: "/code/api", Head: "1111111111111111111111111111111111111111", Branch: "main", Main: true},
		{Path: "/code/api.worktrees/feat-auth", Head: "2222222222222222222222222222222222222222", Branch: "feat/auth"},
		{Path: "/code/api.worktrees/hotfix", Head: "3333333333333333333333333333333333333333", Detached: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
	if l := got[2].Label(); l != "@3333333" {
		t.Errorf("detached label = %q", l)
	}
}

func TestParseWorktreesBare(t *testing.T) {
	out := "worktree /code/repo.git\nbare\n\nworktree /code/repo-main\nHEAD abc\nbranch refs/heads/main\n"
	got := ParseWorktrees(out)
	if len(got) != 1 || got[0].Path != "/code/repo-main" || got[0].Main {
		t.Fatalf("got %+v", got)
	}
}

func TestParseWorktreesEmpty(t *testing.T) {
	if got := ParseWorktrees(""); got != nil {
		t.Fatalf("got %+v", got)
	}
}

func TestRepoNames(t *testing.T) {
	got := RepoNames("/r", []string{"/r/api", "/r/work/foo", "/r/me/foo"})
	want := map[string]string{"/r/api": "api", "/r/work/foo": "work/foo", "/r/me/foo": "me/foo"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
}

func TestFindRepos(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{
		"a/.git",
		"work/b/.git",
		"work/b/nested/.git", // inside a repo: not descended into
		"node_modules/c/.git",
		"api/.git",    // a repo whose name is also a prune name
		"docs/e/.git", // pruned folder that is not itself a repo
		".hidden/d/.git",
	} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// A linked worktree has a .git file, not a directory.
	_ = os.MkdirAll(filepath.Join(root, "a.worktrees/x"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "a.worktrees/x/.git"), []byte("gitdir: ..."), 0o644)

	got := FindRepos(root, []string{"node_modules", "api", "docs"})
	want := []string{filepath.Join(root, "a"), filepath.Join(root, "api"), filepath.Join(root, "work/b")}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v\nwant %v", got, want)
	}
}

func TestWorktreeDir(t *testing.T) {
	if got := WorktreeDir("/code/api", "feat/auth"); got != "/code/api.worktrees/feat-auth" {
		t.Fatal(got)
	}
}
