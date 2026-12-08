// Package selfupdate pulls the clone orchard was built from and rebuilds the
// running binary, recording progress in a state file so the palette and the
// sidebar can show it while it runs detached.
package selfupdate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"orchard/internal/config"
	"orchard/internal/launch"
	"orchard/internal/workspace"
)

const (
	Running = "running"
	Done    = "done"
	Failed  = "failed"
)

type State struct {
	Phase string    `json:"phase"`
	PID   int       `json:"pid,omitempty"`
	Err   string    `json:"err,omitempty"`
	Ended time.Time `json:"ended,omitzero"`
}

func statePath() string { return filepath.Join(config.StateDir(), "update.json") }

// Load returns the last update's state; a running one whose process is gone
// counts as failed.
func Load() State {
	var s State
	data, err := os.ReadFile(statePath())
	if err != nil || json.Unmarshal(data, &s) != nil {
		return State{}
	}
	if s.Phase == Running && (s.PID <= 0 || syscall.Kill(s.PID, 0) != nil) {
		s.Phase, s.Err = Failed, "update stopped"
	}
	return s
}

func save(s State) {
	data, _ := json.Marshal(s)
	_ = os.MkdirAll(config.StateDir(), 0o755)
	tmp := statePath() + ".tmp"
	if os.WriteFile(tmp, data, 0o644) == nil {
		_ = os.Rename(tmp, statePath())
	}
}

// Start runs `orchard update` detached, unless one is already running. The
// state is written before returning, so a Load right after sees it running.
func Start() error {
	if Load().Phase == Running {
		return nil
	}
	pid := workspace.Detach("update")
	if pid == 0 {
		return errors.New("couldn't start orchard update")
	}
	save(State{Phase: Running, PID: pid})
	return nil
}

// Run pulls and rebuilds, writing git's and go's output to w. dir is the
// clone; empty means the one this binary was built from.
func Run(dir string, w io.Writer) error {
	save(State{Phase: Running, PID: os.Getpid()})
	out, err := run(dir, w)
	s := State{Phase: Done, Ended: time.Now()}
	if err != nil {
		s.Phase, s.Err = Failed, err.Error()
	} else {
		fmt.Fprintln(w, "orchard: built", out)
	}
	save(s)
	if err == nil {
		// After saving: the restarted bars read the outcome on start.
		if rerr := launch.Reload(out); rerr != nil {
			fmt.Fprintln(w, "orchard: restarting the sidebar:", rerr)
		}
	}
	return err
}

func run(dir string, w io.Writer) (string, error) {
	if dir == "" {
		// This file's compile-time path, which a -trimpath build doesn't keep.
		if _, file, _, ok := runtime.Caller(0); ok && filepath.IsAbs(file) {
			dir = filepath.Dir(filepath.Dir(filepath.Dir(file)))
		}
	}
	if dir == "" {
		return "", errors.New("can't tell where orchard was cloned: run `orchard update <clone dir>`")
	}
	if _, err := os.Stat(filepath.Join(dir, "cmd", "orchard")); err != nil {
		return "", fmt.Errorf("%s is not an orchard clone: run `orchard update <clone dir>`", dir)
	}
	out, err := target()
	if err != nil {
		return "", err
	}
	if err := runIn(dir, w, pullTimeout, "git", "pull", "--ff-only"); err != nil {
		return "", err
	}
	return out, runIn(dir, w, 0, "go", "build", "-o", out, "./cmd/orchard")
}

// target is the running binary, so the build replaces it wherever it is
// installed; a `go run` binary is deleted on exit, so that one gets
// ~/.local/bin/orchard.
func target() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return "", err
	}
	if !IsGoRun(exe) {
		return exe, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "bin", "orchard"), nil
}

// IsGoRun reports whether exe is a `go run` build, which is deleted on exit.
func IsGoRun(exe string) bool {
	return strings.Contains(exe, string(filepath.Separator)+"go-build")
}

// pullTimeout bounds git pull: run detached, a remote that doesn't answer
// would otherwise spin forever.
const pullTimeout = 2 * time.Minute

// runIn fails with the command's last output line, the one that says why.
// Run detached, there is no terminal to ask for credentials on.
func runIn(dir string, w io.Writer, timeout time.Duration, name string, args ...string) error {
	ctx := context.Background()
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	var buf bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	cmd.Stdout, cmd.Stderr = io.MultiWriter(w, &buf), io.MultiWriter(w, &buf)
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("%s %s: no answer after %s", name, args[0], timeout)
		}
		lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
		if last := strings.TrimPrefix(lines[len(lines)-1], "fatal: "); last != "" {
			return fmt.Errorf("%s %s: %s", name, args[0], last)
		}
		return fmt.Errorf("%s %s: %w", name, args[0], err)
	}
	return nil
}
