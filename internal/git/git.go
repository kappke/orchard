package git

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

type Worktree struct {
	Path     string
	Head     string
	Branch   string
	Main     bool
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
	return ParseWorktrees(string(out)), nil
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

// RepoNames gives each repo its basename, falling back to the path relative
// to root when two repos share a basename.
func RepoNames(root string, paths []string) map[string]string {
	count := map[string]int{}
	for _, p := range paths {
		count[filepath.Base(p)]++
	}
	names := map[string]string{}
	for _, p := range paths {
		name := filepath.Base(p)
		if count[name] > 1 {
			if rel, err := filepath.Rel(root, p); err == nil {
				name = rel
			}
		}
		names[p] = name
	}
	return names
}

func Scan(root string, prune []string) []Repo {
	paths := FindRepos(root, prune)
	names := RepoNames(root, paths)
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
// new one from HEAD.
func AddWorktree(repoPath, branch string) (string, error) {
	dir := WorktreeDir(repoPath, branch)
	if err := exec.Command("git", "-C", repoPath, "worktree", "add", dir, branch).Run(); err == nil {
		return dir, nil
	}
	out, err := exec.Command("git", "-C", repoPath, "worktree", "add", "-b", branch, dir).CombinedOutput()
	if err != nil {
		return "", &cmdError{strings.TrimSpace(string(out))}
	}
	return dir, nil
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
