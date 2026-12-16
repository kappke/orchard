package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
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
	got := RepoNames([]string{"/r"}, []string{"/r/api", "/r/work/foo", "/r/me/foo"})
	want := map[string]string{"/r/api": "api", "/r/work/foo": "work/foo", "/r/me/foo": "me/foo"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
	got = RepoNames([]string{"/r", "/s"}, []string{"/r/foo", "/s/foo", "/s/bar"})
	want = map[string]string{"/r/foo": "r/foo", "/s/foo": "s/foo", "/s/bar": "bar"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
}

func TestRelPath(t *testing.T) {
	for _, c := range []struct {
		roots      []string
		path, want string
	}{
		{[]string{"/p"}, "/p/work/a", "work/a"},
		{[]string{"/p", "/code"}, "/code/a", "code/a"},
		{[]string{"/p", "/p/work"}, "/p/work/a", "work/a"}, // deepest root wins
		{[]string{"/p", "/code"}, "/codex/a", "a"},         // outside every root
		{[]string{"/p", "/code"}, "/p/..x/a", "p/..x/a"},
	} {
		if got := RelPath(c.roots, c.path); got != c.want {
			t.Errorf("RelPath(%v, %q) = %q, want %q", c.roots, c.path, got, c.want)
		}
	}
}

func TestScanDedupesNestedRoots(t *testing.T) {
	root := t.TempDir()
	_ = os.MkdirAll(filepath.Join(root, "work/b/.git"), 0o755)
	if got := Scan([]string{root, filepath.Join(root, "work")}, nil); len(got) != 1 {
		t.Fatalf("got %d repos", len(got))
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

func TestRemoveWorktree(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "r")
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	run("init", "-q")
	run("commit", "-q", "--allow-empty", "-m", "init")
	clean, err := AddWorktree(repo, "clean")
	if err != nil {
		t.Fatal(err)
	}
	dirty, err := AddWorktree(repo, "dirty")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirty, "wip.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := RemoveWorktree(repo, clean); err != nil {
		t.Fatalf("clean worktree: %v", err)
	}
	if _, err := os.Stat(clean); !os.IsNotExist(err) {
		t.Fatal("clean worktree still on disk")
	}
	if err := RemoveWorktree(repo, dirty); err == nil {
		t.Fatal("dirty worktree removed without force")
	}
}

func TestMarkBase(t *testing.T) {
	wts := []Worktree{
		{Path: "/r", Branch: "feat", Main: true},
		{Path: "/r/a", Branch: "x"},
		{Path: "/r/master", Branch: "master"},
	}
	got := markBase("/r", wts, "master")
	if got[0].Path != "/r/master" || !got[0].Base || got[0].Missing || got[1].Path != "/r" || got[2].Path != "/r/a" || got[1].Base {
		t.Fatalf("default branch: %+v", got)
	}
	got = markBase("/r", wts, "develop")
	if len(got) != 4 || got[0].Branch != "develop" || !got[0].Base || !got[0].Missing || got[0].Path != WorktreeDir("/r", "develop") {
		t.Fatalf("placeholder: %+v", got)
	}
	if got := markBase("/r", wts, ""); !reflect.DeepEqual(got, wts) {
		t.Fatalf("no default: %+v", got)
	}
}

func TestInit(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tools", "new")
	if err := Init(dir); err != nil {
		t.Fatal(err)
	}
	wts, err := ListWorktrees(dir)
	if err != nil || len(wts) != 1 || !wts[0].Main || wts[0].Missing {
		t.Fatalf("worktrees %+v, err %v", wts, err)
	}
	if err := Init(dir); err == nil {
		t.Error("Init over an existing folder succeeded")
	}
}

func TestCloneName(t *testing.T) {
	for url, want := range map[string]string{
		"git@github.com:me/api.git":     "api",
		"https://github.com/me/web/":    "web",
		"https://github.com/me/cli.git": "cli",
		"host:repo":                     "repo",
	} {
		if got := CloneName(url); got != want {
			t.Errorf("CloneName(%q) = %q, want %q", url, got, want)
		}
	}
}

func TestClone(t *testing.T) {
	src := filepath.Join(t.TempDir(), "src")
	if err := Init(src); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "a", "dst")
	if err := Clone(src, dst); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dst, ".git")); err != nil {
		t.Fatal(err)
	}
	if err := Clone(src, dst); err == nil {
		t.Error("cloned over an existing folder")
	}
}

func TestIsGitHubShorthand(t *testing.T) {
	for url, want := range map[string]bool{
		"me/api":                    true,
		"me/api.git":                true,
		"git@github.com:me/api.git": false,
		"https://github.com/me/api": false,
		"./me/api":                  false,
		"~/src/api":                 false,
		"/src/api":                  false,
		"a/b/c":                     false,
		"api":                       false,
	} {
		if got := IsGitHubShorthand(url); got != want {
			t.Errorf("IsGitHubShorthand(%q) = %v, want %v", url, got, want)
		}
	}
}

func TestCloneShorthandUsesGh(t *testing.T) {
	bin := t.TempDir()
	log := filepath.Join(bin, "args")
	stub := "#!/bin/sh\necho \"$@\" > " + log + "\nmkdir -p \"$4\"\n"
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	dst := filepath.Join(t.TempDir(), "api")
	if err := Clone("me/api", dst); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(log)
	if want := "repo clone me/api " + dst + " -- --quiet\n"; string(got) != want {
		t.Errorf("gh args %q, want %q", got, want)
	}
}

func TestAddWorktreeBase(t *testing.T) {
	root := t.TempDir()
	git := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	origin, repo := filepath.Join(root, "origin"), filepath.Join(root, "repo")
	if err := os.MkdirAll(origin, 0o755); err != nil {
		t.Fatal(err)
	}
	git(origin, "init", "-q", "-b", "main")
	git(origin, "commit", "-q", "--allow-empty", "-m", "one")
	git(root, "clone", "-q", origin, repo)
	git(origin, "branch", "remote-only")
	// Lands on origin after the clone: only a fetch brings it.
	git(origin, "commit", "-q", "--allow-empty", "-m", "two")
	// The main checkout sits on a feature branch.
	git(repo, "checkout", "-q", "-b", "feature")
	git(repo, "commit", "-q", "--allow-empty", "-m", "wip")

	dir, err := AddWorktree(repo, "new")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := git(dir, "rev-parse", "HEAD"), git(origin, "rev-parse", "main"); got != want {
		t.Errorf("new branch at %s, want origin/main %s", got, want)
	}
	if up := exec.Command("git", "-C", dir, "rev-parse", "--abbrev-ref", "@{upstream}").Run(); up == nil {
		t.Error("new branch tracks the default branch")
	}
	dir, err = AddWorktree(repo, "remote-only")
	if err != nil {
		t.Fatal(err)
	}
	if got := git(dir, "rev-parse", "--abbrev-ref", "@{upstream}"); got != "origin/remote-only" {
		t.Errorf("remote branch checked out tracking %q", got)
	}
}
