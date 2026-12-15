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
	"strconv"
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
	Phase   string    `json:"phase"`
	PID     int       `json:"pid,omitempty"`
	Err     string    `json:"err,omitempty"`
	Ended   time.Time `json:"ended,omitzero"`
	Commits []Commit  `json:"commits,omitempty"` // what the last update pulled, newest first
}

type Commit struct {
	Hash    string    `json:"hash"`
	Subject string    `json:"subject"`
	Time    time.Time `json:"time,omitzero"` // committer date; zero in states from before it was kept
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
	out, commits, err := run(dir, w)
	s := State{Phase: Done, Ended: time.Now(), Commits: commits}
	if err != nil {
		s.Phase, s.Err = Failed, err.Error()
	} else {
		fmt.Fprintln(w, "orchard: built", out)
	}
	save(s)
	if err == nil {
		// The new binary, since the skill and hooks it installs are embedded
		// in it; a failure here leaves the old ones, not a failed update.
		install := exec.Command(out, "install")
		install.Stdout, install.Stderr = w, w
		if ierr := install.Run(); ierr != nil {
			fmt.Fprintln(w, "orchard: install:", ierr)
		}
		// After saving: the restarted bars read the outcome on start.
		if rerr := launch.Reload(out); rerr != nil {
			fmt.Fprintln(w, "orchard: restarting the sidebar:", rerr)
		}
	}
	return err
}

// CloneDir is the clone this binary was built from, or dir when given.
func CloneDir(dir string) (string, error) {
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
	return dir, nil
}

func run(dir string, w io.Writer) (string, []Commit, error) {
	dir, err := CloneDir(dir)
	if err != nil {
		return "", nil, err
	}
	out, err := target()
	if err != nil {
		return "", nil, err
	}
	before := head(dir)
	if err := runIn(dir, w, pullTimeout, "git", "pull", "--ff-only"); err != nil {
		return "", nil, err
	}
	var commits []Commit
	if before != "" {
		commits = pulled(dir, before)
	}
	return out, commits, runIn(dir, w, 0, "go", "build", "-o", out, "./cmd/orchard")
}

func head(dir string) string {
	out, _ := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
	return strings.TrimSpace(string(out))
}

// pulled lists the commits after before, newest first.
func pulled(dir, before string) []Commit {
	commits, _ := gitLog(dir, before+"..HEAD")
	return commits
}

// History is the clone's last n commits, newest first.
func History(n int) ([]Commit, error) {
	dir, err := CloneDir("")
	if err != nil {
		return nil, err
	}
	return gitLog(dir, "-n", strconv.Itoa(n), "HEAD")
}

// Message is a commit's whole message.
func Message(hash string) (string, error) {
	dir, err := CloneDir("")
	if err != nil {
		return "", err
	}
	out, err := exec.Command("git", "-C", dir, "show", "-s", "--format=%B", hash).Output()
	return strings.TrimSpace(string(out)), err
}

func gitLog(dir string, args ...string) ([]Commit, error) {
	args = append([]string{"-C", dir, "log", "--format=%h%x09%ct%x09%s"}, args...)
	out, err := exec.Command("git", args...).Output()
	return parseLog(string(out)), err
}

// parseLog reads `git log --format=%h%x09%ct%x09%s`.
func parseLog(out string) []Commit {
	var commits []Commit
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		hash, rest, ok := strings.Cut(line, "\t")
		unix, subject, ok2 := strings.Cut(rest, "\t")
		secs, err := strconv.ParseInt(unix, 10, 64)
		if !ok || !ok2 || err != nil {
			continue
		}
		commits = append(commits, Commit{Hash: hash, Subject: subject, Time: time.Unix(secs, 0)})
	}
	return commits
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
