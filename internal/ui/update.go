package ui

import (
	"fmt"
	"os"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"orchard/internal/selfupdate"
	"orchard/internal/tmux"
	"orchard/internal/workspace"
)

var spinFrames = []string{"|", "/", "-", "\\"}

func spinner(i int) string { return spinFrames[i%len(spinFrames)] }

func spinTick() tea.Cmd {
	return tea.Tick(120*time.Millisecond, func(time.Time) tea.Msg { return spinMsg{} })
}

// updateWatch follows a detached `orchard update` for the sidebar footer: a
// spinner while it runs, then its outcome, once.
type updateWatch struct {
	running bool
	spin    int
	seen    time.Time // end of the last update reported
}

// Updates that ended just before start are reported too: the update
// restarts the bars right after it ends.
func newUpdateWatch() updateWatch { return updateWatch{seen: time.Now().Add(-30 * time.Second)} }

// check is called from a slow poll; it starts the spinner when an update
// is running.
func (u *updateWatch) check(msg *string) tea.Cmd {
	if u.running {
		return nil
	}
	return u.step(msg)
}

// step advances the spinner on each spinMsg, and puts the outcome in msg
// once the update ends.
func (u *updateWatch) step(msg *string) tea.Cmd {
	s := selfupdate.Load()
	if s.Phase == selfupdate.Running {
		u.running = true
		u.spin++
		return spinTick()
	}
	u.running = false
	if !s.Ended.After(u.seen) {
		return nil
	}
	u.seen = s.Ended
	switch {
	case s.Phase == selfupdate.Failed:
		*msg = "error: update: " + s.Err
	case len(s.Commits) == 0:
		*msg = "orchard updated (no new commits)"
	default:
		*msg = fmt.Sprintf("orchard updated: %d new commits", len(s.Commits))
		return showChangelog
	}
	return nil
}

// showChangelog opens the palette on the update's commits. When the palette
// that started the update is still open, tmux ignores this and the palette
// lists them itself.
func showChangelog() tea.Msg { return openPalette(ChangelogView) }

// openPalette opens the palette popup on one of its views.
func openPalette(view string) tea.Msg {
	exe, err := os.Executable()
	if err != nil {
		return nil
	}
	_ = tmux.Popup(workspace.ShellQuote(exe) + " palette " + view)
	return nil
}

// inBorder writes the spinner into the bottom border of b, the last box
// of a bar, while an update runs.
func (u *updateWatch) inBorder(b string, width int, focused bool) string {
	if !u.running {
		return b
	}
	return labelBottom(b, " "+spinner(u.spin)+" updating orchard… ", width, focused)
}

// labelBottom writes label into the bottom border of box b.
func labelBottom(b, label string, width int, focused bool) string {
	i := strings.LastIndex(b, "\n")
	if i < 0 {
		return b
	}
	style := borderStyle
	if focused {
		style = focusStyle
	}
	inner := max(width-2, 0)
	label = truncate(label, max(inner-1, 0))
	return b[:i+1] + style.Render("╰─") + label + style.Render(strings.Repeat("─", max(inner-1-lipgloss.Width(label), 0))+"╯")
}
