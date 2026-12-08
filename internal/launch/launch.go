// Package launch creates (or reattaches to) the outer tmux session that holds
// the sidebar next to a client of the inner work server.
package launch

import (
	_ "embed"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"orchard/internal/config"
	"orchard/internal/routine"
	"orchard/internal/status"
	"orchard/internal/tmux"
	"orchard/internal/workspace"
)

const (
	OuterSocket  = tmux.OuterSocket
	OuterSession = "orchard"
	homeSession  = "home"
)

//go:embed outer.tmux.conf
var defaultOuterConf []byte

// outerConf prefers ~/.config/orchard/outer.tmux.conf so the layout can be
// tweaked without rebuilding.
func outerConf() (string, error) {
	custom := filepath.Join(filepath.Dir(config.Path()), "outer.tmux.conf")
	if _, err := os.Stat(custom); err == nil {
		return custom, nil
	}
	if err := os.MkdirAll(status.Dir(), 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(status.Dir(), "outer.tmux.conf")
	return path, os.WriteFile(path, defaultOuterConf, 0o600)
}

func Run(cfg *config.Config) error {
	if os.Getenv("TMUX") != "" {
		return fmt.Errorf("already inside tmux; run orchard from a plain terminal")
	}
	if err := checkDependencies(); err != nil {
		return err
	}
	if err := routine.StartDaemon(cfg); err != nil {
		fmt.Fprintln(os.Stderr, "orchard: starting the routine scheduler:", err)
	}
	outer := tmux.Server{Socket: OuterSocket}
	roles := paneRoles(outer)
	if outer.Sessions()[OuterSession] && !(roles["sidebar"] != "" && roles["work"] != "") {
		_ = outer.Run("kill-session", "-t", "="+OuterSession)
	}
	if !outer.Sessions()[OuterSession] {
		if err := create(cfg, outer); err != nil {
			return err
		}
	} else if conf, err := outerConf(); err == nil {
		// Reattaching: apply key/option/hook changes from a newer build.
		_ = outer.Run("source-file", conf)
		if exe, err := os.Executable(); err == nil {
			_ = setHooks(outer.Run, exe)
			if roles["rightbar"] == "" {
				_ = addRightbar(cfg, outer, exe, roles["work"])
			}
		}
	}
	bin, err := exec.LookPath("tmux")
	if err != nil {
		return err
	}
	return syscall.Exec(bin, []string{"tmux", "-L", OuterSocket, "attach", "-t", "=" + OuterSession}, os.Environ())
}

// paneRoles maps each role (see tmux.RoleOption) to its pane id. A pane
// disappears when its program exits, so a missing role means a broken layout.
func paneRoles(outer tmux.Server) map[string]string {
	out, _ := outer.Output("list-panes", "-t", "="+OuterSession+":0", "-F", "#{pane_id}\t#{"+tmux.RoleOption+"}")
	roles := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if id, role, ok := strings.Cut(line, "\t"); ok && role != "" {
			roles[role] = id
		}
	}
	return roles
}

// Reload moves a running layout to the binary at exe (just rebuilt): the
// sidebar and rightbar restart in place, the outer config and hooks are
// re-applied. The work pane, and so every session, is left alone.
func Reload(exe string) error {
	outer := tmux.Server{Socket: OuterSocket}
	if !outer.Sessions()[OuterSession] {
		return nil
	}
	if conf, err := outerConf(); err == nil {
		_ = outer.Run("source-file", conf)
	}
	if err := setHooks(outer.Run, exe); err != nil {
		return err
	}
	roles := paneRoles(outer)
	for _, role := range []string{"sidebar", "rightbar"} {
		if id := roles[role]; id != "" {
			cmd := map[string]string{"sidebar": "ui", "rightbar": "rightbar"}[role]
			if err := outer.Run("respawn-pane", "-k", "-t", id, "'"+exe+"' "+cmd); err != nil {
				return err
			}
		}
	}
	return nil
}

func addRightbar(cfg *config.Config, outer tmux.Server, exe, workPane string) error {
	id, err := outer.Output("split-window", "-h", "-d", "-P", "-F", "#{pane_id}", "-t", workPane,
		"-l", strconv.Itoa(cfg.RightbarWidth), "'"+exe+"' rightbar")
	if err != nil {
		return err
	}
	return outer.Run("set-option", "-p", "-t", strings.TrimSpace(id), tmux.RoleOption, "rightbar")
}

func create(cfg *config.Config, outer tmux.Server) error {
	inner := tmux.Server{Socket: cfg.Socket}
	if len(inner.Sessions()) == 0 {
		home, _ := os.UserHomeDir()
		if err := inner.NewSession("-d", "-s", homeSession, "-c", home); err != nil {
			return err
		}
		// A fresh work server: bring back what the last one ran.
		if _, err := workspace.Restore(cfg, inner); err != nil {
			fmt.Fprintln(os.Stderr, "orchard: restoring sessions:", err)
		}
	}
	// Killing the session the inner client shows must not detach it, or the
	// work pane would exit.
	_ = inner.Run("set", "-g", "detach-on-destroy", "off")
	_ = inner.Run("set", "-as", "terminal-features", ",tmux-256color:RGB")

	conf, err := outerConf()
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	width := strconv.Itoa(SidebarWidth(cfg))
	sidebar := "'" + exe + "' ui"
	work := "TMUX= exec tmux -L '" + cfg.Socket + "' attach"

	steps := [][]string{
		{"-f", conf, "new-session", "-d", "-s", OuterSession, "-n", "orchard", sidebar},
		{"split-window", "-h", "-t", OuterSession + ":0.0", work},
		{"set-option", "-p", "-t", OuterSession + ":0.0", tmux.RoleOption, "sidebar"},
		{"set-option", "-p", "-t", OuterSession + ":0.1", tmux.RoleOption, "work"},
		{"resize-pane", "-t", OuterSession + ":0.0", "-x", width},
		{"set", "-g", "remain-on-exit", "off"},
		{"select-pane", "-t", OuterSession + ":0.0"},
	}
	for _, args := range steps {
		if err := outer.Run(args...); err != nil {
			return fmt.Errorf("tmux %v: %w", args, err)
		}
	}
	if err := addRightbar(cfg, outer, exe, OuterSession+":0.1"); err != nil {
		return err
	}
	return setHooks(outer.Run, exe)
}
