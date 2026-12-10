package delegate

import (
	"encoding/json"
	"io"
	"os"

	"orchard/internal/inbox"
	"orchard/internal/notify"
	"orchard/internal/status"
	"orchard/internal/tmux"
	"orchard/internal/workspace"
)

// reapLater runs `orchard routine reap` detached: the session can't be
// killed from inside this hook, which runs in it.
var reapLater = func(key, pane string) {
	workspace.Detach("routine", "reap", key, pane)
}

// HookInput is the part of the JSON Claude Code passes hooks on stdin that
// orchard uses.
type HookInput struct {
	SessionID string `json:"session_id"`
	// Stop only: background agents, shells and scheduled wakeups that will
	// resume this Claude later, so the turn ending doesn't mean it's done.
	BackgroundTasks []json.RawMessage `json:"background_tasks"`
	SessionCrons    []json.RawMessage `json:"session_crons"`
}

// Paused reports whether a Stop leaves work in flight that will wake
// Claude again.
func (in HookInput) Paused() bool {
	return len(in.BackgroundTasks) > 0 || len(in.SessionCrons) > 0
}

// ReadHookInput parses a hook's stdin; anything unreadable yields the zero
// value. A terminal is not read, so a hand-run hook doesn't wait for input.
func ReadHookInput(f *os.File) HookInput {
	var in HookInput
	if fi, err := f.Stat(); err != nil || fi.Mode()&os.ModeCharDevice != 0 {
		return in
	}
	r := io.Reader(f)
	data, _ := io.ReadAll(io.LimitReader(r, 1<<20))
	_ = json.Unmarshal(data, &in)
	return in
}

// Hook handles `orchard hook <event>` from Claude Code and returns what to
// print on stdout (a Stop decision) or "". It never loads config and never
// fails: a broken hook must not break Claude.
//
// Events: idle (session start), working, waiting, stop (turn finished),
// end (session closed).
func Hook(event string, in HookInput) string {
	socket, session, ok := tmux.CurrentSession()
	if !ok {
		return ""
	}
	key := status.Key(socket, session)
	pane := os.Getenv("TMUX_PANE")
	prev, _ := status.Read(key)
	srv := tmux.Server{Socket: socket}
	// The Claude session id survives in the status so the snapshot can
	// resume it after the server dies (workspace.SaveSnapshot).
	claude := in.SessionID
	if claude == "" {
		claude = prev.Claude
	}
	write := func(state string) {
		_ = status.Save(key, status.State{State: state, Pane: pane, Claude: claude, Config: os.Getenv("CLAUDE_CONFIG_DIR")})
	}

	switch event {
	case "end":
		status.Remove(key)
	case "stop":
		// Pending messages become Claude's next instruction instead of stopping.
		if msgs := inbox.Take(key); len(msgs) > 0 {
			write(status.Working)
			out, _ := json.Marshal(map[string]string{"decision": "block", "reason": inbox.Format(msgs)})
			return string(out)
		}
		write(status.Idle)
		// A routine's session closes once Claude is done, unless the user is
		// watching it (then they've taken over) or it is only waiting on its
		// own background work.
		if meta, ok := inbox.LoadMeta(key); ok && meta.Routine != "" {
			if !in.Paused() && !srv.Watched(session) {
				reapLater(key, pane)
			}
			return ""
		}
		if prev.State != status.Idle && !srv.Watched(session) {
			notify.Send("orchard: "+session+" finished", "Claude is done and waiting for you.")
		}
	case status.Waiting:
		write(status.Waiting)
		if prev.State != status.Waiting && !srv.Watched(session) {
			notify.Send("orchard: "+session+" needs you", "Claude is waiting for a permission or an answer.")
		}
	default:
		write(event)
	}
	return ""
}
