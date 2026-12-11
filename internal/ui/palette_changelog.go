package ui

import (
	"fmt"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"orchard/internal/selfupdate"
)

// historyLen is how many commits "Orchard changelog" lists.
const historyLen = 300

// showChangelog lists the commits an update pulled, newest first, by day.
func (p *Palette) showChangelog(commits []selfupdate.Commit) tea.Cmd {
	label := fmt.Sprintf("orchard: %d new commits", len(commits))
	items := p.commitItems(commits, nil, func() tea.Cmd { return p.showChangelog(commits) })
	if len(items) == 0 {
		items = append(items, paletteItem{name: "no new commits in the last update", glyph: dimStyle.Render("•")})
	}
	return p.pick(label, items)
}

// showHistory lists the clone's commits by day, marking the ones the last
// update pulled.
func (p *Palette) showHistory() tea.Cmd {
	commits, err := selfupdate.History(historyLen)
	if err != nil && len(commits) == 0 {
		p.msg = "error: " + err.Error()
		return nil
	}
	pulled := map[string]bool{}
	for _, c := range selfupdate.Load().Commits {
		pulled[c.Hash] = true
	}
	return p.pick("orchard changelog", p.commitItems(commits, pulled, p.showHistory))
}

// commitItems lists commits under a header per day; enter shows a commit's
// whole message, and esc there runs back. Commits in fresh are marked new.
func (p *Palette) commitItems(commits []selfupdate.Commit, fresh map[string]bool, back func() tea.Cmd) []paletteItem {
	now := time.Now()
	var items []paletteItem
	day := ""
	for _, c := range commits {
		// The hash goes with the hint: as a detail column it would cut
		// subjects to two fifths of the width.
		it := paletteItem{name: c.Subject, hint: c.Hash, glyph: dimStyle.Render("•"),
			act: func() tea.Cmd { return p.showCommit(c, back) }}
		if !c.Time.IsZero() {
			it.hint += "  " + c.Time.Format("15:04")
			if d := dayLabel(c.Time, now); d != day {
				it.section, day = d, d
			}
		}
		if fresh[c.Hash] {
			it.glyph, it.style = primaryStyle.Render("●"), primaryStyle
			it.hint = "new  " + it.hint
		}
		items = append(items, it)
	}
	return items
}

// showCommit shows a commit's whole message.
func (p *Palette) showCommit(c selfupdate.Commit, back func() tea.Cmd) tea.Cmd {
	msg, err := selfupdate.Message(c.Hash)
	if err != nil || msg == "" {
		msg = c.Subject
	}
	header := c.Hash
	if !c.Time.IsZero() {
		header += " · " + c.Time.Format("Mon 2006-01-02 15:04")
	}
	items := []paletteItem{{name: header, style: dimStyle}}
	for _, line := range wrap(msg, max(p.width-8, 20)) {
		items = append(items, paletteItem{name: line})
	}
	p.pick(c.Subject, items)
	p.subBack = back
	return nil
}

// dayLabel names t's day: today, yesterday, else weekday and date.
func dayLabel(t, now time.Time) string {
	switch {
	case sameDay(t, now):
		return "Today"
	case sameDay(t, now.AddDate(0, 0, -1)):
		return "Yesterday"
	case t.Year() == now.Year():
		return t.Format("Mon Jan 2")
	}
	return t.Format("Mon Jan 2, 2006")
}

func sameDay(a, b time.Time) bool {
	ay, am, ad := a.Date()
	by, bm, bd := b.Date()
	return ay == by && am == bm && ad == bd
}
