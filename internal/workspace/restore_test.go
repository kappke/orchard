package workspace

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"orchard/internal/config"
	"orchard/internal/inbox"
	"orchard/internal/status"
	"orchard/internal/testenv"
	"orchard/internal/tmux"
)

func TestSnapshotRestore(t *testing.T) {
	e := testenv.New(t)
	srv := tmux.Server{Socket: "work"}
	workDir := filepath.Join(e.Home, ".claude-work")
	cfg := &config.Config{
		Windows:        []config.Window{{Name: "ai", Cmd: "claude"}, {Name: "term"}},
		Agents:         []config.Agent{{Name: "reviewer", Prompt: "You review code."}},
		DefaultAccount: "me",
		Accounts: map[string]config.Account{
			"me":   {Dir: filepath.Join(e.Home, ".claude")},
			"work": {Dir: workDir, Repos: []string{filepath.Join(e.Home, "work", "**")}},
		},
	}
	api := filepath.Join(e.Home, "api")
	gone := filepath.Join(e.Home, "gone")
	kiosk := filepath.Join(e.Home, "work", "kiosk")
	// kiosk recorded no config dir (as after a restore into the wrong
	// account): the config picks the account by folder.
	for _, d := range []string{api, gone, kiosk} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, dir := range map[string]string{"api": api, "child": api, "kiosk": kiosk, "shell": e.Home, "gone": gone, "nightly": e.Home} {
		if err := create(srv, name, dir, config.Account{Dir: "~/.claude"}, []config.Window{{Name: "term"}}); err != nil {
			t.Fatal(err)
		}
	}
	_ = status.Save(status.Key("work", "api"), status.State{State: status.Idle, Claude: "c-api"})
	_ = status.Save(status.Key("work", "child"), status.State{State: status.Idle, Claude: "c-child", Config: "/cfg/work"})
	_ = status.Save(status.Key("work", "kiosk"), status.State{State: status.Idle, Claude: "c-kiosk"})
	_ = inbox.SaveMeta(status.Key("work", "kiosk"), inbox.Meta{Model: "haiku"})
	_ = inbox.SaveMeta(status.Key("work", "child"), inbox.Meta{Parent: status.Key("work", "api"), Branch: "feat", Agent: "reviewer"})
	_ = inbox.SaveMeta(status.Key("work", "nightly"), inbox.Meta{Routine: "nightly"})
	if err := SaveSnapshot(srv); err != nil {
		t.Fatal(err)
	}

	// The server dies (and a reboot clears the runtime dir); the snapshot
	// must outlive both.
	_ = exec.Command("tmux", "-S", e.SocketPath("work"), "kill-server").Run()
	testenv.WaitFor(t, 5*time.Second, "the server to stop", func() bool { return len(srv.Sessions()) == 0 })
	if err := SaveSnapshot(srv); err != nil {
		t.Fatal(err)
	}
	_ = os.RemoveAll(status.Dir())
	_ = os.RemoveAll(gone)

	restored, err := Restore(cfg, srv, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(restored, " "); got != "api child kiosk shell" {
		t.Fatalf("restored %q", got)
	}
	testenv.WaitFor(t, 5*time.Second, "the Claudes to resume", func() bool { return len(e.ClaudeRuns()) == 3 })
	if got := strings.Join(e.ClaudeRuns(), " | "); !strings.Contains(got, "--resume c-api") || !strings.Contains(got, "--resume c-child --append-system-prompt You review code.") || !strings.Contains(got, "--resume c-kiosk --model haiku") {
		t.Fatalf("claude runs = %q", got)
	}
	env, _ := srv.Output("show-environment", "-t", "=child", "CLAUDE_CONFIG_DIR")
	if env != "CLAUDE_CONFIG_DIR=/cfg/work" {
		t.Errorf("child env = %q", env)
	}
	if env, _ := srv.Output("show-environment", "-t", "=kiosk", "CLAUDE_CONFIG_DIR"); env != "CLAUDE_CONFIG_DIR="+workDir {
		t.Errorf("kiosk env = %q", env)
	}
	if _, err := srv.Output("show-environment", "-t", "=api", "CLAUDE_CONFIG_DIR"); err == nil {
		t.Error("api got CLAUDE_CONFIG_DIR for the default account")
	}
	if m, _ := inbox.LoadMeta(status.Key("work", "child")); m.Parent != "work/api" || m.Branch != "feat" || m.Agent != "reviewer" {
		t.Errorf("child meta = %+v", m)
	}
	if again, _ := Restore(cfg, srv, 0); len(again) != 0 {
		t.Errorf("second restore created %v", again)
	}
}

func TestSnapshotBackups(t *testing.T) {
	e := testenv.New(t)
	srv := tmux.Server{Socket: "work"}
	names := func(n int) string {
		var got []string
		for _, s := range LoadSnapshot("work", n) {
			if s.Name != "home" {
				got = append(got, s.Name)
			}
		}
		return strings.Join(got, " ")
	}
	save := func() {
		t.Helper()
		if err := SaveSnapshot(srv); err != nil {
			t.Fatal(err)
		}
	}
	open := func(name string) {
		t.Helper()
		if err := create(srv, name, e.Home, config.Account{Dir: "~/.claude"}, []config.Window{{Name: "term"}}); err != nil {
			t.Fatal(err)
		}
	}

	// home stays open: the server exits with its last session.
	open("home")
	open("a")
	open("b")
	save()
	// New sessions and changed conversations overwrite without a backup.
	open("c")
	_ = status.Save(status.Key("work", "a"), status.State{State: status.Idle, Claude: "c-a"})
	save()
	if got := names(1); got != "" {
		t.Fatalf("backup after a session was added: %q", got)
	}
	// Losing sessions keeps the previous snapshot, up to SnapshotBackups.
	for _, gone := range []string{"c", "b", "a"} {
		_ = srv.Run("kill-session", "-t", "="+gone)
		if gone == "a" {
			open("fresh")
		}
		save()
	}
	if got := names(0) + " | " + names(1) + " | " + names(2) + " | " + names(3); got != "fresh | a | a b | a b c" {
		t.Fatalf("snapshots = %q", got)
	}
	_ = srv.Run("kill-session", "-t", "=fresh")
	open("again")
	save()
	if got := names(3); got != "a b" {
		t.Fatalf("oldest backup = %q, want the oldest dropped", got)
	}
	if snaps := Snapshots("work"); len(snaps) != SnapshotBackups+1 || snaps[3].N != 3 {
		t.Fatalf("Snapshots = %+v", snaps)
	}
	if restored, err := Restore(&config.Config{}, srv, 3); err != nil || strings.Join(restored, " ") != "a b" {
		t.Fatalf("restore from backup 3 = %v, %v", restored, err)
	}
}
