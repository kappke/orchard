package ui

import (
	"reflect"
	"testing"

	"orchard/internal/git"
)

func TestBuildTree(t *testing.T) {
	repos := []git.Repo{
		{Path: "/p/zeta"},
		{Path: "/p/work/auth-api"},
		{Path: "/p/work/infra"},
		{Path: "/p/alpha"},
		{Path: "/p/work/archive/old"},
		{Path: "/p/Beta"},
	}
	top := buildTree("/p", repos, []int{0, 1, 2, 3, 4, 5})

	if len(top.dirs) != 1 || top.dirs[0].path != "work" {
		t.Fatalf("top dirs = %+v", top.dirs)
	}
	if want := []int{3, 5, 0}; !reflect.DeepEqual(top.repos, want) {
		t.Errorf("top repos = %v, want %v (alpha, Beta, zeta)", top.repos, want)
	}
	work := top.dirs[0]
	if len(work.dirs) != 1 || work.dirs[0].path != "work/archive" || work.dirs[0].name() != "archive" {
		t.Fatalf("work dirs = %+v", work.dirs)
	}
	if want := []int{1, 2}; !reflect.DeepEqual(work.repos, want) {
		t.Errorf("work repos = %v", work.repos)
	}
	if !reflect.DeepEqual(work.dirs[0].repos, []int{4}) {
		t.Errorf("archive repos = %v", work.dirs[0].repos)
	}
}

func TestInDir(t *testing.T) {
	if !inDir("/p", "work", "/p/work/archive/old") || !inDir("/p", "work", "/p/work/api") {
		t.Error("nested repo not in dir")
	}
	if inDir("/p", "work", "/p/workshop/x") || inDir("/p", "work", "/p/api") {
		t.Error("sibling counted as inside dir")
	}
}
