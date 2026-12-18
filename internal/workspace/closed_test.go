package workspace

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"orchard/internal/config"
	"orchard/internal/inbox"
	"orchard/internal/status"
	"orchard/internal/testenv"
	"orchard/internal/tmux"
)

func closedNames(socket string) string {
	var trees []string
	for _, t := range Closed(socket) {
		var names []string
		for _, s := range t.Sessions {
			names = append(names, s.Name)
		}
		trees = append(trees, strings.Join(names, "+"))
	}
	return strings.Join(trees, " ")
}

func TestClosedTrees(t *testing.T) {
	e := testenv.New(t)
	srv := tmux.Server{Socket: "work"}
	cfg := &config.Config{Windows: []config.Window{{Name: "term"}}}
	open := func(names ...string) {
		t.Helper()
		for _, name := range names {
			if err := create(srv, name, e.Home, config.Account{Dir: "~/.claude"}, cfg.Windows); err != nil {
				t.Fatal(err)
			}
		}
	}
	snapshot := func() {
		t.Helper()
		if err := SaveSnapshot(srv); err != nil {
			t.Fatal(err)
		}
	}
	open(HomeSession, "api", "api/kid", "other")
	_ = inbox.SaveMeta(status.Key("work", "api/kid"), inbox.Meta{Parent: status.Key("work", "api")})
	_ = status.Save(status.Key("work", "api/kid"), status.State{State: status.Idle, Claude: "c-kid"})
	snapshot()
	snapshot() // the first one only learns the server

	// A tree closed at once is one entry, root first.
	_ = srv.Kill("api/kid")
	_ = srv.Kill("api")
	snapshot()
	if got := closedNames("work"); got != "api+api/kid" {
		t.Fatalf("closed = %q", got)
	}
	// Put to sleep isn't closed.
	if err := Sleep(srv, "other"); err != nil {
		t.Fatal(err)
	}
	snapshot()
	if got := closedNames("work"); got != "api+api/kid" {
		t.Fatalf("closed after a sleep = %q", got)
	}

	opened, err := Reopen(cfg, srv, "api")
	if err != nil || strings.Join(opened, " ") != "api api/kid" {
		t.Fatalf("reopen = %v, %v", opened, err)
	}
	if m, _ := inbox.LoadMeta(status.Key("work", "api/kid")); m.Parent != "work/api" {
		t.Errorf("kid's parent = %q", m.Parent)
	}
	if got := closedNames("work"); got != "" {
		t.Errorf("still listed after reopening: %q", got)
	}
	testenv.WaitFor(t, 5*time.Second, "Claude to resume", func() bool { return len(e.ClaudeRuns()) == 1 })

	// Sessions a new server doesn't have died with the old one: not closed.
	st := loadClosed("work")
	st.Server = "another"
	_ = saveClosed("work", st)
	_ = srv.Kill("api/kid")
	snapshot()
	if got := closedNames("work"); got != "" {
		t.Errorf("closed across servers: %q", got)
	}

	// Only the newest ClosedKeep trees stay.
	for i := 0; i < ClosedKeep+2; i++ {
		name := fmt.Sprintf("s%d", i)
		open(name)
		snapshot()
		_ = srv.Kill(name)
		snapshot()
	}
	trees := Closed("work")
	if len(trees) != ClosedKeep || trees[0].Root().Name != fmt.Sprintf("s%d", ClosedKeep+1) {
		t.Errorf("kept %d, newest %s", len(trees), trees[0].Root().Name)
	}
}
