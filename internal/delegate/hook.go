package delegate

import (
	"encoding/json"
	"os"
	"os/exec"
	"syscall"

	"orchard/internal/inbox"
	"orchard/internal/notify"
	"orchard/internal/status"
	"orchard/internal/tmux"
)

// reapLater runs `orchard routine reap` detached: the session can't be
// killed from inside this hook, which runs in it.
func reapLater(key, pane string) {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	cmd := exec.Command(exe, "routine", "reap", key, pane)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if cmd.Start() == nil {
		_ = cmd.Process.Release()
	}
}

// Hook handles `orchard hook <event>` from Claude Code and returns what to
// print on stdout (a Stop decision) or "". It never loads config and never
// fails: a broken hook must not break Claude.
//
// Events: idle (session start), working, waiting, stop (turn finished),
// end (session closed).
func Hook(event string) string {
	socket, session, ok := tmux.CurrentSession()
	if !ok {
		return ""
	}
	key := status.Key(socket, session)
	pane := os.Getenv("TMUX_PANE")
	prev, _ := status.Read(key)
	srv := tmux.Server{Socket: socket}

	switch event {
	case "end":
		status.Remove(key)
	case "stop":
		// Pending messages become Claude's next instruction instead of stopping.
		if msgs := inbox.Take(key); len(msgs) > 0 {
			_ = status.Write(key, status.Working, pane)
			out, _ := json.Marshal(map[string]string{"decision": "block", "reason": inbox.Format(msgs)})
			return string(out)
		}
		_ = status.Write(key, status.Idle, pane)
		// A routine's session closes once Claude is done, unless the user is
		// watching it (then they've taken over).
		if meta, ok := inbox.LoadMeta(key); ok && meta.Routine != "" && !srv.Watched(session) {
			reapLater(key, pane)
			return ""
		}
		if prev.State != status.Idle && !srv.Watched(session) {
			notify.Send("orchard: "+session+" finished", "Claude is done and waiting for you.")
		}
	case status.Waiting:
		_ = status.Write(key, status.Waiting, pane)
		if prev.State != status.Waiting && !srv.Watched(session) {
			notify.Send("orchard: "+session+" needs you", "Claude is waiting for a permission or an answer.")
		}
	default:
		_ = status.Write(key, event, pane)
	}
	return ""
}
