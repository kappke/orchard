// Package testenv isolates tests that drive real tmux servers: tmux sockets,
// orchard state, config and HOME all live in temp dirs, and claude,
// notify-send and gh are stubs, so a test never touches the user's running
// orchard or pops desktop notifications.
package testenv

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"orchard/internal/tmux"
)

type Env struct {
	t    *testing.T
	Root string
	Bin  string
	Home string
}

// New isolates the environment for t. Skips the test when tmux is missing.
func New(t *testing.T) *Env {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	// Not t.TempDir(): tmux socket paths are limited to ~100 bytes and test
	// names make those long.
	root, err := os.MkdirTemp("", "orchard-test-")
	if err != nil {
		t.Fatal(err)
	}
	e := &Env{t: t, Root: root, Bin: filepath.Join(root, "bin"), Home: filepath.Join(root, "home")}
	// By socket path, never -L: t.Setenv restores TMUX_TMPDIR before this
	// runs, and -L would then kill the user's real servers.
	t.Cleanup(func() {
		for _, sock := range e.sockets() {
			_ = exec.Command("tmux", "-S", sock, "kill-server").Run()
		}
		_ = os.RemoveAll(root)
	})

	for _, d := range []string{e.Bin, e.Home, e.path("config/orchard"), e.path("tmux")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("TMUX_TMPDIR", e.path("tmux"))
	t.Setenv("XDG_RUNTIME_DIR", e.path("run"))
	t.Setenv("XDG_STATE_HOME", e.path("state"))
	t.Setenv("XDG_CONFIG_HOME", e.path("config"))
	t.Setenv("HOME", e.Home)
	// A fresh HOME would start zsh's first-run wizard and eat typed keys.
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("PATH", e.Bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	// Replaces the user's tmux config for inner servers. A login shell would
	// reset PATH from /etc/profile and lose the stubs.
	e.WriteFile("config/orchard/inner.tmux.conf", "set -g base-index 0\nset -g detach-on-destroy off\nset -g default-command \"exec /bin/sh\"\n")
	e.Stub("notify-send", `printf '%s\036' "$*" >> "`+e.path("notify.log")+`"`)
	e.Stub("claude", `printf '%s\036' "$*" >> "`+e.path("claude.log")+`"; exec cat`)
	e.Stub("gh", `echo '[]'`)
	return e
}

func (e *Env) path(rel string) string { return filepath.Join(e.Root, rel) }

// WriteFile writes a file under Root, creating its directory.
func (e *Env) WriteFile(rel, content string) string {
	e.t.Helper()
	p := e.path(rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		e.t.Fatal(err)
	}
	return p
}

// Stub puts an executable shell script named name first on PATH.
func (e *Env) Stub(name, script string) {
	e.t.Helper()
	if err := os.WriteFile(filepath.Join(e.Bin, name), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		e.t.Fatal(err)
	}
}

// Notifications are the notify-send calls so far, as "-a orchard title body".
func (e *Env) Notifications() []string { return e.records("notify.log") }

// ClaudeRuns are the arguments of each stub claude start.
func (e *Env) ClaudeRuns() []string { return e.records("claude.log") }

// records splits a stub's log. Arguments span lines, so the stubs end each
// call with ASCII RS.
func (e *Env) records(rel string) []string {
	const sep = "\036"
	data, _ := os.ReadFile(e.path(rel))
	calls := strings.Split(string(data), sep)
	return calls[:len(calls)-1]
}

// sockets are the paths of every tmux server started under this Env.
func (e *Env) sockets() []string {
	paths, _ := filepath.Glob(filepath.Join(e.path("tmux"), "tmux-*", "*"))
	return paths
}

// SocketPath is where the tmux server named socket listens.
func (e *Env) SocketPath(socket string) string {
	return filepath.Join(e.path("tmux"), "tmux-"+strconv.Itoa(os.Getuid()), socket)
}

// Session starts a detached session on socket running cmd (a shell when
// empty) and returns its first pane id.
func (e *Env) Session(socket, name, cmd string) string {
	e.t.Helper()
	srv := tmux.Server{Socket: socket}
	args := []string{"-f", e.path("config/orchard/inner.tmux.conf"), "new-session", "-d", "-x", "200", "-y", "50",
		"-s", name, "-c", e.Home, "-P", "-F", "#{pane_id}"}
	if cmd != "" {
		args = append(args, cmd)
	}
	id, err := srv.Output(args...)
	if err != nil {
		e.t.Fatalf("new-session %s: %v", name, err)
	}
	return strings.TrimSpace(id)
}

// Inside makes this process look like it runs in pane of socket, the way
// $TMUX and $TMUX_PANE do inside tmux.
func (e *Env) Inside(socket, pane string) {
	e.t.Setenv("TMUX", e.SocketPath(socket)+",1,0")
	e.t.Setenv("TMUX_PANE", pane)
}

// Capture is the visible text of pane.
func Capture(srv tmux.Server, pane string) string {
	out, _ := srv.Output("capture-pane", "-p", "-t", pane)
	return out
}

// WaitFor polls cond until it holds or the timeout passes.
func WaitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
