package ui

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"orchard/internal/config"
	"orchard/internal/git"
	"orchard/internal/routine"
	"orchard/internal/selfupdate"
	"orchard/internal/testenv"
	"orchard/internal/tmux"
	"orchard/internal/workspace"
)

func TestFuzzy(t *testing.T) {
	if _, _, ok := fuzzy("orc", "web  main"); ok {
		t.Error("orc should not match web  main")
	}
	_, pos, ok := fuzzy("or fix", "orchard  fix-login")
	if !ok || len(pos) != 5 || pos[0] != 0 || pos[2] != 9 {
		t.Errorf("or fix: ok=%v pos=%v", ok, pos)
	}
	tight, _, _ := fuzzy("api", "api  main")
	loose, _, _ := fuzzy("api", "a-pretty-impl  main")
	if tight <= loose {
		t.Errorf("consecutive match should score higher: %d <= %d", tight, loose)
	}
}

func TestPaletteKillsFirst(t *testing.T) {
	for _, c := range []struct {
		name    string
		parents map[string]string
		want    []string
	}{
		{"tree", map[string]string{"app/fix": "app"},
			[]string{"Kill session tree (app + 1 spawned)", "Kill current session (app/fix)", "Kill session…"}},
		{"no tree", nil,
			[]string{"Kill current session (app/fix)", "Kill session…"}},
	} {
		p := &Palette{
			cfg:      &config.Config{},
			sessions: map[string]bool{"app": true, "app/fix": true},
			parents:  c.parents,
			paths:    map[string]string{"app/fix": "/tmp"},
			current:  "app/fix",
		}
		for _, query := range []string{"", ">kill"} {
			p.query = query
			want := c.want
			if query == "" {
				want = append([]string{"Jump to session…"}, want...)
			}
			var got []string
			for _, it := range p.items()[:len(want)] {
				got = append(got, it.name)
			}
			if strings.Join(got, "|") != strings.Join(want, "|") {
				t.Errorf("%s, query %q: got %q, want %q", c.name, query, got, want)
			}
		}
	}
}

func TestPaletteJump(t *testing.T) {
	p := &Palette{
		cfg:      &config.Config{ChatDir: "/chats"},
		sessions: map[string]bool{"api": true, "notes": true},
		repos:    []git.Repo{{Name: "api", Path: "/src/api", Worktrees: []git.Worktree{{Path: "/src/api", Branch: "main", Main: true}}}},
	}
	if items := p.items(); items[0].name != "Jump to session…" {
		t.Fatalf("first command = %q", items[0].name)
	}
	p.key(tea.KeyMsg{Type: tea.KeyEnter})
	var names []string
	for _, it := range p.items() {
		names = append(names, it.name)
	}
	if !p.jump || !slices.Equal(names, []string{"api", "notes"}) {
		t.Fatalf("jump %v, items %q", p.jump, names)
	}
	p.query = "fix the login"
	if items := p.items(); items[0].name != "Ask Claude" {
		t.Errorf("sentence: first item %q", items[0].name)
	}
	p.key(tea.KeyMsg{Type: tea.KeyEsc})
	if p.jump || p.query != "" {
		t.Errorf("esc: jump %v, query %q", p.jump, p.query)
	}
}

func TestPaletteRoutineRuns(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.Local)
	p := &Palette{
		cfg:      &config.Config{Socket: "work", Routines: []config.Routine{{Name: "deps", Schedule: "@daily", Brief: "x"}}},
		sessions: map[string]bool{"routine/deps": true},
		executions: []routine.Execution{
			{Routine: "deps", Session: "routine/deps", Start: t0.Add(2 * time.Hour)},
			{Routine: "deps", Session: "routine/deps", Start: t0.Add(time.Hour)},
			{Routine: "deps", Session: "routine/deps", Start: t0, End: t0.Add(time.Minute), Log: "/l"},
			{Routine: "inbox", Start: t0, Error: "boom"},
		},
	}
	p.query = "routine"
	var names []string
	for _, it := range p.items() {
		names = append(names, it.name)
	}
	for _, want := range []string{"New routine…", "Routines", "Run routine…", "Routine runs"} {
		if !slices.Contains(names, want) {
			t.Errorf("missing %q in %q", want, names)
		}
	}

	var hints []string
	for _, it := range p.executionItems("") {
		hints = append(hints, it.hint)
	}
	want := []string{"running in routine/deps", "ended, no output saved", "done 09:01 · open output", "failed: boom"}
	if strings.Join(hints, "|") != strings.Join(want, "|") {
		t.Errorf("hints %q, want %q", hints, want)
	}
	if got := len(p.executionItems("deps")); got != 3 {
		t.Errorf("deps runs: %d", got)
	}
}

func TestPaletteChatInRepo(t *testing.T) {
	p := &Palette{
		cfg:      &config.Config{},
		sessions: map[string]bool{},
		repos:    []git.Repo{{Name: "api", Path: "/src/api"}, {Name: "web", Path: "/src/web"}},
	}
	p.query = "chat in repo"
	items := p.items()
	if len(items) == 0 || items[0].name != "New chat in repo…" {
		t.Fatalf("items = %v", items)
	}
	items[0].act()
	names := func() []string {
		var out []string
		for _, it := range p.items() {
			out = append(out, it.name)
		}
		return out
	}
	if got := names(); !slices.Equal(got, []string{"api", "web"}) || p.query != "" {
		t.Errorf("repos = %q, query %q", got, p.query)
	}
	p.query = "we"
	if got := names(); !slices.Equal(got, []string{"web"}) {
		t.Errorf("filtered = %q", got)
	}
	p.query = "/tmp"
	if got := names(); len(got) == 0 || got[0] != "Folder /tmp" {
		t.Fatalf("typed path = %q", got)
	}
	p.items()[0].act()
	if p.sub != nil || p.ask != "message" || p.chatDir != "/tmp" {
		t.Errorf("after folder: sub=%v ask=%q chatDir=%q", p.sub, p.ask, p.chatDir)
	}
}

func TestConfirmDefault(t *testing.T) {
	enter, y, n := tea.KeyMsg{Type: tea.KeyEnter}, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")}, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")}
	for _, c := range []struct {
		yes         bool
		enter, y, n bool
		hint        string
	}{
		{false, false, true, false, " y/N"},
		{true, true, true, false, " Y/n"},
	} {
		cfg := &config.Config{ConfirmYes: c.yes}
		if confirmed(cfg, enter) != c.enter || confirmed(cfg, y) != c.y || confirmed(cfg, n) != c.n || confirmHint(cfg) != c.hint {
			t.Errorf("confirm_default_yes = %v: enter %v, y %v, n %v, hint %q", c.yes, confirmed(cfg, enter), confirmed(cfg, y), confirmed(cfg, n), confirmHint(cfg))
		}
	}
}

func TestPaletteNewProject(t *testing.T) {
	p := &Palette{
		cfg:      &config.Config{Roots: config.Roots{"/src", "/work"}},
		sessions: map[string]bool{},
	}
	p.query = "new project"
	items := p.items()
	if len(items) == 0 || items[0].name != "New project…" {
		t.Fatalf("items = %v", items)
	}
	items[0].act()
	if p.subLabel != "root" || len(p.sub) != 2 {
		t.Fatalf("sub %q %v", p.subLabel, p.sub)
	}
	p.sub[1].act()
	if p.subLabel != "new project in /work" || len(p.sub) != 2 {
		t.Fatalf("sub %q %v", p.subLabel, p.sub)
	}
	p.sub[1].act()
	if p.onInput == nil || p.ask != "clone URL into /work" {
		t.Fatalf("ask %q", p.ask)
	}
	p.onInput("git@github.com:me/api.git")
	if p.ask != "folder in /work" || p.input != "api" {
		t.Fatalf("ask %q input %q", p.ask, p.input)
	}
	if cmd := p.newProject("/work", "../escape", ""); cmd != nil || !strings.HasPrefix(p.msg, "error:") {
		t.Errorf("escaping name: msg %q", p.msg)
	}
}

func TestPaletteChangelog(t *testing.T) {
	p := &Palette{cfg: &config.Config{}, sessions: map[string]bool{}, subOnly: true}
	now := time.Now()
	p.showChangelog([]selfupdate.Commit{
		{Hash: "cfe89ca", Subject: "New project", Time: now},
		{Hash: "4a1b2c3", Subject: "Ports", Time: now},
		{Hash: "328722e", Subject: "Reap", Time: now.AddDate(0, 0, -1)},
	})
	items := p.items()
	if p.subLabel != "orchard: 3 new commits" || len(items) != 3 || items[0].name != "New project" || !strings.HasPrefix(items[0].hint, "cfe89ca") {
		t.Fatalf("label %q items %+v", p.subLabel, items)
	}
	if items[0].section != "Today" || items[1].section != "" || items[2].section != "Yesterday" {
		t.Errorf("day headers: %q %q %q", items[0].section, items[1].section, items[2].section)
	}
	p.key(tea.KeyMsg{Type: tea.KeyEnter})
	if p.subLabel != "New project" || p.subBack == nil {
		t.Fatalf("enter didn't open the commit: label %q", p.subLabel)
	}
	if cmd := p.key(tea.KeyMsg{Type: tea.KeyEsc}); cmd != nil || p.subLabel != "orchard: 3 new commits" {
		t.Fatalf("esc on a commit didn't go back to the list: label %q", p.subLabel)
	}
	if cmd := p.key(tea.KeyMsg{Type: tea.KeyEsc}); cmd == nil {
		t.Error("esc on the changelog popup didn't close it")
	}
}

func TestPaletteReopenClosed(t *testing.T) {
	p := &Palette{cfg: &config.Config{}, sessions: map[string]bool{}}
	p.query = "reopen"
	for _, it := range p.items() {
		if it.name == "Reopen closed session…" {
			t.Fatal("offered with nothing closed")
		}
	}
	p.closed = []workspace.ClosedTree{
		{Sessions: []workspace.SavedSession{{Name: "api", Dir: "/src/api"}, {Name: "api/kid", Dir: "/src/api"}}},
		{Sessions: []workspace.SavedSession{{Name: "chat", Dir: "/chats"}}},
	}
	items := p.items()
	if len(items) == 0 || items[0].name != "Reopen closed session…" {
		t.Fatalf("items = %v", items)
	}
	items[0].act()
	p.query = ""
	var got []string
	for _, it := range p.items() {
		got = append(got, it.name)
	}
	if !slices.Equal(got, []string{"api +1", "chat"}) {
		t.Errorf("closed list = %q", got)
	}
}

func TestPaletteDeleteWorktree(t *testing.T) {
	e := testenv.New(t)
	srv := tmux.Server{Socket: "work"}
	repoDir := filepath.Join(e.Home, "api")
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repoDir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	run("init", "-q", "-b", "main")
	run("commit", "-q", "--allow-empty", "-m", "init")
	fixDir := filepath.Join(e.Home, "api-fix")
	run("worktree", "add", "-q", "-b", "fix", fixDir)
	repo := git.Repo{Name: "api", Path: repoDir, Worktrees: []git.Worktree{
		{Path: repoDir, Branch: "main", Main: true},
		{Path: fixDir, Branch: "fix"},
	}}
	fix := tmux.SessionName("api", repo.Worktrees[1])
	for name, dir := range map[string]string{"home": e.Home, fix: fixDir, "kid": fixDir} {
		if err := srv.NewSession("-d", "-s", name, "-c", dir); err != nil {
			t.Fatal(err)
		}
	}
	p := &Palette{
		cfg: &config.Config{Socket: "work"}, srv: srv, repos: []git.Repo{repo},
		sessions: map[string]bool{"home": true, fix: true, "kid": true},
		paths:    map[string]string{"home": e.Home, fix: fixDir, "kid": fixDir},
		parents:  map[string]string{"kid": fix},
		current:  fix,
	}
	p.query = "delete"
	var got []string
	var del paletteItem
	for _, it := range p.items() {
		got = append(got, it.name)
		if strings.HasPrefix(it.name, "Delete current worktree") {
			del = it
		}
	}
	if !slices.Contains(got, "Delete current worktree ("+fix+")") || !slices.Contains(got, "Delete worktree…") {
		t.Fatalf("commands = %q", got)
	}
	del.act()
	if want := "delete worktree api fix and kill kid, " + fix + "?"; p.prompt != want {
		t.Fatalf("prompt = %q, want %q", p.prompt, want)
	}
	msg := deleteWorktree(srv, repo, repo.Worktrees[1], []string{"kid", fix})().(doneMsg)
	if msg.err != nil {
		t.Fatal(msg.err)
	}
	if _, err := os.Stat(fixDir); !os.IsNotExist(err) {
		t.Errorf("worktree still there: %v", err)
	}
	if running := srv.Sessions(); running[fix] || running["kid"] || !running["home"] {
		t.Errorf("sessions after delete = %v", running)
	}

	// A dirty worktree is refused, and its session keeps running.
	run("worktree", "add", "-q", "-b", "wip", fixDir)
	if err := os.WriteFile(filepath.Join(fixDir, "wip.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := srv.NewSession("-d", "-s", fix, "-c", fixDir); err != nil {
		t.Fatal(err)
	}
	if msg := deleteWorktree(srv, repo, repo.Worktrees[1], []string{fix})().(doneMsg); msg.err == nil {
		t.Error("dirty worktree deleted")
	}
	if !srv.Sessions()[fix] {
		t.Error("session killed though the worktree stayed")
	}
}
