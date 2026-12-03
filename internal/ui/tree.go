package ui

import (
	"path/filepath"
	"sort"
	"strings"

	"orchard/internal/git"
)

// dirNode is a folder between the scan roots and the repos, used by the
// "all repos" view. path is a git.RelPath folder ("" for the top).
type dirNode struct {
	path  string
	dirs  []*dirNode
	repos []int // indexes into the repo slice
}

func (d *dirNode) name() string { return filepath.Base(d.path) }

// buildTree groups the repos at idx into their folders under roots.
func buildTree(roots []string, repos []git.Repo, idx []int) *dirNode {
	top := &dirNode{}
	nodes := map[string]*dirNode{"": top}
	var ensure func(p string) *dirNode
	ensure = func(p string) *dirNode {
		if n, ok := nodes[p]; ok {
			return n
		}
		n := &dirNode{path: p}
		parent := ensure(parentDir(p))
		parent.dirs = append(parent.dirs, n)
		nodes[p] = n
		return n
	}
	for _, i := range idx {
		n := ensure(relDir(roots, repos[i].Path))
		n.repos = append(n.repos, i)
	}
	for _, n := range nodes {
		sort.Slice(n.dirs, func(a, b int) bool {
			return strings.ToLower(n.dirs[a].name()) < strings.ToLower(n.dirs[b].name())
		})
		sort.SliceStable(n.repos, func(a, b int) bool {
			return strings.ToLower(filepath.Base(repos[n.repos[a]].Path)) <
				strings.ToLower(filepath.Base(repos[n.repos[b]].Path))
		})
	}
	return top
}

func parentDir(rel string) string {
	p := filepath.Dir(rel)
	if p == "." {
		return ""
	}
	return p
}

// relDir is the tree folder holding repoPath ("" at the top).
func relDir(roots []string, repoPath string) string {
	return parentDir(git.RelPath(roots, repoPath))
}

// inDir reports whether repoPath sits somewhere below the folder dir.
func inDir(roots []string, dir, repoPath string) bool {
	d := relDir(roots, repoPath)
	return d == dir || strings.HasPrefix(d, dir+"/")
}
