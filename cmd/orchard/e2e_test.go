package main

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"orchard/internal/testenv"
	"orchard/internal/tmux"
)

// TestEndToEnd runs the real binary inside a "driver" tmux server standing
// in for the terminal, on isolated sockets, and drives it with send-keys.
func TestEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the binary")
	}
	// Before testenv moves HOME, which holds the Go build cache.
	bin := filepath.Join(t.TempDir(), "orchard")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}

	e := testenv.New(t)
	e.WriteFile("config/orchard/config.toml", `
root = "~/projects"
windows = [{ name = "ai", cmd = "claude" }, { name = "term" }]
[accounts.me]
dir = "~/.claude"
`)
	repo := filepath.Join(e.Home, "projects", "api")
	if out, err := exec.Command("git", "init", "-q", "-b", "main", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}

	driver := tmux.Server{Socket: "driver"}
	term := e.Session("driver", "term", "env -u TMUX -u TMUX_PANE "+bin)
	outer := tmux.Server{Socket: tmux.OuterSocket}
	inner := tmux.Server{Socket: "work"}

	screen := func() string { return testenv.Capture(driver, term) }
	waitScreen := func(what string, want ...string) {
		t.Helper()
		defer func() {
			if t.Failed() {
				t.Logf("screen:\n%s", screen())
			}
		}()
		testenv.WaitFor(t, 10*time.Second, what, func() bool {
			s := screen()
			for _, w := range want {
				if !strings.Contains(s, w) {
					return false
				}
			}
			return true
		})
	}
	keys := func(k ...string) {
		t.Helper()
		if err := driver.Run(append([]string{"send-keys", "-t", term}, k...)...); err != nil {
			t.Fatal(err)
		}
	}
	activeRole := func() string {
		out, _ := outer.Output("display-message", "-p", "-t", "orchard:0", "#{"+tmux.RoleOption+"}")
		return strings.TrimSpace(out)
	}

	waitScreen("the layout", "[1]─Sessions", "[2]─Repos", "[3]─Pull requests", "[4]─Ports", "api")
	if !inner.Sessions()["home"] {
		t.Fatalf("inner sessions = %v", inner.Sessions())
	}
	if r := activeRole(); r != "sidebar" {
		t.Fatalf("focus starts in %q", r)
	}

	// Enter on the repo opens its main worktree and starts Claude there.
	keys("2", "Enter")
	testenv.WaitFor(t, 10*time.Second, "session api", func() bool { return inner.Sessions()["api"] })
	testenv.WaitFor(t, 10*time.Second, "claude in api", func() bool { return len(e.ClaudeRuns()) == 1 })
	testenv.WaitFor(t, 5*time.Second, "focus on the work pane", func() bool { return activeRole() == "work" })

	// Tab walks [1] → [2] → work → [3] → [4] → [1].
	for _, want := range []string{"rightbar", "rightbar", "sidebar", "sidebar", "work"} {
		keys("Tab")
		testenv.WaitFor(t, 5*time.Second, "Tab to "+want, func() bool { return activeRole() == want })
	}

	keys("C-p")
	waitScreen("the palette", "esc close")
	keys("Escape")
	testenv.WaitFor(t, 5*time.Second, "the palette to close", func() bool { return !strings.Contains(screen(), "esc close") })

	// q quits the layout; project sessions keep running.
	keys("M-b")
	testenv.WaitFor(t, 5*time.Second, "Alt+B to the sidebar", func() bool { return activeRole() == "sidebar" })
	keys("q")
	testenv.WaitFor(t, 5*time.Second, "the outer server to stop", func() bool { return len(outer.Sessions()) == 0 })
	if !inner.Sessions()["api"] {
		t.Fatal("quitting killed the project session")
	}
}
