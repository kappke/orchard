package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"orchard/internal/config"
	"orchard/internal/delegate"
	"orchard/internal/hooks"
	"orchard/internal/launch"
	"orchard/internal/notice"
	"orchard/internal/routine"
	"orchard/internal/selfupdate"
	"orchard/internal/tmux"
	"orchard/internal/ui"
	"orchard/internal/workspace"
)

const usage = `orchard — tmux project/worktree sidebar

  orchard                  open (or reattach to) the sidebar layout
  orchard ui               run only the sidebar TUI
  orchard palette          Ctrl+P popup: jump to a session or worktree, start a
                           chat, or run a command (">")
  orchard palette changelog  the palette on what the last update pulled
  orchard palette notices    the palette on the notifications
  orchard install          set up every configured CLAUDE_CONFIG_DIR: status hooks,
                           allow rules for the agent commands, orchard-delegate skill
                           (orchard does this by itself on every start)
  orchard uninstall        remove all of that again
  orchard restore [<n>]    recreate the saved sessions missing from the work server,
                           resuming their Claude conversations (automatic when
                           orchard starts a fresh work server); <n> picks one of
                           the 3 earlier snapshots, kept each time sessions vanish
  orchard restore --list   the saved snapshots and their sessions
  orchard sleep <session>...  close sessions, keeping where they were and their Claude
                           conversation (listed dimmed in the sidebar; sleep_after
                           does it to trees left unused)
  orchard wake <session>   reopen a sleeping session and its sleeping tree, resuming
                           Claude (opening it from the sidebar or Ctrl+P does too)
  orchard update [<dir>]   git pull the clone orchard was built from and rebuild
                           it in place of this binary

For agents (work across repos by delegating):
  orchard list [--json]                     repos, worktrees, sessions and Claude status
  orchard spawn <repo> --branch <b> --brief <text>
                                            new worktree + session, Claude starts on the brief
  orchard spawn <repo> --here --brief <text>
                                            same, in the repo's main checkout
  orchard spawn --agent <name> --brief <text>
                                            send a task to an agent ([[agents]] in the config):
                                            session agent/<name>/<this session> in this folder,
                                            nested under the agent's chat (agent/<name>, always
                                            open), its prompt in the system prompt; it replies
                                            with orchard send. With <repo>: in that repo
  orchard agents [--json]                   the agents
  orchard send <session> <text>             message a session (delivered when its Claude is free)
  orchard report <text>                     message the session that spawned this one
  orchard notice <title> [--body <text>]    post to the notifications menu (routines post
                                            their results here)
  --brief - / text - / --body - read from stdin; --brief-file <path> reads a file.

Notifications (Ctrl+P > Notifications, N in the sidebar):
  orchard notices [--json]  list them, newest first

Routines ([[routines]] in the config: Claude sessions on a cron schedule):
  orchard routine list      schedules, next and last runs
  orchard routine run <name>
                            run one now; its session closes when Claude is done,
                            output saved under ~/.local/state/orchard/routines/
  orchard routine daemon    the scheduler (orchard starts it in the background;
                            logs to ~/.local/state/orchard/routines.log)

  orchard hook <event>     (called by Claude Code hooks) idle|working|waiting|stop|end
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "orchard:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	cmd := ""
	if len(args) > 0 {
		cmd = args[0]
	}

	// Hooks must stay fast and never fail Claude, so skip config loading.
	if cmd == "hook" {
		if len(args) == 2 {
			fmt.Print(delegate.Hook(args[1], delegate.ReadHookInput(os.Stdin)))
		}
		return nil
	}

	// Run detached by the Stop hook; needs no config.
	if cmd == "routine" && len(args) == 4 && args[1] == "reap" {
		return routine.Reap(args[2], args[3])
	}

	// Before the config loads, so a broken config can't block the fix.
	if cmd == "update" {
		if len(args) > 2 {
			return fmt.Errorf("usage: orchard update [<clone dir>]")
		}
		return selfupdate.Run(strings.Join(args[1:], ""), os.Stdout)
	}

	// First run: write the config with its defaults, so there is a file to
	// edit.
	if cmd == "" || cmd == "install" {
		if _, err := os.Stat(config.Path()); errors.Is(err, fs.ErrNotExist) {
			if err := config.EnsureFile(); err != nil {
				return err
			}
			fmt.Println("orchard: wrote", config.Path())
		}
	}

	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("%s: %w", config.Path(), err)
	}

	agents := delegate.New(cfg, os.Stdout)
	switch cmd {
	case "list":
		fs := flag.NewFlagSet("list", flag.ContinueOnError)
		asJSON := fs.Bool("json", false, "JSON output")
		if _, err := parse(fs, args[1:]); err != nil {
			return err
		}
		return agents.List(*asJSON)
	case "spawn":
		fs := flag.NewFlagSet("spawn", flag.ContinueOnError)
		branch := fs.String("branch", "", "branch for the new (or existing) worktree")
		here := fs.Bool("here", false, "use the repo's main checkout instead of a worktree")
		brief := fs.String("brief", "", "task for the new Claude session (- for stdin)")
		briefFile := fs.String("brief-file", "", "read the brief from a file")
		agent := fs.String("agent", "", "start Claude as this [[agents]] role")
		model := fs.String("model", "", "Claude model (alias like opus/sonnet/haiku or a full id); overrides the agent's")
		rest, err := parse(fs, args[1:])
		if err != nil {
			return err
		}
		if len(rest) > 1 || (len(rest) == 0 && *agent == "") {
			return fmt.Errorf("usage: orchard spawn <repo> (--branch <b> | --here) [--agent <name>] [--model <m>] --brief <text>\n       orchard spawn --agent <name> [--model <m>] --brief <text>")
		}
		text, err := readText(*brief, *briefFile)
		if err != nil {
			return err
		}
		opts := delegate.SpawnOpts{Branch: *branch, Here: *here, Brief: text, Agent: *agent, Model: *model}
		if len(rest) == 1 {
			opts.Repo = rest[0]
		}
		_, err = agents.Spawn(opts)
		return err
	case "agents":
		fs := flag.NewFlagSet("agents", flag.ContinueOnError)
		asJSON := fs.Bool("json", false, "JSON output")
		if _, err := parse(fs, args[1:]); err != nil {
			return err
		}
		return agents.Agents(*asJSON)
	case "send":
		if len(args) < 3 {
			return fmt.Errorf("usage: orchard send <session> <text>")
		}
		text, err := readText(strings.Join(args[2:], " "), "")
		if err != nil {
			return err
		}
		return agents.Send(args[1], text)
	case "report":
		if len(args) < 2 {
			return fmt.Errorf("usage: orchard report <text>")
		}
		text, err := readText(strings.Join(args[1:], " "), "")
		if err != nil {
			return err
		}
		return agents.Report(text)
	case "notice":
		fs := flag.NewFlagSet("notice", flag.ContinueOnError)
		body := fs.String("body", "", "details (- for stdin)")
		rest, err := parse(fs, args[1:])
		if err != nil {
			return err
		}
		if len(rest) == 0 {
			return fmt.Errorf("usage: orchard notice <title> [--body <text>]")
		}
		text, err := readText(*body, "")
		if err != nil {
			return err
		}
		return agents.Notice(strings.Join(rest, " "), text)
	case "notices":
		fs := flag.NewFlagSet("notices", flag.ContinueOnError)
		asJSON := fs.Bool("json", false, "JSON output")
		if _, err := parse(fs, args[1:]); err != nil {
			return err
		}
		return listNotices(*asJSON)
	case "routine", "routines":
		return routineCmd(cfg, args[1:])
	case "":
		// Keeps hooks, allow rules and the skill in place and pointing at this
		// binary; a failure here must not keep orchard from starting.
		if err := install(cfg, false, true); err != nil {
			fmt.Fprintln(os.Stderr, "orchard: install:", err)
		}
		return launch.Run(cfg)
	case "ui":
		return ui.Run(cfg)
	case "palette":
		return ui.RunPalette(cfg, strings.Join(args[1:], " "))
	case "chat-name":
		// Started detached by the palette for a new chat.
		if len(args) != 4 {
			return fmt.Errorf("usage: orchard chat-name <session> <account> <text>")
		}
		return workspace.RenameChat(cfg, args[1], args[2], args[3])
	case "restore":
		if len(args) == 2 && args[1] == "--list" {
			listSnapshots(cfg.Socket)
			return nil
		}
		n := 0
		if len(args) == 2 {
			n, err = strconv.Atoi(args[1])
		}
		if len(args) > 2 || err != nil || n < 0 || n > workspace.SnapshotBackups {
			return fmt.Errorf("usage: orchard restore [--list | <0-%d>]", workspace.SnapshotBackups)
		}
		restored, err := workspace.Restore(cfg, tmux.Server{Socket: cfg.Socket}, n)
		for _, name := range restored {
			fmt.Println("restored", name)
		}
		if err == nil && len(restored) == 0 {
			fmt.Println("nothing to restore")
		}
		return err
	case "sleep":
		if len(args) < 2 {
			return fmt.Errorf("usage: orchard sleep <session>...")
		}
		return workspace.Sleep(tmux.Server{Socket: cfg.Socket}, args[1:]...)
	case "wake":
		if len(args) != 2 {
			return fmt.Errorf("usage: orchard wake <session>")
		}
		woke, err := workspace.Wake(cfg, tmux.Server{Socket: cfg.Socket}, args[1])
		for _, name := range woke {
			fmt.Println("woke", name)
		}
		if err == nil && len(woke) == 0 {
			return fmt.Errorf("%s is not asleep", args[1])
		}
		return err
	case "sidebar-width":
		if len(args) == 2 && args[1] == "save" {
			return launch.SaveWidth()
		}
		return launch.RestoreWidth(cfg)
	case "install", "install-hooks", "uninstall", "remove-hooks":
		return install(cfg, cmd == "uninstall" || cmd == "remove-hooks", false)
	case "-h", "--help", "help":
		fmt.Print(usage)
		return nil
	}
	fmt.Fprint(os.Stderr, usage)
	return fmt.Errorf("unknown command %q", cmd)
}

func listNotices(asJSON bool) error {
	all := notice.List()
	if asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(all)
	}
	if len(all) == 0 {
		fmt.Println("no notifications")
	}
	for _, n := range all {
		mark := " "
		if !n.Read {
			mark = "●"
		}
		fmt.Printf("%s %s  %s  %s\n", mark, n.Time.Format("2006-01-02 15:04"), n.From(), n.Title)
	}
	return nil
}

func routineCmd(cfg *config.Config, args []string) error {
	sub := "list"
	if len(args) > 0 {
		sub = args[0]
	}
	switch {
	case sub == "list" && len(args) <= 1:
		return routine.List(cfg, os.Stdout)
	case sub == "run" && len(args) == 2:
		r, ok := cfg.Routine(args[1])
		if !ok {
			return fmt.Errorf("no routine %q (see `orchard routine list`)", args[1])
		}
		if err := routine.Validate(r); err != nil {
			return err
		}
		return routine.Run(cfg, os.Stdout, r, time.Now())
	case sub == "daemon" && len(args) == 1:
		return routine.Daemon(os.Stdout)
	}
	return fmt.Errorf("usage: orchard routine [list | run <name> | daemon]")
}

// accountDirs are the Claude config dirs install sets up: every account's,
// plus $CLAUDE_CONFIG_DIR.
func accountDirs(cfg *config.Config) map[string]bool {
	dirs := map[string]bool{}
	for _, a := range cfg.Accounts {
		dirs[a.Dir] = true
	}
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		dirs[config.Expand(d)] = true
	}
	return dirs
}

// install puts (or with remove, takes out) the hooks, allow rules and
// orchard-delegate skill in every account dir. auto is the run on each
// start: it only reports changes, and skips `go run` builds, whose binary
// is deleted on exit and would leave hooks pointing nowhere.
func install(cfg *config.Config, remove, auto bool) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	exe, _ = filepath.EvalSymlinks(exe)
	if auto && selfupdate.IsGoRun(exe) {
		return nil
	}

	verb := "installed"
	if remove {
		verb = "removed"
	}
	var errs []error
	for dir := range accountDirs(cfg) {
		hooksChanged, err := hooks.Install(dir, exe, remove)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", dir, err))
			continue
		}
		skillChanged, err := hooks.InstallSkill(dir, remove)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", dir, err))
			continue
		}
		switch {
		case hooksChanged || skillChanged:
			fmt.Printf("orchard: %s hooks, allow rules and orchard-delegate skill in %s\n", verb, dir)
		case !auto:
			fmt.Printf("orchard: hooks, allow rules and orchard-delegate skill already up to date in %s\n", dir)
		}
	}
	return errors.Join(errs...)
}

// parse accepts flags before and after positional arguments
// (`spawn web --branch x` as well as `spawn --branch x web`).
func parse(fs *flag.FlagSet, args []string) ([]string, error) {
	var rest []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return rest, nil
		}
		rest = append(rest, args[0])
		args = args[1:]
	}
}

// readText returns text, or stdin when text is "-", or the file's contents.
func readText(text, file string) (string, error) {
	if file != "" {
		data, err := os.ReadFile(file)
		return string(data), err
	}
	if text == "-" {
		data, err := io.ReadAll(os.Stdin)
		return string(data), err
	}
	return text, nil
}

func listSnapshots(socket string) {
	snaps := workspace.Snapshots(socket)
	if len(snaps) == 0 {
		fmt.Println("no snapshots")
	}
	for _, snap := range snaps {
		names := make([]string, len(snap.Sessions))
		for i, s := range snap.Sessions {
			names[i] = s.Name
		}
		fmt.Printf("%d  %s  %d sessions: %s\n", snap.N, snap.Saved.Format("2006-01-02 15:04"), len(names), strings.Join(names, ", "))
	}
}
