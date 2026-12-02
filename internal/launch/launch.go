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
	"orchard/internal/status"
	"orchard/internal/tmux"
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
	outer := tmux.Server{Socket: OuterSocket}
	if outer.Sessions()[OuterSession] && !intact(outer) {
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
		}
	}
	bin, err := exec.LookPath("tmux")
	if err != nil {
		return err
	}
	return syscall.Exec(bin, []string{"tmux", "-L", OuterSocket, "attach", "-t", "=" + OuterSession}, os.Environ())
}

// intact reports whether the outer session still has both panes; the sidebar
// pane disappears if `orchard ui` exits.
func intact(outer tmux.Server) bool {
	out, err := outer.Output("list-panes", "-t", "="+OuterSession+":0")
	return err == nil && strings.Count(out, "\n") == 1
}

func create(cfg *config.Config, outer tmux.Server) error {
	inner := tmux.Server{Socket: cfg.Socket}
	if len(inner.Sessions()) == 0 {
		home, _ := os.UserHomeDir()
		if err := inner.Run("new-session", "-d", "-s", homeSession, "-c", home); err != nil {
			return err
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
		{"resize-pane", "-t", OuterSession + ":0.0", "-x", width},
		{"set", "-g", "remain-on-exit", "off"},
		{"select-pane", "-t", OuterSession + ":0.0"},
	}
	for _, args := range steps {
		if err := outer.Run(args...); err != nil {
			return fmt.Errorf("tmux %v: %w", args, err)
		}
	}
	return setHooks(outer.Run, exe)
}
