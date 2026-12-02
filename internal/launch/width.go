package launch

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"orchard/internal/config"
)

// The sidebar width survives terminal resizes and restarts. It is saved only
// on deliberate resizes (border drag in outer.tmux.conf, `<`/`>` in the UI),
// never from hooks: unzooming after a terminal resize also fires resize
// hooks, with a proportionally scaled width that must not be remembered.
// `orchard sidebar-width restore` runs after window/client resizes.

func widthFile() string {
	dir := os.Getenv("XDG_STATE_HOME")
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(dir, "orchard", "sidebar-width")
}

// SidebarWidth is the last width the user chose, or the configured default.
func SidebarWidth(cfg *config.Config) int {
	data, err := os.ReadFile(widthFile())
	if w, convErr := strconv.Atoi(strings.TrimSpace(string(data))); err == nil && convErr == nil && w > 0 {
		return w
	}
	return cfg.SidebarWidth
}

// sidebarPane returns the sidebar's width and whether the window is zoomed
// (sidebar hidden). Runs inside the outer tmux via $TMUX.
func sidebarPane() (width int, zoomed bool, ok bool) {
	out, err := exec.Command("tmux", "display-message", "-p", "-t", OuterSession+":0.0",
		"#{pane_width} #{window_zoomed_flag}").Output()
	if err != nil {
		return 0, false, false
	}
	w, z, _ := strings.Cut(strings.TrimSpace(string(out)), " ")
	width, err = strconv.Atoi(w)
	return width, z == "1", err == nil
}

func SaveWidth() error {
	width, zoomed, ok := sidebarPane()
	if !ok || zoomed {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(widthFile()), 0o755); err != nil {
		return err
	}
	return os.WriteFile(widthFile(), []byte(strconv.Itoa(width)+"\n"), 0o644)
}

func RestoreWidth(cfg *config.Config) error {
	width, zoomed, ok := sidebarPane()
	want := SidebarWidth(cfg)
	if !ok || zoomed || width == want {
		return nil
	}
	// resize-pane would unzoom, hence the zoomed check above.
	return exec.Command("tmux", "resize-pane", "-t", OuterSession+":0.0", "-x", strconv.Itoa(want)).Run()
}

// setHooks (re)installs the width hooks; also run on reattach so sessions
// created by older builds pick up changes. @orchard-exe lets outer.tmux.conf
// call back into this binary.
func setHooks(run func(...string) error, exe string) error {
	restore := "run-shell -b \"'" + exe + "' sidebar-width restore\""
	for _, h := range [][]string{
		{"set", "-g", "@orchard-exe", "'" + exe + "'"},
		{"set-hook", "-gu", "after-resize-pane"},
		{"set-hook", "-g", "client-attached", restore},
		{"set-hook", "-g", "client-resized", restore},
		{"set-hook", "-g", "window-resized", restore},
	} {
		if err := run(h...); err != nil {
			return err
		}
	}
	return nil
}
