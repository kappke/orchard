package delegate

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"orchard/internal/config"
	"orchard/internal/inbox"
	"orchard/internal/notice"
	"orchard/internal/status"
	"orchard/internal/testenv"
	"orchard/internal/tmux"
)

const socket = "work"

type fixture struct {
	*testenv.Env
	o   *Orchard
	out *bytes.Buffer
	srv tmux.Server
}

// setup isolates tmux and orchard state, and creates ~/projects/api as a
// git repo with one commit.
func setup(t *testing.T) *fixture {
	e := testenv.New(t)
	e.WriteFile("config/orchard/config.toml", `
root = "~/projects"
socket = "`+socket+`"
windows = [{ name = "ai", cmd = "claude" }, { name = "term" }]
[accounts.me]
dir = "~/.claude"
`)
	repo := filepath.Join(e.Home, "projects", "api")
	for _, args := range [][]string{
		{"init", "-q", "-b", "main", repo},
		{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "init"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	out := &bytes.Buffer{}
	return &fixture{Env: e, o: New(cfg, out), out: out, srv: tmux.Server{Socket: socket}}
}

func key(session string) string { return status.Key(socket, session) }

func TestComposeBrief(t *testing.T) {
	in := target{dir: "/p/api.worktrees/x", branch: "x"}
	got := composeBrief(briefFrom{parent: "lead", requester: "lead"}, in, "  fix the bug \n")
	for _, want := range []string{
		`started by the Claude session "lead" via orchard`,
		"Work only in this repository: /p/api.worktrees/x (branch x)",
		"Task:\nfix the bug\n",
		`orchard report "<short summary>"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("brief lacks %q:\n%s", want, got)
		}
	}

	got = composeBrief(briefFrom{routine: "nightly"}, target{dir: "/home/u"}, "tidy up")
	if !strings.Contains(got, `the orchard routine "nightly"`) || !strings.Contains(got, "Working directory: /home/u.") {
		t.Errorf("routine brief:\n%s", got)
	}
	if !strings.Contains(got, `orchard notice "<title>" --body -`) {
		t.Errorf("routine brief doesn't ask for a notice:\n%s", got)
	}
	if strings.Contains(got, "orchard report") {
		t.Errorf("brief without a parent asks for a report:\n%s", got)
	}
}

func TestFirstLine(t *testing.T) {
	if got := firstLine("\n  title\nmore"); got != "title" {
		t.Errorf("firstLine = %q", got)
	}
	long := strings.Repeat("x", 200)
	if got := firstLine(long); len([]rune(got)) != 118 || !strings.HasSuffix(got, "…") {
		t.Errorf("firstLine(long) = %q", got)
	}
}

func TestHookOutsideTmux(t *testing.T) {
	testenv.New(t)
	if out := Hook("working", HookInput{}); out != "" {
		t.Fatalf("Hook = %q", out)
	}
	if len(status.ReadAll()) != 0 {
		t.Fatal("state written outside tmux")
	}
}

func TestHookStates(t *testing.T) {
	f := setup(t)
	pane := f.Session(socket, "api", "")
	f.Inside(socket, pane)

	t.Setenv("CLAUDE_CONFIG_DIR", "/cfg/work")
	Hook("idle", HookInput{SessionID: "c-1"})
	if s, _ := status.Read(key("api")); s.State != status.Idle || s.Pane != pane || s.Claude != "c-1" || s.Config != "/cfg/work" {
		t.Fatalf("after idle: %+v", s)
	}
	// Events without an id keep the recorded one.
	Hook("stop", HookInput{})
	if s, _ := status.Read(key("api")); s.Claude != "c-1" {
		t.Fatalf("id lost: %+v", s)
	}
	if n := f.Notifications(); len(n) != 0 {
		t.Fatalf("stop after idle notified: %v", n)
	}

	Hook("working", HookInput{})
	Hook("waiting", HookInput{})
	Hook("waiting", HookInput{})
	if n := f.Notifications(); len(n) != 1 || !strings.Contains(n[0], "api needs you") {
		t.Fatalf("waiting notifications = %v", n)
	}
	Hook("stop", HookInput{})
	if s, _ := status.Read(key("api")); s.State != status.Idle {
		t.Fatalf("after stop: %+v", s)
	}
	if n := f.Notifications(); len(n) != 2 || !strings.Contains(n[1], "api finished") {
		t.Fatalf("stop notifications = %v", n)
	}

	// A turn cut short by an API error: idle again, with the error, and a
	// notification; the next turn clears it.
	Hook("working", HookInput{})
	Hook("failed", HookInput{Error: "server_error", ErrorDetails: "The response stopped arriving.\nmore"})
	if s, _ := status.Read(key("api")); s.State != status.Idle || s.Error != "server_error: The response stopped arriving." || s.Claude != "c-1" {
		t.Fatalf("after failed: %+v", s)
	}
	if n := f.Notifications(); len(n) != 3 || !strings.Contains(n[2], "api stopped on an error") {
		t.Fatalf("failed notifications = %v", n)
	}
	Hook("working", HookInput{})
	if s, _ := status.Read(key("api")); s.Error != "" {
		t.Fatalf("error kept on the next turn: %+v", s)
	}

	Hook("end", HookInput{})
	if _, ok := status.Read(key("api")); ok {
		t.Fatal("state kept after end")
	}
}

func TestHookFailedReapsRoutine(t *testing.T) {
	f := setup(t)
	f.Inside(socket, f.Session(socket, "routine/deps", ""))
	_ = inbox.SaveMeta(key("routine/deps"), inbox.Meta{Routine: "deps"})
	reaped := 0
	orig := reapLater
	reapLater = func(string, string) { reaped++ }
	t.Cleanup(func() { reapLater = orig })
	Hook("failed", HookInput{Error: "rate_limit"})
	if reaped != 1 {
		t.Fatalf("reaped %d times after a failed turn", reaped)
	}
}

func TestHookStopReapsRoutineOnlyWhenDone(t *testing.T) {
	f := setup(t)
	f.Inside(socket, f.Session(socket, "routine/deps", ""))
	_ = inbox.SaveMeta(key("routine/deps"), inbox.Meta{Routine: "deps"})
	reaped := 0
	orig := reapLater
	reapLater = func(string, string) { reaped++ }
	t.Cleanup(func() { reapLater = orig })

	task := json.RawMessage(`{"id":"a1","type":"subagent","status":"running"}`)
	Hook("stop", HookInput{BackgroundTasks: []json.RawMessage{task}})
	Hook("stop", HookInput{SessionCrons: []json.RawMessage{task}})
	if reaped != 0 {
		t.Fatalf("reaped while background work was in flight")
	}
	// Also keeps SleepIdle off it.
	if st, _ := status.Read(key("routine/deps")); !st.Background {
		t.Error("status doesn't record the pending background work")
	}
	Hook("stop", HookInput{BackgroundTasks: []json.RawMessage{}})
	if reaped != 1 {
		t.Fatalf("reaped %d times once done", reaped)
	}
	if st, _ := status.Read(key("routine/deps")); st.Background {
		t.Error("background still recorded once done")
	}
}

func TestHookStopDeliversQueuedMessages(t *testing.T) {
	f := setup(t)
	f.Inside(socket, f.Session(socket, "api", ""))
	_ = inbox.Put(key("api"), inbox.Message{From: "lead", Text: "use v2"})

	var decision map[string]string
	if err := json.Unmarshal([]byte(Hook("stop", HookInput{})), &decision); err != nil {
		t.Fatal(err)
	}
	if decision["decision"] != "block" || !strings.Contains(decision["reason"], "use v2") {
		t.Fatalf("decision = %v", decision)
	}
	if s, _ := status.Read(key("api")); s.State != status.Working {
		t.Fatalf("state = %+v", s)
	}
	if inbox.Count(key("api")) != 0 {
		t.Fatal("message left in the inbox")
	}
	if Hook("stop", HookInput{}) != "" {
		t.Fatal("message delivered twice")
	}
}

func TestSendToIdleSessionTypesIt(t *testing.T) {
	f := setup(t)
	pane := f.Session(socket, "api", "cat")
	_ = status.Write(key("api"), status.Idle, pane)

	if err := f.o.Send("api", "hello there"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.out.String(), "delivered to api") {
		t.Fatalf("output = %q", f.out.String())
	}
	testenv.WaitFor(t, 2*time.Second, "pasted text", func() bool {
		return strings.Contains(testenv.Capture(f.srv, pane), `Message from session "user":`)
	})
	if inbox.Count(key("api")) != 0 {
		t.Fatal("delivered message left in the inbox")
	}
}

func TestSendToBusySessionQueues(t *testing.T) {
	f := setup(t)
	pane := f.Session(socket, "api", "cat")
	_ = status.Write(key("api"), status.Working, pane)

	if err := f.o.Send("api", "later"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.out.String(), "queued for api (it is working)") {
		t.Fatalf("output = %q", f.out.String())
	}
	if inbox.Count(key("api")) != 1 {
		t.Fatal("message not queued")
	}
	if strings.Contains(testenv.Capture(f.srv, pane), "later") {
		t.Fatal("typed into a busy Claude")
	}
}

func TestSendErrors(t *testing.T) {
	f := setup(t)
	if err := f.o.Send("ghost", "hi"); err == nil {
		t.Error("sent to a missing session")
	}
	f.Session(socket, "api", "")
	if err := f.o.Send("api", "  "); err == nil {
		t.Error("sent an empty message")
	}
}

func TestSpawnWorktreeAndReport(t *testing.T) {
	f := setup(t)
	leadPane := f.Session(socket, "lead", "cat")
	f.Inside(socket, leadPane)

	if _, err := f.o.Spawn(SpawnOpts{Repo: "api", Branch: "feat/x", Brief: "add the endpoint"}); err != nil {
		t.Fatal(err)
	}
	const child = "api/feat-x"
	if !f.srv.Sessions()[child] {
		t.Fatalf("no session %s; output:\n%s", child, f.out)
	}
	wt := filepath.Join(f.Home, "projects", "api.worktrees", "feat-x")
	if _, err := os.Stat(wt); err != nil {
		t.Fatalf("worktree: %v", err)
	}
	meta, ok := inbox.LoadMeta(key(child))
	if !ok || meta.Parent != key("lead") || meta.Branch != "feat/x" {
		t.Fatalf("meta = %+v, %v", meta, ok)
	}
	testenv.WaitFor(t, 3*time.Second, "claude to start on the brief", func() bool {
		runs := f.ClaudeRuns()
		return len(runs) == 1 && strings.Contains(runs[0], "add the endpoint") && strings.Contains(runs[0], `"lead"`)
	})
	if n := f.Notifications(); len(n) != 1 || !strings.Contains(n[0], "api/feat-x started") {
		t.Fatalf("notifications = %v", n)
	}

	// Spawning again sends the brief to the running session instead.
	f.out.Reset()
	if _, err := f.o.Spawn(SpawnOpts{Repo: "api", Branch: "feat/x", Brief: "also docs"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.out.String(), "already exists") || inbox.Count(key(child)) != 1 {
		t.Fatalf("second spawn: %q, inbox %d", f.out, inbox.Count(key(child)))
	}

	childPane, _ := f.srv.Output("display-message", "-p", "-t", "="+child+":ai", "#{pane_id}")
	f.Inside(socket, strings.TrimSpace(childPane))
	_ = status.Write(key("lead"), status.Working, leadPane)
	if err := f.o.Report("endpoint done"); err != nil {
		t.Fatal(err)
	}
	msgs := inbox.Take(key("lead"))
	if len(msgs) != 1 || msgs[0].From != child || msgs[0].Text != "endpoint done" {
		t.Fatalf("lead inbox = %+v", msgs)
	}
	if n := f.Notifications(); len(n) != 2 || !strings.Contains(n[1], child+" reported") {
		t.Fatalf("report notifications = %v", n)
	}
}

// A chat gets its name from Haiku after Claude starts, and tmux can rename
// any session: the child still finds its parent by the session's id.
func TestReportAfterParentRename(t *testing.T) {
	f := setup(t)
	leadPane := f.Session(socket, "chat", "cat")
	f.Inside(socket, leadPane)
	if _, err := f.o.Spawn(SpawnOpts{Repo: "api", Branch: "feat/x", Brief: "add the endpoint"}); err != nil {
		t.Fatal(err)
	}
	if err := f.srv.Run("rename-session", "-t", "=chat", "tuna-panel"); err != nil {
		t.Fatal(err)
	}

	const child = "api/feat-x"
	childPane, _ := f.srv.Output("display-message", "-p", "-t", "="+child+":ai", "#{pane_id}")
	f.Inside(socket, strings.TrimSpace(childPane))
	_ = status.Write(key("tuna-panel"), status.Working, leadPane)
	if err := f.o.Report("endpoint done"); err != nil {
		t.Fatal(err)
	}
	if msgs := inbox.Take(key("tuna-panel")); len(msgs) != 1 || msgs[0].From != child {
		t.Fatalf("renamed parent's inbox = %+v", msgs)
	}

	f.out.Reset()
	if err := f.o.List(true); err != nil {
		t.Fatal(err)
	}
	var entries []Entry
	_ = json.Unmarshal(f.out.Bytes(), &entries)
	for _, e := range entries {
		if e.Session == child && e.Parent != "tuna-panel" {
			t.Fatalf("listed parent = %q", e.Parent)
		}
	}
}

func TestSpawnErrors(t *testing.T) {
	f := setup(t)
	for name, opts := range map[string]SpawnOpts{
		"empty brief":           {Repo: "api", Branch: "x"},
		"no branch":             {Repo: "api", Brief: "b"},
		"unknown repo":          {Repo: "nope", Here: true, Brief: "b"},
		"no repo, no directory": {Session: "s", Brief: "b"},
	} {
		if _, err := f.o.Spawn(opts); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if len(f.srv.Sessions()) != 0 {
		t.Errorf("sessions created: %v", f.srv.Sessions())
	}
}

func TestReportWithoutParent(t *testing.T) {
	f := setup(t)
	if err := f.o.Report("x"); err == nil {
		t.Error("report from outside any session")
	}
	f.Inside(socket, f.Session(socket, "api", ""))
	if err := f.o.Report("x"); err == nil || !strings.Contains(err.Error(), "was not spawned") {
		t.Errorf("report without parent: %v", err)
	}
}

func TestList(t *testing.T) {
	f := setup(t)
	f.Session(socket, "api", "")
	_ = status.Write(key("api"), status.Waiting, "")

	if err := f.o.List(true); err != nil {
		t.Fatal(err)
	}
	var entries []Entry
	if err := json.Unmarshal(f.out.Bytes(), &entries); err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries = %+v", entries)
	}
	e := entries[0]
	if e.Session != "api" || !e.Main || !e.Running || e.State != status.Waiting || e.Account != "me" || e.Branch != "main" {
		t.Fatalf("entry = %+v", e)
	}
}

func TestNoticeFromRoutineSession(t *testing.T) {
	f := setup(t)
	f.Inside(socket, f.Session(socket, "routine/deps", ""))
	_ = inbox.SaveMeta(key("routine/deps"), inbox.Meta{Routine: "deps"})
	if err := f.o.Notice("3 outdated", "- lipgloss\n- toml"); err != nil {
		t.Fatal(err)
	}
	all := notice.List()
	if len(all) != 1 {
		t.Fatalf("notices = %+v", all)
	}
	if n := all[0]; n.Title != "3 outdated" || n.Session != "routine/deps" || n.Routine != "deps" || n.Read {
		t.Errorf("notice = %+v", n)
	}
	if err := f.o.Notice(" ", ""); err == nil {
		t.Error("posted an empty notice")
	}
}

func TestSpawnModel(t *testing.T) {
	f := setup(t)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	f.o.Cfg.Agents = []config.Agent{{Name: "reviewer", Prompt: "You review code.", Model: "opus", Dir: filepath.Join(f.Home, "chats")}}
	f.Inside(socket, f.Session(socket, "lead", "cat"))
	if _, err := f.o.Spawn(SpawnOpts{Session: "quick", Dir: f.Home, Model: "haiku", Brief: "quick task"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.o.Spawn(SpawnOpts{Agent: "reviewer", Model: "sonnet", Brief: "review task"}); err != nil {
		t.Fatal(err)
	}
	if meta, _ := inbox.LoadMeta(key("quick")); meta.Model != "haiku" {
		t.Errorf("meta = %+v", meta)
	}
	run := func(text string) string {
		for _, r := range f.ClaudeRuns() {
			if strings.Contains(r, text) {
				return r
			}
		}
		return ""
	}
	testenv.WaitFor(t, 3*time.Second, "the Claudes to start", func() bool { return len(f.ClaudeRuns()) == 3 })
	if r := run("quick task"); !strings.Contains(r, "--model haiku") {
		t.Errorf("plain spawn run = %q", r)
	}
	if r := run("review task"); !strings.Contains(r, "--model sonnet") || strings.Contains(r, "--model opus") {
		t.Errorf("agent task run = %q", r)
	}
}

func TestSpawnAgentTask(t *testing.T) {
	f := setup(t)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	f.o.Cfg.Agents = []config.Agent{{Name: "reviewer", Prompt: "You review code.\nBe strict.", Model: "opus", Dir: filepath.Join(f.Home, "chats")}}
	leadPane := f.Session(socket, "lead", "cat")
	f.Inside(socket, leadPane)

	if _, err := f.o.Spawn(SpawnOpts{Agent: "nope", Brief: "x"}); err == nil || !strings.Contains(err.Error(), "reviewer") {
		t.Fatalf("unknown agent: %v", err)
	}
	if _, err := f.o.Spawn(SpawnOpts{Agent: "reviewer", Brief: "review feat/x"}); err != nil {
		t.Fatal(err)
	}
	const chat, task = "agent/reviewer", "agent/reviewer/lead"
	sessions := f.srv.Sessions()
	if !sessions[chat] || !sessions[task] {
		t.Fatalf("sessions = %v; output:\n%s", sessions, f.out)
	}
	paths := f.srv.SessionPaths()
	if paths[task] != paths["lead"] || paths[chat] != filepath.Join(f.Home, "chats") {
		t.Errorf("task dir = %q (caller's %q), chat dir = %q", paths[task], paths["lead"], paths[chat])
	}
	meta, _ := inbox.LoadMeta(key(task))
	if meta.Agent != "reviewer" || meta.Parent != key(chat) || meta.ReplyTo != key("lead") {
		t.Fatalf("task meta = %+v", meta)
	}
	if meta, _ := inbox.LoadMeta(key(chat)); meta.Agent != "reviewer" {
		t.Fatalf("chat meta = %+v", meta)
	}
	testenv.WaitFor(t, 3*time.Second, "both Claudes to start as the agent", func() bool {
		runs := f.ClaudeRuns()
		if len(runs) != 2 {
			return false
		}
		for _, r := range runs {
			if !strings.Contains(r, "--append-system-prompt You review code.\nBe strict.") || !strings.Contains(r, "--model opus") {
				return false
			}
		}
		all := strings.Join(runs, "\n")
		return strings.Contains(all, "review feat/x") && strings.Contains(all, "orchard send lead")
	})

	// The task replies to the session that asked, which hears about it.
	taskPane, _ := f.srv.Output("display-message", "-p", "-t", "="+task+":ai", "#{pane_id}")
	f.Inside(socket, strings.TrimSpace(taskPane))
	_ = status.Write(key("lead"), status.Working, leadPane)
	if err := f.o.Send("lead", "looks good"); err != nil {
		t.Fatal(err)
	}
	if msgs := inbox.Take(key("lead")); len(msgs) != 1 || msgs[0].From != task {
		t.Fatalf("lead inbox = %+v", msgs)
	}
	if n := f.Notifications(); len(n) == 0 || !strings.Contains(n[len(n)-1], task) {
		t.Fatalf("notifications = %v", n)
	}
}

// A child that stops on an API error never reports: whoever it works for
// hears about it, with how to retry.
func TestHookFailedTellsRequester(t *testing.T) {
	f := setup(t)
	f.Session(socket, "lead", "cat")
	f.Session(socket, "agent/reviewer", "cat")
	f.Session(socket, "asker", "cat")
	_ = status.Write(key("lead"), status.Working, "")
	_ = status.Write(key("asker"), status.Working, "")
	f.Inside(socket, f.Session(socket, "child", ""))
	_ = inbox.SaveMeta(key("child"), inbox.Meta{Parent: key("lead")})

	Hook("failed", HookInput{Error: "rate_limit"})
	msgs := inbox.Take(key("lead"))
	if len(msgs) != 1 || msgs[0].From != "child" || !strings.Contains(msgs[0].Text, "rate_limit") || !strings.Contains(msgs[0].Text, `orchard send 'child' "continue"`) {
		t.Fatalf("lead inbox = %+v", msgs)
	}

	// An agent's task tells whoever sent it, not the agent's chat.
	f.Inside(socket, f.Session(socket, "agent/reviewer/asker", ""))
	_ = inbox.SaveMeta(key("agent/reviewer/asker"), inbox.Meta{Parent: key("agent/reviewer"), ReplyTo: key("asker"), Agent: "reviewer"})
	Hook("failed", HookInput{Error: "server_error"})
	if n := inbox.Count(key("asker")); n != 1 || inbox.Count(key("agent/reviewer")) != 0 {
		t.Fatalf("asker inbox %d, chat inbox %d", n, inbox.Count(key("agent/reviewer")))
	}
}

// A conversation sent to the background runs without $TMUX: the hook finds
// its session through the conversation it was forked from.
func TestHookSessionBackground(t *testing.T) {
	f := setup(t)
	f.Session(socket, "api", "")
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	_ = status.Save(key("api"), status.State{State: status.Working, Pane: "%9", Claude: "old"})
	// Stands in for Claude's background process, forked with --resume.
	cmd := exec.Command("sh", "-c", "sleep 30; :", "--resume", "/x/projects/old.jsonl")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })

	testenv.WaitFor(t, 5*time.Second, "the process to start", func() bool {
		return slices.Contains(tmux.ProcArgs(cmd.Process.Pid), "--resume")
	})
	sock, session, pane, ok := hookSession("new", cmd.Process.Pid)
	if !ok || sock != socket || session != "api" || pane != "%9" {
		t.Fatalf("hookSession = %q %q %q %v", sock, session, pane, ok)
	}
	// Once recorded, the new id finds it on its own.
	_ = status.Save(key("api"), status.State{State: status.Idle, Pane: "%9", Claude: "new"})
	if _, session, _, ok := hookSession("new", os.Getpid()); !ok || session != "api" {
		t.Errorf("by its own id: %q %v", session, ok)
	}
	if _, _, _, ok := hookSession("unknown", os.Getpid()); ok {
		t.Error("found a session for a conversation no session ran")
	}
}
