package delegate

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"orchard/internal/config"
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
	// StopFailure only: the error type (rate_limit, server_error, …) and
	// its message.
	Error        string `json:"error"`
	ErrorDetails string `json:"error_details"`
}

// failure is a StopFailure's error as one line.
func (in HookInput) failure() string {
	msg := in.Error
	if in.ErrorDetails != "" {
		if msg != "" {
			msg += ": "
		}
		msg += in.ErrorDetails
	}
	if msg == "" {
		msg = "unknown error"
	}
	if i := strings.IndexByte(msg, '\n'); i >= 0 {
		msg = msg[:i]
	}
	return msg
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

// tellRequester lets the session a failed one works for (the one that spawned
// it, or that sent an agent its task) know it stopped, since its report
// will never come, and how to retry.
func tellRequester(srv tmux.Server, session string, meta inbox.Meta, msg string) {
	to := meta.ReplyTo
	if to == "" {
		to = meta.Parent
	}
	socket, _, ok := strings.Cut(to, "/")
	if !ok || socket != srv.Socket {
		return
	}
	target := meta.ParentName(srv.SessionIDs())
	if to != meta.Parent {
		_, target, _ = strings.Cut(to, "/")
	}
	if target == "" || !srv.Sessions()[target] {
		return
	}
	o := &Orchard{Cfg: &config.Config{Socket: srv.Socket}, Srv: srv, Out: io.Discard}
	text := fmt.Sprintf("(sent by orchard) This session stopped on an API error before finishing (%s). Its work so far is kept, but it won't report back on its own. To retry: orchard send %s \"continue\" (on rate_limit or overloaded errors, wait a few minutes first).", msg, workspace.ShellQuote(session))
	_ = o.deliver(target, session, text, false)
}

// hookSession finds the tmux session and pane of the Claude running this
// hook (pid is its parent). Normally from $TMUX and $TMUX_PANE. A
// conversation sent to the background runs in a process Claude Code's daemon
// starts without them (CLAUDE_CODE_SESSION_KIND=bg) while the pane shows it,
// so then by the conversation: claudeID, or the one it was forked from
// (--resume in an ancestor's command line), recorded in a session's status;
// last, for those processes, from an ancestor's environment (the daemon
// inherits the pane's).
func hookSession(claudeID string, pid int) (socket, session, pane string, ok bool) {
	if socket, session, ok := tmux.CurrentSession(); ok {
		return socket, session, os.Getenv("TMUX_PANE"), true
	}
	ids := []string{claudeID}
	var ancestors []int
	for p, i := pid, 0; p > 1 && i < 16; p, i = tmux.ParentPID(p), i+1 {
		ancestors = append(ancestors, p)
		args := tmux.ProcArgs(p)
		for j, a := range args {
			if a == "--resume" && j+1 < len(args) {
				ids = append(ids, strings.TrimSuffix(filepath.Base(args[j+1]), ".jsonl"))
			}
		}
	}
	states := status.ReadAll()
	for _, id := range ids {
		if id == "" {
			continue
		}
		for key, st := range states {
			sock, name, found := strings.Cut(key, "/")
			if found && st.Claude == id && (tmux.Server{Socket: sock}).Sessions()[name] {
				return sock, name, st.Pane, true
			}
		}
	}
	// Only for Claude's background processes: anything else run outside
	// tmux would find whatever pane started its ancestors.
	if os.Getenv("CLAUDE_CODE_SESSION_KIND") != "bg" {
		return "", "", "", false
	}
	for _, p := range ancestors {
		pane := tmux.ProcEnv(p, "TMUX_PANE")
		if socket, session, ok := tmux.SessionOfPane(tmux.ProcEnv(p, "TMUX"), pane); ok {
			return socket, session, pane, true
		}
	}
	return "", "", "", false
}

// Hook handles `orchard hook <event>` from Claude Code and returns what to
// print on stdout (a Stop decision) or "". It never loads config and never
// fails: a broken hook must not break Claude.
//
// Events: idle (session start), working, waiting, stop (turn finished),
// failed (turn cut short by an API error), end (session closed).
func Hook(event string, in HookInput) string {
	socket, session, pane, ok := hookSession(in.SessionID, os.Getppid())
	if !ok {
		return ""
	}
	key := status.Key(socket, session)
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
		_ = status.Save(key, status.State{State: status.Idle, Pane: pane, Claude: claude, Config: os.Getenv("CLAUDE_CONFIG_DIR"), Background: in.Paused()})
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
	case "failed":
		// Claude takes input again, so idle (queued messages get typed in),
		// with the error to show why it stopped.
		msg := in.failure()
		_ = status.Save(key, status.State{State: status.Idle, Pane: pane, Claude: claude, Config: os.Getenv("CLAUDE_CONFIG_DIR"), Error: msg})
		meta, _ := inbox.LoadMeta(key)
		if meta.Routine != "" {
			if !srv.Watched(session) {
				reapLater(key, pane)
			}
			return ""
		}
		if !srv.Watched(session) {
			notify.Send("orchard: "+session+" stopped on an error", msg)
		}
		tellRequester(srv, session, meta, msg)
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
