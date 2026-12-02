package tmux

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"orchard/internal/config"
	"orchard/internal/git"
)

// SanitizeName replaces characters tmux rejects or rewrites in session names.
func SanitizeName(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '.' || r == ':' || unicode.IsSpace(r) || unicode.IsControl(r) {
			return '_'
		}
		return r
	}, s)
}

// SessionName is `repo` for the main worktree and `repo/<dir>` for linked
// ones. The directory (not the branch) keeps the name stable across checkouts.
func SessionName(repo string, wt git.Worktree) string {
	if wt.Main {
		return SanitizeName(repo)
	}
	return SanitizeName(repo + "/" + filepath.Base(wt.Path))
}

// Server talks to one tmux server by socket name (-L).
type Server struct{ Socket string }

func (s Server) cmd(args ...string) *exec.Cmd {
	c := exec.Command("tmux", append([]string{"-L", s.Socket}, args...)...)
	c.Env = withoutTMUX()
	return c
}

func (s Server) Run(args ...string) error {
	out, err := s.cmd(args...).CombinedOutput()
	if err != nil {
		return &Error{strings.TrimSpace(string(out))}
	}
	return nil
}

func (s Server) Output(args ...string) (string, error) {
	out, err := s.cmd(args...).Output()
	return strings.TrimRight(string(out), "\n"), err
}

func (s Server) Sessions() map[string]bool {
	out, err := s.Output("list-sessions", "-F", "#{session_name}")
	set := map[string]bool{}
	if err != nil {
		return set
	}
	for _, name := range strings.Split(out, "\n") {
		if name != "" {
			set[name] = true
		}
	}
	return set
}

// ClientSession returns the session the client on tty is attached to.
func (s Server) ClientSession(tty string) string {
	out, _ := s.Output("list-clients", "-F", "#{client_tty}\t#{session_name}")
	for _, line := range strings.Split(out, "\n") {
		if t, name, ok := strings.Cut(line, "\t"); ok && t == tty {
			return name
		}
	}
	return ""
}

func (s Server) Create(name, dir string, env map[string]string, windows []config.Window) error {
	if len(windows) == 0 {
		windows = []config.Window{{Name: "term"}}
	}
	args := []string{"new-session", "-d", "-s", name, "-c", dir, "-n", windows[0].Name}
	for k, v := range env {
		args = append(args, "-e", k+"="+v)
	}
	if err := s.Run(args...); err != nil {
		return err
	}
	target := "=" + name + ":"
	for _, w := range windows[1:] {
		if err := s.Run("new-window", "-d", "-t", target, "-n", w.Name, "-c", dir); err != nil {
			return err
		}
	}
	for _, w := range windows {
		if w.Cmd != "" {
			_ = s.Run("send-keys", "-t", target+w.Name, w.Cmd, "Enter")
		}
	}
	return s.Run("select-window", "-t", target+windows[0].Name)
}

func (s Server) Switch(clientTTY, name string) error {
	return s.Run("switch-client", "-c", clientTTY, "-t", "="+name)
}

func (s Server) Kill(name string) error {
	return s.Run("kill-session", "-t", "="+name)
}

// OuterPaneTTYs inspects the tmux window this process runs in (via $TMUX) and
// returns our own pane id plus the ttys of the sibling panes. The sibling
// running `tmux -L work attach` is the inner client we drive.
func OuterPaneTTYs() (self string, others map[string]string) {
	pane := os.Getenv("TMUX_PANE")
	if os.Getenv("TMUX") == "" || pane == "" {
		return "", nil
	}
	out, err := exec.Command("tmux", "list-panes", "-t", pane, "-F", "#{pane_id}\t#{pane_tty}").Output()
	if err != nil {
		return pane, nil
	}
	others = map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if id, tty, ok := strings.Cut(line, "\t"); ok && id != pane {
			others[id] = tty
		}
	}
	return pane, others
}

func SelectOuterPane(id string) {
	_ = exec.Command("tmux", "select-pane", "-t", id).Run()
}

type Error struct{ msg string }

func (e *Error) Error() string { return e.msg }

func withoutTMUX() []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "TMUX=") && !strings.HasPrefix(kv, "TMUX_PANE=") {
			env = append(env, kv)
		}
	}
	return env
}

// InsideSocket reports whether this process runs inside the tmux server with
// the given socket name.
func InsideSocket(socket string) bool {
	path, _, _ := strings.Cut(os.Getenv("TMUX"), ",")
	return path != "" && filepath.Base(path) == socket
}

// Current runs a command against the tmux server this process lives in.
func Current(args ...string) {
	_ = exec.Command("tmux", args...).Run()
}

// OuterSocket is the tmux server holding the sidebar layout.
const OuterSocket = "orchard"

// CurrentSession identifies the tmux server (socket name) and session of the
// pane this process runs in, using $TMUX and $TMUX_PANE.
func CurrentSession() (socket, session string, ok bool) {
	path, _, _ := strings.Cut(os.Getenv("TMUX"), ",")
	pane := os.Getenv("TMUX_PANE")
	if path == "" || pane == "" {
		return "", "", false
	}
	out, err := exec.Command("tmux", "display-message", "-p", "-t", pane, "#{session_name}").Output()
	if err != nil {
		return "", "", false
	}
	return filepath.Base(path), strings.TrimSpace(string(out)), true
}

// Watched reports whether the user can currently see the session: an inner
// client shows it and the orchard layout itself has a client attached.
func (s Server) Watched(session string) bool {
	// display-message takes a pane target: "=name" alone prints nothing.
	out, err := s.Output("display-message", "-p", "-t", "="+session+":", "#{session_attached}")
	if n, convErr := strconv.Atoi(strings.TrimSpace(out)); err != nil || convErr != nil || n == 0 {
		return false
	}
	clients, _ := Server{Socket: OuterSocket}.Output("list-clients")
	return strings.TrimSpace(clients) != ""
}

// Paste types text into a pane as a bracketed paste and submits it.
func (s Server) Paste(pane, text string) error {
	if err := s.Run("set-buffer", "-b", "orchard", "--", text); err != nil {
		return err
	}
	if err := s.Run("paste-buffer", "-p", "-d", "-b", "orchard", "-t", pane); err != nil {
		return err
	}
	// Give the TUI a moment to take in the paste, or Enter can be swallowed.
	time.Sleep(200 * time.Millisecond)
	return s.Run("send-keys", "-t", pane, "Enter")
}

// SessionOfProcess finds the session whose pane is an ancestor of pid. Needed
// because Claude Code strips $TMUX/$TMUX_PANE from its Bash tool, so agent
// commands can't use CurrentSession.
func (s Server) SessionOfProcess(pid int) (string, bool) {
	out, err := s.Output("list-panes", "-a", "-F", "#{pane_pid}\t#{session_name}")
	if err != nil {
		return "", false
	}
	sessions := map[int]string{}
	for _, line := range strings.Split(out, "\n") {
		p, name, ok := strings.Cut(line, "\t")
		if n, err := strconv.Atoi(p); ok && err == nil {
			sessions[n] = name
		}
	}
	for i := 0; i < 64 && pid > 1; i++ {
		if name, ok := sessions[pid]; ok {
			return name, true
		}
		pid = parentPID(pid)
	}
	return "", false
}

func parentPID(pid int) int {
	if data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); err == nil {
		return ParseStatPPID(string(data))
	}
	// No /proc (macOS): ask ps.
	out, err := exec.Command("ps", "-o", "ppid=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	return n
}

// ParseStatPPID reads the parent pid from /proc/<pid>/stat. The command name
// field is parenthesized and may contain spaces or ')', so parse after the
// last ')'.
func ParseStatPPID(stat string) int {
	i := strings.LastIndexByte(stat, ')')
	if i < 0 {
		return 0
	}
	fields := strings.Fields(stat[i+1:])
	if len(fields) < 2 {
		return 0
	}
	n, _ := strconv.Atoi(fields[1])
	return n
}
