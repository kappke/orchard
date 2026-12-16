package git

import (
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

type Worktree struct {
	Path     string
	Head     string
	Branch   string
	Main     bool
	Base     bool // on the repo's default branch
	Missing  bool // placeholder for the default branch: no worktree yet
	Bare     bool
	Detached bool
}

// Label is what the sidebar shows: the branch, or a short sha when detached.
func (w Worktree) Label() string {
	if w.Branch != "" {
		return w.Branch
	}
	if len(w.Head) >= 7 {
		return "@" + w.Head[:7]
	}
	return filepath.Base(w.Path)
}

type Repo struct {
	Name      string
	Path      string
	Worktrees []Worktree
}

// Main is the main checkout, which isn't necessarily Worktrees[0].
func (r Repo) Main() Worktree {
	for _, w := range r.Worktrees {
		if w.Main {
			return w
		}
	}
	return Worktree{Path: r.Path, Main: true}
}

// ParseWorktrees parses `git worktree list --porcelain`. The first entry is
// always the main worktree; bare entries are dropped.
func ParseWorktrees(out string) []Worktree {
	var (
		list []Worktree
		cur  *Worktree
	)
	flush := func() {
		if cur != nil && !cur.Bare {
			list = append(list, *cur)
		}
		cur = nil
	}
	first := true
	for _, line := range strings.Split(out, "\n") {
		key, val, _ := strings.Cut(strings.TrimRight(line, "\r"), " ")
		switch key {
		case "":
			flush()
		case "worktree":
			flush()
			cur = &Worktree{Path: val, Main: first}
			first = false
		case "HEAD":
			if cur != nil {
				cur.Head = val
			}
		case "branch":
			if cur != nil {
				cur.Branch = strings.TrimPrefix(val, "refs/heads/")
			}
		case "detached":
			if cur != nil {
				cur.Detached = true
			}
		case "bare":
			if cur != nil {
				cur.Bare = true
			}
		}
	}
	flush()
	return list
}

func ListWorktrees(repoPath string) ([]Worktree, error) {
	out, err := exec.Command("git", "-C", repoPath, "worktree", "list", "--porcelain").Output()
	if err != nil {
		return nil, err
	}
	wts := ParseWorktrees(string(out))
	return markBase(repoPath, wts, DefaultBranch(repoPath)), nil
}

// CurrentBranch is the branch checked out in dir, or "" when detached.
func CurrentBranch(dir string) string {
	out, _ := exec.Command("git", "-C", dir, "branch", "--show-current").Output()
	return strings.TrimSpace(string(out))
}

// DefaultBranch is the branch origin/HEAD points to, else main or master when
// one exists locally, else "".
func DefaultBranch(repoPath string) string {
	if out, err := exec.Command("git", "-C", repoPath, "symbolic-ref", "--short", "refs/remotes/origin/HEAD").Output(); err == nil {
		if _, b, ok := strings.Cut(strings.TrimSpace(string(out)), "/"); ok {
			return b
		}
	}
	for _, b := range []string{"main", "master"} {
		if exec.Command("git", "-C", repoPath, "show-ref", "--verify", "--quiet", "refs/heads/"+b).Run() == nil {
			return b
		}
	}
	return ""
}

// markBase moves the worktree on the default branch first and flags it.
// When no worktree has that branch, a Missing placeholder stands in for it.
func markBase(repoPath string, wts []Worktree, defaultBranch string) []Worktree {
	if defaultBranch == "" {
		return wts
	}
	for i, w := range wts {
		if w.Branch == defaultBranch {
			w.Base = true
			out := append([]Worktree{w}, wts[:i]...)
			return append(out, wts[i+1:]...)
		}
	}
	base := Worktree{Path: WorktreeDir(repoPath, defaultBranch), Branch: defaultBranch, Base: true, Missing: true}
	return append([]Worktree{base}, wts...)
}

// FindRepos walks root for directories containing a `.git` directory. It does
// not descend into a repo once found, nor into hidden or pruned directories.
func FindRepos(root string, prune []string) []string {
	skip := map[string]bool{}
	for _, p := range prune {
		skip[p] = true
	}
	var repos []string
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		// Repo check first: prune names like `api` or `docs` are meant for
		// folders inside projects, not for project roots with those names.
		if fi, err := os.Stat(filepath.Join(path, ".git")); err == nil && fi.IsDir() {
			repos = append(repos, path)
			return filepath.SkipDir
		}
		if path != root && (skip[d.Name()] || strings.HasPrefix(d.Name(), ".")) {
			return filepath.SkipDir
		}
		return nil
	})
	return repos
}

// RelPath is repoPath relative to the deepest root containing it. With more
// than one root it is prefixed by that root's basename, so repos under
// different roots stay apart. Outside every root it is the basename.
func RelPath(roots []string, repoPath string) string {
	best, rel := "", filepath.Base(repoPath)
	for _, root := range roots {
		r, err := filepath.Rel(root, repoPath)
		if err != nil || r == ".." || strings.HasPrefix(r, "../") || len(root) <= len(best) {
			continue
		}
		best, rel = root, r
		if len(roots) > 1 {
			rel = filepath.Join(filepath.Base(root), r)
		}
	}
	return rel
}

// RepoNames gives each repo its basename, falling back to its RelPath when
// two repos share a basename.
func RepoNames(roots []string, paths []string) map[string]string {
	count := map[string]int{}
	for _, p := range paths {
		count[filepath.Base(p)]++
	}
	names := map[string]string{}
	for _, p := range paths {
		name := filepath.Base(p)
		if count[name] > 1 {
			name = RelPath(roots, p)
		}
		names[p] = name
	}
	return names
}

// Scan finds the repos under every root, each once even when roots nest.
func Scan(roots []string, prune []string) []Repo {
	seen := map[string]bool{}
	var paths []string
	for _, root := range roots {
		for _, p := range FindRepos(root, prune) {
			if !seen[p] {
				seen[p] = true
				paths = append(paths, p)
			}
		}
	}
	names := RepoNames(roots, paths)
	repos := make([]Repo, len(paths))
	var wg sync.WaitGroup
	for i, p := range paths {
		wg.Add(1)
		go func() {
			defer wg.Done()
			wts, err := ListWorktrees(p)
			if err != nil || len(wts) == 0 {
				wts = []Worktree{{Path: p, Main: true}}
			}
			repos[i] = Repo{Name: names[p], Path: p, Worktrees: wts}
		}()
	}
	wg.Wait()
	sort.Slice(repos, func(i, j int) bool {
		return strings.ToLower(repos[i].Name) < strings.ToLower(repos[j].Name)
	})
	return repos
}

// WorktreeDir places new worktrees next to the repo: <parent>/<repo>.worktrees/<branch>.
func WorktreeDir(repoPath, branch string) string {
	dir := strings.NewReplacer("/", "-", " ", "-").Replace(branch)
	return filepath.Join(filepath.Dir(repoPath), filepath.Base(repoPath)+".worktrees", dir)
}

// AddWorktree checks out an existing (local or remote) branch, or creates a
// new one from the default branch: origin's when there is one, fetched first
// so it is current, else the local one, else HEAD. Not from the main
// checkout's HEAD, which may be some other feature branch.
func AddWorktree(repoPath, branch string) (string, error) {
	dir := WorktreeDir(repoPath, branch)
	fetchOrigin(repoPath)
	if exec.Command("git", "-C", repoPath, "worktree", "add", dir, branch).Run() == nil {
		return dir, nil
	}
	// --no-track: from origin/main, git would set main as the new branch's
	// upstream, so pull and status would follow main.
	args := []string{"-C", repoPath, "worktree", "add", "--no-track", "-b", branch, dir}
	if base := newBranchBase(repoPath); base != "" {
		args = append(args, base)
	}
	out, err := exec.Command("git", args...).CombinedOutput()
	if err != nil {
		return "", &cmdError{strings.TrimSpace(string(out))}
	}
	return dir, nil
}

// fetchOrigin updates origin's branches, best effort. Offline or without
// credentials it gives up rather than hang or prompt: in its own session ssh
// has no terminal to ask a passphrase on (the sidebar's, otherwise).
func fetchOrigin(repoPath string) {
	if exec.Command("git", "-C", repoPath, "remote", "get-url", "origin").Run() != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", repoPath, "fetch", "--quiet", "origin")
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	_ = cmd.Run()
}

func newBranchBase(repoPath string) string {
	def := DefaultBranch(repoPath)
	if def == "" {
		return ""
	}
	if exec.Command("git", "-C", repoPath, "show-ref", "--verify", "--quiet", "refs/remotes/origin/"+def).Run() == nil {
		return "origin/" + def
	}
	if exec.Command("git", "-C", repoPath, "show-ref", "--verify", "--quiet", "refs/heads/"+def).Run() == nil {
		return def
	}
	return ""
}

// Init creates path and an empty repo in it. It refuses a path that exists,
// so it never turns a folder with something in it into a repo.
func Init(path string) error {
	if _, err := os.Stat(path); err == nil {
		return &cmdError{path + " already exists"}
	}
	if err := os.MkdirAll(path, 0o755); err != nil {
		return err
	}
	out, err := exec.Command("git", "init", "--quiet", path).CombinedOutput()
	if err != nil {
		return &cmdError{strings.TrimSpace(string(out))}
	}
	return nil
}

// Clone clones url into path, refusing a path that exists like Init. A
// GitHub "owner/repo" goes through `gh repo clone`, with gh's auth and
// protocol; anything else (git@host:…, https://…, a local path) through git.
// Git never prompts for credentials: nothing could answer it.
func Clone(url, path string) error {
	if _, err := os.Stat(path); err == nil {
		return &cmdError{path + " already exists"}
	}
	cmd := exec.Command("git", "clone", "--quiet", url, path)
	if IsGitHubShorthand(url) {
		cmd = exec.Command("gh", "repo", "clone", url, path, "--", "--quiet")
	}
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		return &cmdError{strings.TrimSpace(string(out))}
	}
	return nil
}

// IsGitHubShorthand: url is "owner/repo", not a URL, an scp-like
// git@host:path or a path that exists locally.
func IsGitHubShorthand(url string) bool {
	owner, repo, ok := strings.Cut(url, "/")
	if !ok || owner == "" || repo == "" || strings.ContainsAny(url, ": \\") || strings.Contains(repo, "/") ||
		strings.HasPrefix(owner, ".") || strings.HasPrefix(owner, "~") {
		return false
	}
	_, err := os.Stat(url)
	return err != nil
}

// CloneName is the folder git clone would pick for url: its last path
// element without ".git".
func CloneName(url string) string {
	url = strings.TrimRight(strings.TrimSpace(url), "/")
	if i := strings.LastIndexAny(url, "/:"); i >= 0 {
		url = url[i+1:]
	}
	return strings.TrimSuffix(url, ".git")
}

// RemoveWorktree deletes a linked worktree. git refuses when it has
// uncommitted changes or untracked files.
func RemoveWorktree(repoPath, wtPath string) error {
	out, err := exec.Command("git", "-C", repoPath, "worktree", "remove", wtPath).CombinedOutput()
	if err != nil {
		return &cmdError{strings.TrimSpace(string(out))}
	}
	return nil
}

type cmdError struct{ msg string }

func (e *cmdError) Error() string { return e.msg }
