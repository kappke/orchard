package workspace

import (
	"slices"
	"strings"
	"testing"
	"time"

	"orchard/internal/config"
	"orchard/internal/inbox"
	"orchard/internal/status"
	"orchard/internal/testenv"
	"orchard/internal/tmux"
)

func sleepingNames(socket string) string {
	var names []string
	for _, s := range Sleeping(socket) {
		names = append(names, s.Name)
	}
	return strings.Join(names, " ")
}

func TestSleepWake(t *testing.T) {
	e := testenv.New(t)
	srv := tmux.Server{Socket: "work"}
	cfg := &config.Config{Windows: []config.Window{{Name: "ai", Cmd: "claude"}, {Name: "term"}}}
	for _, name := range []string{"api", "child", "other"} {
		if err := create(srv, name, e.Home, config.Account{Dir: "~/.claude"}, []config.Window{{Name: "term"}}); err != nil {
			t.Fatal(err)
		}
	}
	_ = status.Save(status.Key("work", "child"), status.State{State: status.Idle, Claude: "c-child"})
	_ = inbox.SaveMeta(status.Key("work", "child"), inbox.Meta{Parent: status.Key("work", "api"), Branch: "feat"})
	if err := SaveSnapshot(srv); err != nil {
		t.Fatal(err)
	}

	if err := Sleep(srv, "api", "child"); err != nil {
		t.Fatal(err)
	}
	if running := srv.Sessions(); running["api"] || running["child"] || !running["other"] {
		t.Fatalf("running after sleep = %v", running)
	}
	if got := sleepingNames("work"); got != "api child" {
		t.Fatalf("sleeping = %q", got)
	}
	// Sleeping isn't losing sessions: no snapshot backup.
	if err := SaveSnapshot(srv); err != nil {
		t.Fatal(err)
	}
	if b := LoadSnapshot("work", 1); len(b) != 0 {
		t.Errorf("sleep rotated a snapshot backup: %v", b)
	}

	// Waking the child wakes its tree, root first.
	woke, err := Wake(cfg, srv, "child")
	if err != nil || strings.Join(woke, " ") != "api child" {
		t.Fatalf("wake = %v, %v", woke, err)
	}
	testenv.WaitFor(t, 5*time.Second, "Claude to resume", func() bool { return len(e.ClaudeRuns()) == 1 })
	if got := e.ClaudeRuns()[0]; !strings.Contains(got, "--resume c-child") {
		t.Errorf("claude run = %q", got)
	}
	if m, _ := inbox.LoadMeta(status.Key("work", "child")); m.Parent != "work/api" || m.Branch != "feat" {
		t.Errorf("child meta = %+v", m)
	}
	if got := sleepingNames("work"); got != "" {
		t.Errorf("still sleeping: %q", got)
	}

	// Opening a sleeping session wakes it rather than starting fresh.
	if err := Sleep(srv, "other"); err != nil {
		t.Fatal(err)
	}
	if created, err := EnsureAt(cfg, srv, "other", e.Home, e.Home, ""); err != nil || created {
		t.Fatalf("EnsureAt = %v, %v", created, err)
	}
	if !srv.Sessions()["other"] || sleepingNames("work") != "" {
		t.Error("EnsureAt didn't wake other")
	}

	// Never leave the server without sessions: it would exit.
	if err := Sleep(srv, "api", "child", "other"); err != nil {
		t.Fatal(err)
	}
	if running := srv.Sessions(); !running[HomeSession] || len(running) != 1 {
		t.Errorf("running after sleeping all = %v", running)
	}
	// An agent's chat put to sleep stays closed until opened.
	agents := &config.Config{Agents: []config.Agent{{Name: "reviewer", Prompt: "Review.", Dir: e.Home}}}
	if err := EnsureAgents(agents, srv); err != nil {
		t.Fatal(err)
	}
	if err := Sleep(srv, AgentSession("reviewer")); err != nil {
		t.Fatal(err)
	}
	if err := EnsureAgents(agents, srv); err != nil || srv.Sessions()[AgentSession("reviewer")] {
		t.Fatalf("EnsureAgents reopened the sleeping chat (err %v)", err)
	}
	if _, err := EnsureAgent(agents, srv, agents.Agents[0]); err != nil || !srv.Sessions()[AgentSession("reviewer")] {
		t.Fatalf("opening the agent didn't wake it (err %v)", err)
	}
	if err := ForgetSleeping("work", "other"); err != nil || sleepingNames("work") != "api child" {
		t.Errorf("forget: %v, sleeping %q", err, sleepingNames("work"))
	}
}

func TestSleepIdle(t *testing.T) {
	e := testenv.New(t)
	srv := tmux.Server{Socket: "work"}
	cfg := &config.Config{SleepAfter: "1h", Agents: []config.Agent{{Name: "reviewer"}}, Windows: []config.Window{{Name: "code", Cmd: "sleep 600"}}}
	for _, name := range []string{HomeSession, "busy", "busy/kid", "quiet", "quiet/kid", "agent/reviewer", "agent/reviewer/quiet", "nightly", "mail", "server", "server/kid", "bg"} {
		if err := create(srv, name, e.Home, config.Account{Dir: "~/.claude"}, []config.Window{{Name: "term"}}); err != nil {
			t.Fatal(err)
		}
	}
	// A window running its configured command (an editor) comes back on
	// wake, so it doesn't keep the session open.
	if err := create(srv, "editor", e.Home, config.Account{Dir: "~/.claude"}, cfg.Windows); err != nil {
		t.Fatal(err)
	}
	// A dev server in a terminal keeps its whole tree awake.
	if err := srv.Run("send-keys", "-t", "=server/kid:term", "sleep 600", "Enter"); err != nil {
		t.Fatal(err)
	}
	panes, _ := srv.SessionPanes("server/kid")
	testenv.WaitFor(t, 5*time.Second, "the server process", func() bool { return tmux.ProcessParents()[panes[0].PID] })
	_ = status.Save(status.Key("work", "bg"), status.State{State: status.Idle, Background: true})
	parent := func(child, p string) {
		_ = inbox.SaveMeta(status.Key("work", child), inbox.Meta{Parent: status.Key("work", p)})
	}
	parent("busy/kid", "busy")
	parent("quiet/kid", "quiet")
	parent("agent/reviewer/quiet", "agent/reviewer")
	parent("server/kid", "server")
	_ = inbox.SaveMeta(status.Key("work", "nightly"), inbox.Meta{Routine: "nightly"})
	// Claude working in the child keeps the whole tree awake.
	_ = status.Save(status.Key("work", "busy/kid"), status.State{State: status.Working})
	if err := inbox.Put(status.Key("work", "mail"), inbox.Message{From: "someone", Text: "hi"}); err != nil {
		t.Fatal(err)
	}

	if slept, _ := SleepIdle(cfg, srv, time.Now()); len(slept) != 0 {
		t.Fatalf("slept fresh sessions: %v", slept)
	}
	slept, err := SleepIdle(cfg, srv, time.Now().Add(2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(slept)
	if got := strings.Join(slept, " "); got != "agent/reviewer/quiet editor quiet quiet/kid" {
		t.Fatalf("slept %q", got)
	}
	cfg.SleepAfter = "off"
	if slept, _ := SleepIdle(cfg, srv, time.Now().Add(2*time.Hour)); len(slept) != 0 {
		t.Errorf("slept with sleep_after off: %v", slept)
	}
}
