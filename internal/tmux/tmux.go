package tmux

import (
	_ "embed"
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
	c.Env = innerEnv()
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

// sessionIDFormat is a session id that survives renames and never matches a
// session of an earlier server (tmux numbers sessions from $0 again).
const sessionIDFormat = "#{pid}#{session_id}"

// SessionIDs maps each session's stable id (SessionID) to its current name.
func (s Server) SessionIDs() map[string]string {
	out, _ := s.Output("list-sessions", "-F", sessionIDFormat+"\t#{session_name}")
	ids := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if id, name, ok := strings.Cut(line, "\t"); ok {
			ids[id] = name
		}
	}
	return ids
}

// SessionID returns the id of the session named name, "" when there is none.
func (s Server) SessionID(name string) string {
	out, err := s.Output("display-message", "-p", "-t", "="+name+":", sessionIDFormat)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// SessionPaths returns each session's start directory (its worktree).
func (s Server) SessionPaths() map[string]string {
	out, _ := s.Output("list-sessions", "-F", "#{session_name}\t#{session_path}")
	paths := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if name, path, ok := strings.Cut(line, "\t"); ok {
			paths[name] = path
		}
	}
	return paths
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

//go:embed inner.tmux.conf
var innerConf string

// innerConfFile writes the config the inner server starts with: orchard's
// defaults, then the files tmux would load on its own, so the user's config
// wins. ~/.config/orchard/inner.tmux.conf replaces all of it.
func innerConfFile() (string, error) {
	custom := filepath.Join(filepath.Dir(config.Path()), "inner.tmux.conf")
	if _, err := os.Stat(custom); err == nil {
		return custom, nil
	}
	var b strings.Builder
	b.WriteString(innerConf)
	b.WriteString("\n# Your config, as tmux itself would load it.\n")
	seen := map[string]bool{}
	for _, f := range userConfFiles() {
		if !seen[f] {
			seen[f] = true
			b.WriteString("source-file -q " + strconv.Quote(f) + "\n")
		}
	}
	dir := config.StateDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "inner.tmux.conf")
	return path, os.WriteFile(path, []byte(b.String()), 0o600)
}

// userConfFiles are the config files tmux loads without -f.
func userConfFiles() []string {
	home, _ := os.UserHomeDir()
	files := []string{"/etc/tmux.conf", filepath.Join(home, ".tmux.conf")}
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		files = append(files, filepath.Join(x, "tmux", "tmux.conf"))
	}
	return append(files, filepath.Join(home, ".config", "tmux", "tmux.conf"))
}

// NewSession runs new-session, starting the server with orchard's inner
// config when it isn't running yet (-f is ignored otherwise).
func (s Server) NewSession(args ...string) error {
	if conf, err := innerConfFile(); err == nil {
		args = append([]string{"-f", conf, "new-session"}, args...)
	} else {
		args = append([]string{"new-session"}, args...)
	}
	return s.Run(args...)
}

func (s Server) Create(name, dir string, env map[string]string, windows []config.Window) error {
	if len(windows) == 0 {
		windows = []config.Window{{Name: "term"}}
	}
	args := []string{"-d", "-s", name, "-c", dir, "-n", windows[0].Name}
	for k, v := range env {
		args = append(args, "-e", k+"="+v)
	}
	if err := s.NewSession(args...); err != nil {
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

func (s Server) Rename(from, to string) error {
	return s.Run("rename-session", "-t", "="+from, to)
}

func (s Server) Kill(name string) error {
	return s.Run("kill-session", "-t", "="+name)
}

// RoleOption is the outer pane option naming what each pane holds: "sidebar",
// "work" (the inner client), or "rightbar" in layouts from older builds. Set
// when the layout is created.
const RoleOption = "@orchard-role"

type outerPane struct{ id, tty, role string }

// outerPanes lists the panes of the outer window this process runs in (via
// $TMUX).
func outerPanes() []outerPane {
	pane := currentPane()
	if os.Getenv("TMUX") == "" || pane == "" {
		return nil
	}
	out, err := exec.Command("tmux", "list-panes", "-t", pane, "-F",
		"#{pane_id}\t#{pane_tty}\t#{"+RoleOption+"}").Output()
	if err != nil {
		return nil
	}
	var panes []outerPane
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if f := strings.Split(line, "\t"); len(f) == 3 {
			panes = append(panes, outerPane{f[0], f[1], f[2]})
		}
	}
	return panes
}

// currentPane is $TMUX_PANE, or in a popup (which has none) the active pane
// of the client's window.
func currentPane() string {
	if pane := os.Getenv("TMUX_PANE"); pane != "" {
		return pane
	}
	if os.Getenv("TMUX") == "" {
		return ""
	}
	out, _ := exec.Command("tmux", "display-message", "-p", "#{pane_id}").Output()
	return strings.TrimSpace(string(out))
}

// WorkPanes returns pane id → tty of the inner-client panes.
func WorkPanes() map[string]string {
	panes := map[string]string{}
	for _, p := range outerPanes() {
		if p.role == "work" {
			panes[p.id] = p.tty
		}
	}
	return panes
}

// FocusRole selects the outer pane with role and types keys into it. It
// reports false when no pane has that role.
func FocusRole(role string, keys ...string) bool {
	for _, p := range outerPanes() {
		if p.role == role {
			SelectOuterPane(p.id)
			if len(keys) > 0 {
				_ = exec.Command("tmux", append([]string{"send-keys", "-t", p.id}, keys...)...).Run()
			}
			return true
		}
	}
	return false
}

// Popup opens command in a popup framed like the palette's (Ctrl+P in
// outer.tmux.conf) on the client showing this pane. tmux ignores it while
// that client has a popup open.
func Popup(command string) error {
	if os.Getenv("TMUX") == "" {
		return &Error{"not inside tmux"}
	}
	return exec.Command("tmux", "display-popup", "-E", "-w", "90", "-h", "24", "-T", " orchard ", command).Run()
}

func SelectOuterPane(id string) {
	_ = exec.Command("tmux", "select-pane", "-t", id).Run()
}

type Error struct{ msg string }

func (e *Error) Error() string { return e.msg }

// innerEnv is the environment for inner-server calls: without TMUX, so tmux
// doesn't refuse to nest, and without CLAUDE_CONFIG_DIR, so a server started
// from inside a session doesn't hand that session's account to every other.
func innerEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "TMUX=") && !strings.HasPrefix(kv, "TMUX_PANE=") && !strings.HasPrefix(kv, "CLAUDE_CONFIG_DIR=") {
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
	return SessionOfPane(os.Getenv("TMUX"), os.Getenv("TMUX_PANE"))
}

// SessionOfPane is the session holding pane on the server a $TMUX value
// (socket path, server pid, session) names.
func SessionOfPane(tmuxEnv, pane string) (socket, session string, ok bool) {
	path, _, _ := strings.Cut(tmuxEnv, ",")
	if path == "" || pane == "" {
		return "", "", false
	}
	out, err := exec.Command("tmux", "-S", path, "display-message", "-p", "-t", pane, "#{session_name}").Output()
	if err != nil || strings.TrimSpace(string(out)) == "" {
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
	panes, err := s.PaneSessions()
	if err != nil {
		return "", false
	}
	return SessionOfPID(pid, panes.ByPID)
}

// Panes maps panes to their sessions, by the pane's process and by its id.
type Panes struct {
	ByPID map[int]string
	ByID  map[string]string // "%12" → session
}

// PaneSessions lists every pane's session.
func (s Server) PaneSessions() (Panes, error) {
	out, err := s.Output("list-panes", "-a", "-F", "#{pane_pid}\t#{pane_id}\t#{session_name}")
	if err != nil {
		return Panes{}, err
	}
	panes := Panes{ByPID: map[int]string{}, ByID: map[string]string{}}
	for _, line := range strings.Split(out, "\n") {
		f := strings.SplitN(line, "\t", 3)
		if len(f) != 3 {
			continue
		}
		if n, err := strconv.Atoi(f[0]); err == nil {
			panes.ByPID[n] = f[2]
		}
		panes.ByID[f[1]] = f[2]
	}
	return panes, nil
}

// Pane is one pane of a session: its window, process and the command in its
// foreground.
type Pane struct {
	ID, Window, Command string
	PID                 int
}

// SessionPanes lists the panes of session name.
func (s Server) SessionPanes(name string) ([]Pane, error) {
	out, err := s.Output("list-panes", "-s", "-t", "="+name, "-F", "#{pane_id}\t#{window_name}\t#{pane_current_command}\t#{pane_pid}")
	if err != nil {
		return nil, err
	}
	var panes []Pane
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 4 {
			continue
		}
		pid, err := strconv.Atoi(f[3])
		if err != nil {
			continue
		}
		panes = append(panes, Pane{ID: f[0], Window: f[1], Command: f[2], PID: pid})
	}
	return panes, nil
}

// ProcessParents lists processes that have children: parent pid → true.
func ProcessParents() map[int]bool {
	out, err := exec.Command("ps", "-A", "-o", "ppid=").Output()
	parents := map[int]bool{}
	if err != nil {
		return parents
	}
	for _, f := range strings.Fields(string(out)) {
		if n, err := strconv.Atoi(f); err == nil {
			parents[n] = true
		}
	}
	return parents
}

// SessionOfPID finds, among panes (PaneSessions), the session whose pane is
// an ancestor of pid.
func SessionOfPID(pid int, panes map[int]string) (string, bool) {
	for i := 0; i < 64 && pid > 1; i++ {
		if name, ok := panes[pid]; ok {
			return name, true
		}
		pid = ParentPID(pid)
	}
	return "", false
}

// ParentPID is pid's parent, 0 when unknown.
func ParentPID(pid int) int {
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
