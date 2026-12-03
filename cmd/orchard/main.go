package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"orchard/internal/config"
	"orchard/internal/delegate"
	"orchard/internal/hooks"
	"orchard/internal/launch"
	"orchard/internal/ui"
)

const usage = `orchard — tmux project/worktree sidebar

  orchard                  open (or reattach to) the sidebar layout
  orchard ui               run only the sidebar TUI
  orchard rightbar         run only the right pane (open PRs, ports)
  orchard install          set up every configured CLAUDE_CONFIG_DIR: status hooks,
                           allow rules for the agent commands, orchard-delegate skill
  orchard uninstall        remove all of that again

For agents (work across repos by delegating):
  orchard list [--json]                     repos, worktrees, sessions and Claude status
  orchard spawn <repo> --branch <b> --brief <text>
                                            new worktree + session, Claude starts on the brief
  orchard spawn <repo> --here --brief <text>
                                            same, in the repo's main checkout
  orchard send <session> <text>             message a session (delivered when its Claude is free)
  orchard report <text>                     message the session that spawned this one
  --brief - / text - reads from stdin; --brief-file <path> reads a file.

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
			fmt.Print(delegate.Hook(args[1]))
		}
		return nil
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
		rest, err := parse(fs, args[1:])
		if err != nil {
			return err
		}
		if len(rest) != 1 {
			return fmt.Errorf("usage: orchard spawn <repo> (--branch <b> | --here) --brief <text>")
		}
		text, err := readText(*brief, *briefFile)
		if err != nil {
			return err
		}
		return agents.Spawn(delegate.SpawnOpts{Repo: rest[0], Branch: *branch, Here: *here, Brief: text})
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
	case "":
		return launch.Run(cfg)
	case "ui":
		return ui.Run(cfg)
	case "rightbar":
		return ui.RunRightbar(cfg)
	case "sidebar-width":
		if len(args) == 2 && args[1] == "save" {
			return launch.SaveWidth()
		}
		return launch.RestoreWidth(cfg)
	case "install", "install-hooks", "uninstall", "remove-hooks":
		return install(cfg, cmd == "uninstall" || cmd == "remove-hooks")
	case "-h", "--help", "help":
		fmt.Print(usage)
		return nil
	}
	fmt.Fprint(os.Stderr, usage)
	return fmt.Errorf("unknown command %q", cmd)
}

func install(cfg *config.Config, remove bool) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	exe, _ = filepath.EvalSymlinks(exe)

	dirs := map[string]bool{}
	for _, a := range cfg.Accounts {
		dirs[a.Dir] = true
	}
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		dirs[config.Expand(d)] = true
	}
	verb := "installed"
	if remove {
		verb = "removed"
	}
	for dir := range dirs {
		if err := hooks.Install(dir, exe, remove); err != nil {
			return fmt.Errorf("%s: %w", dir, err)
		}
		if err := hooks.InstallSkill(dir, remove); err != nil {
			return fmt.Errorf("%s: %w", dir, err)
		}
		fmt.Printf("%s hooks, allow rules and orchard-delegate skill in %s\n", verb, dir)
	}
	return nil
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
