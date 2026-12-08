package config

import (
	"reflect"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

func TestGlobMatch(t *testing.T) {
	cases := []struct {
		pattern, path string
		want          bool
	}{
		{"/h/projects/work/**", "/h/projects/work/api", true},
		{"/h/projects/work/**", "/h/projects/work/a/b", true},
		{"/h/projects/work/**", "/h/projects/work", true},
		{"/h/projects/work/**", "/h/projects/workshop", false},
		{"/h/projects/*/api", "/h/projects/x/api", true},
		{"/h/projects/*/api", "/h/projects/x/y/api", false},
		{"/h/**/api", "/h/a/b/api", true},
		{"/h/p/a?i", "/h/p/api", true},
		{"/h/p.x/*", "/h/pyx/a", false},
	}
	for _, c := range cases {
		if got := GlobMatch(c.pattern, c.path); got != c.want {
			t.Errorf("GlobMatch(%q, %q) = %v", c.pattern, c.path, got)
		}
	}
}

func TestAccountFor(t *testing.T) {
	c := &Config{
		DefaultAccount: "me",
		Accounts: map[string]Account{
			"me":   {Dir: "/h/.claude"},
			"work": {Dir: "/h/.claude-work", Repos: []string{"/h/projects/work/**"}},
		},
	}
	if name, a := c.AccountFor("/h/projects/work/api"); name != "work" || a.Dir != "/h/.claude-work" {
		t.Errorf("work repo -> %s %s", name, a.Dir)
	}
	if name, _ := c.AccountFor("/h/projects/orchard"); name != "me" {
		t.Errorf("personal repo -> %s", name)
	}
}

func TestParseProjects(t *testing.T) {
	t.Setenv("HOME", "/h")
	got := ParseProjects(strings.NewReader("# comment\n~/projects/api\n\n  /abs/web/  \n"))
	if len(got) != 2 || !got["/h/projects/api"] || !got["/abs/web"] {
		t.Fatalf("got %v", got)
	}
}

func TestSetupsFor(t *testing.T) {
	c := &Config{Setup: []Setup{
		{Repos: []string{"/p/work/**"}, Run: "a"},
		{Repos: []string{"/p/other", "/p/work/api"}, Run: "b"},
	}}
	var runs []string
	for _, s := range c.SetupsFor("/p/work/api") {
		runs = append(runs, s.Run)
	}
	if strings.Join(runs, ",") != "a,b" {
		t.Fatalf("got %v, want a,b", runs)
	}
	if got := c.SetupsFor("/p/home"); len(got) != 0 {
		t.Fatalf("unexpected match: %v", got)
	}
}

func TestRoots(t *testing.T) {
	for _, c := range []struct {
		src  string
		want []string
	}{
		{`root = "/a"`, []string{"/a"}},
		{`root = ["/a", "/b"]`, []string{"/a", "/b"}},
	} {
		var cfg Config
		if _, err := toml.Decode(c.src, &cfg); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual([]string(cfg.Roots), c.want) {
			t.Errorf("%s: got %v", c.src, cfg.Roots)
		}
	}
	var cfg Config
	if _, err := toml.Decode(`root = 1`, &cfg); err == nil {
		t.Error("root = 1: want error")
	}
}

func TestAccountIsDefaultDir(t *testing.T) {
	t.Setenv("HOME", "/home/u")
	for dir, want := range map[string]bool{
		"~/.claude":       true,
		"~/.claude/":      true,
		"/home/u/.claude": true,
		"$HOME/.claude":   true,
		"~/.claude-work":  false,
		"/other/.claude":  false,
	} {
		if got := (Account{Dir: dir}).IsDefaultDir(); got != want {
			t.Errorf("%s: got %v", dir, got)
		}
	}
}

func TestAppendRoutine(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", "/h")
	if err := AppendRoutine(Routine{Name: "deps", Schedule: "0 9 * * mon", Repo: "web", Brief: "say \"hi\"\nand bye"}); err != nil {
		t.Fatal(err)
	}
	if err := AppendRoutine(Routine{Name: "inbox", Schedule: "@daily", Dir: "~/notes", Brief: "read"}); err != nil {
		t.Fatal(err)
	}
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Routines) != 2 || c.Routines[0].Brief != "say \"hi\"\nand bye" || c.Routines[1].Dir != "/h/notes" {
		t.Fatalf("routines: %+v", c.Routines)
	}
	// Seeded from the example: one account, in ~/.claude.
	if len(c.Accounts) != 1 || c.DefaultAccount != "me" || c.Accounts["me"].Dir != "/h/.claude" {
		t.Fatalf("accounts: %v, default %q", c.Accounts, c.DefaultAccount)
	}
}

func TestLoadWithoutFile(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", "/h")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Accounts) != 1 || c.DefaultAccount != "me" || c.Accounts["me"].Dir != "/h/.claude" {
		t.Errorf("accounts: %v, default %q", c.Accounts, c.DefaultAccount)
	}
	if len(c.Roots) != 1 || c.Roots[0] != "/h/projects" {
		t.Errorf("roots: %v", c.Roots)
	}
}
