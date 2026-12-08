package launch

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"orchard/internal/config"
	"orchard/internal/testenv"
	"orchard/internal/tmux"
)

func TestSidebarWidth(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	cfg := &config.Config{SidebarWidth: 30}
	if w := SidebarWidth(cfg); w != 30 {
		t.Fatalf("default = %d", w)
	}
	for content, want := range map[string]int{"42\n": 42, "0\n": 30, "wide\n": 30, "-5": 30} {
		_ = os.MkdirAll(filepath.Dir(widthFile()), 0o755)
		_ = os.WriteFile(widthFile(), []byte(content), 0o644)
		if w := SidebarWidth(cfg); w != want {
			t.Errorf("file %q: width = %d, want %d", content, w, want)
		}
	}
}

func TestSetHooks(t *testing.T) {
	var calls []string
	err := setHooks(func(args ...string) error {
		calls = append(calls, strings.Join(args, " "))
		return nil
	}, "/bin/orchard")
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(calls, "\n")
	for _, want := range []string{
		"set -g @orchard-exe '/bin/orchard'",
		"set-hook -gu after-resize-pane",
		`set-hook -g client-resized run-shell -b "'/bin/orchard' sidebar-width restore"`,
	} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q in\n%s", want, all)
		}
	}
}

// outerLayout builds the outer session's three panes on an isolated server
// and makes this process look like it runs in the sidebar.
func outerLayout(t *testing.T) (tmux.Server, map[string]string) {
	e := testenv.New(t)
	outer := tmux.Server{Socket: OuterSocket}
	sidebar := e.Session(OuterSocket, OuterSession, "cat")
	panes := map[string]string{"sidebar": sidebar}
	left := sidebar
	for _, role := range []string{"work", "rightbar"} {
		id, err := outer.Output("split-window", "-h", "-d", "-P", "-F", "#{pane_id}", "-t", left, "cat")
		if err != nil {
			t.Fatal(err)
		}
		panes[role] = strings.TrimSpace(id)
		left = panes[role]
	}
	for role, id := range panes {
		if err := outer.Run("set-option", "-p", "-t", id, tmux.RoleOption, role); err != nil {
			t.Fatal(err)
		}
	}
	e.Inside(OuterSocket, sidebar)
	return outer, panes
}

func paneWidth(t *testing.T, outer tmux.Server, pane string) int {
	t.Helper()
	out, _ := outer.Output("display-message", "-p", "-t", pane, "#{pane_width}")
	w, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		t.Fatalf("width of %s: %q", pane, out)
	}
	return w
}

func TestPaneRoles(t *testing.T) {
	outer, panes := outerLayout(t)
	roles := paneRoles(outer)
	for role, id := range panes {
		if roles[role] != id {
			t.Errorf("roles[%s] = %q, want %q", role, roles[role], id)
		}
	}
}

func TestRestoreAndSaveWidth(t *testing.T) {
	outer, panes := outerLayout(t)
	cfg := &config.Config{SidebarWidth: 28, RightbarWidth: 35}

	if err := RestoreWidth(cfg); err != nil {
		t.Fatal(err)
	}
	if w := paneWidth(t, outer, panes["sidebar"]); w != 28 {
		t.Errorf("sidebar = %d, want 28", w)
	}
	if w := paneWidth(t, outer, panes["rightbar"]); w != 35 {
		t.Errorf("rightbar = %d, want 35", w)
	}

	_ = outer.Run("resize-pane", "-t", panes["sidebar"], "-x", "50")
	if err := SaveWidth(); err != nil {
		t.Fatal(err)
	}
	if w := SidebarWidth(cfg); w != 50 {
		t.Fatalf("saved width = %d", w)
	}

	// Zoomed (sidebar hidden): resizing would unzoom, so nothing changes.
	_ = outer.Run("resize-pane", "-Z", "-t", panes["work"])
	_ = os.WriteFile(widthFile(), []byte("20\n"), 0o644)
	if err := RestoreWidth(cfg); err != nil {
		t.Fatal(err)
	}
	if z, _ := outer.Output("display-message", "-p", "-t", panes["work"], "#{window_zoomed_flag}"); strings.TrimSpace(z) != "1" {
		t.Error("restore unzoomed the window")
	}
	if err := SaveWidth(); err != nil {
		t.Fatal(err)
	}
	if w := SidebarWidth(cfg); w != 20 {
		t.Errorf("save while zoomed overwrote the width: %d", w)
	}
}

func TestRunRefusesInsideTmux(t *testing.T) {
	t.Setenv("TMUX", "/tmp/tmux-1/default,1,0")
	if err := Run(&config.Config{}); err == nil || !strings.Contains(err.Error(), "already inside tmux") {
		t.Fatalf("Run = %v", err)
	}
}
