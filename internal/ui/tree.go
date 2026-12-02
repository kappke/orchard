package ui

import (
	"path/filepath"
	"sort"
	"strings"

	"orchard/internal/git"
)

// dirNode is a folder between the scan root and the repos, used by the
// "all repos" view. path is relative to the root ("" for the root itself).
type dirNode struct {
	path  string
	dirs  []*dirNode
	repos []int // indexes into the repo slice
}

func (d *dirNode) name() string { return filepath.Base(d.path) }

// buildTree groups the repos at idx into their folders under root.
func buildTree(root string, repos []git.Repo, idx []int) *dirNode {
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
		rel, err := filepath.Rel(root, repos[i].Path)
		if err != nil || strings.HasPrefix(rel, "..") {
			rel = filepath.Base(repos[i].Path)
		}
		n := ensure(parentDir(rel))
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

// relDir is the folder of repo relative to root ("" when directly under it).
func relDir(root, repoPath string) string {
	rel, err := filepath.Rel(root, repoPath)
	if err != nil || strings.HasPrefix(rel, "..") {
		return ""
	}
	return parentDir(rel)
}

// inDir reports whether repoPath sits somewhere below the folder dir.
func inDir(root, dir, repoPath string) bool {
	d := relDir(root, repoPath)
	return d == dir || strings.HasPrefix(d, dir+"/")
}
