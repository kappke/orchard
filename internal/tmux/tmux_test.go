package tmux

import (
	"testing"

	"orchard/internal/git"
)

func TestSanitizeName(t *testing.T) {
	cases := map[string]string{
		"api":           "api",
		"api/feat-auth": "api/feat-auth",
		"next.js":       "next_js",
		"a:b c\td":      "a_b_c_d",
		"café/ü":        "café/ü",
	}
	for in, want := range cases {
		if got := SanitizeName(in); got != want {
			t.Errorf("SanitizeName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSessionName(t *testing.T) {
	main := git.Worktree{Path: "/code/api", Branch: "develop", Main: true}
	linked := git.Worktree{Path: "/code/api.worktrees/feat-auth", Branch: "feat/auth"}
	if got := SessionName("api", main); got != "api" {
		t.Errorf("main = %q", got)
	}
	if got := SessionName("api", linked); got != "api/feat-auth" {
		t.Errorf("linked = %q", got)
	}
	if got := SessionName("my.app", git.Worktree{Path: "/x/v1.2", Branch: "v1.2"}); got != "my_app/v1_2" {
		t.Errorf("dotted = %q", got)
	}
}

func TestParseStatPPID(t *testing.T) {
	cases := map[string]int{
		"4242 (zsh) S 4100 4242 4242 34816":           4100,
		"4243 (my (weird) proc) R 4242 4243 4242 0":   4242,
		"4244 (.claude-wrapped) S 1 4244 4244 0 -1 4": 1,
		"garbage": 0,
	}
	for in, want := range cases {
		if got := ParseStatPPID(in); got != want {
			t.Errorf("ParseStatPPID(%q) = %d, want %d", in, got, want)
		}
	}
}
