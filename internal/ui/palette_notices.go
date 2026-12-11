package ui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"orchard/internal/notice"
)

// noticesCommand opens the notifications menu, with the unread count.
func (p *Palette) noticesCommand() paletteItem {
	label, style := "Notifications", dimStyle
	if unread := countUnread(p.notices); unread > 0 {
		label, style = fmt.Sprintf("Notifications (%d new)", unread), primaryStyle
	}
	return paletteItem{name: label, glyph: style.Render("›"), style: style, act: p.showNotices}
}

func countUnread(all []notice.Notice) int {
	n := 0
	for _, it := range all {
		if !it.Read {
			n++
		}
	}
	return n
}

// showNotices lists the notifications, newest first, after the commands
// that tidy them up; enter opens one.
func (p *Palette) showNotices() tea.Cmd {
	p.notices = notice.List()
	var items []paletteItem
	tidy := func(name string, do func() error) {
		items = append(items, paletteItem{name: name, glyph: dimStyle.Render("›"), pinned: true, act: func() tea.Cmd {
			if err := do(); err != nil {
				p.msg = "error: " + err.Error()
			}
			return p.showNotices()
		}})
	}
	if unread := countUnread(p.notices); unread > 0 {
		tidy("Mark all read", notice.MarkAllRead)
	}
	if read := len(p.notices) - countUnread(p.notices); read > 0 {
		tidy(fmt.Sprintf("Delete read (%d)", read), notice.RemoveRead)
	}
	for _, n := range p.notices {
		it := paletteItem{name: n.Title, detail: n.From(), hint: noticeTime(n.Time, time.Now()),
			glyph: dimStyle.Render("·"), act: func() tea.Cmd { return p.showNotice(n) }}
		if !n.Read {
			it.glyph, it.style = primaryStyle.Render("●"), primaryStyle
		}
		items = append(items, it)
	}
	if len(p.notices) == 0 {
		items = append(items, paletteItem{name: "no notifications", glyph: dimStyle.Render("·")})
	}
	return p.pick("notifications", items)
}

// showNotice marks n read and shows its actions, then its body; esc goes
// back to the list.
func (p *Palette) showNotice(n notice.Notice) tea.Cmd {
	if !n.Read {
		_ = notice.MarkRead(n.ID)
	}
	action := func(name string, act func() tea.Cmd) paletteItem {
		return paletteItem{name: name, glyph: primaryStyle.Render("›"), style: primaryStyle, act: act}
	}
	var items []paletteItem
	if n.Log != "" {
		items = append(items, action("Open output", func() tea.Cmd {
			return p.edit(n.Log, func(err error) tea.Msg { return doneMsg{err: err} })
		}))
	}
	if n.Session != "" && p.sessions[n.Session] {
		items = append(items, action("Go to "+n.Session, func() tea.Cmd { return p.switchTo(n.Session) }))
	}
	items = append(items, paletteItem{name: "Delete", glyph: dangerStyle.Render("›"), style: dangerStyle, act: func() tea.Cmd {
		if err := notice.Remove(n.ID); err != nil {
			p.msg = "error: " + err.Error()
		}
		return p.showNotices()
	}})
	body := []string{n.From() + " · " + n.Time.Format("Mon 2006-01-02 15:04")}
	if n.Body != "" {
		body = append(body, "")
		body = append(body, wrap(n.Body, max(p.width-8, 20))...)
	}
	for i, line := range body {
		it := paletteItem{name: line}
		if i == 0 {
			it.section, it.style = "Details", dimStyle
		}
		items = append(items, it)
	}
	p.pick(n.Title, items)
	p.subBack = p.showNotices
	return nil
}

// noticeTime is a short time: the hour today, else the day too.
func noticeTime(t, now time.Time) string {
	if y, m, d := t.Date(); y == now.Year() && m == now.Month() && d == now.Day() {
		return t.Format("15:04")
	}
	return t.Format("Mon 01-02 15:04")
}

// wrap breaks text into lines of at most width runes, at spaces when it
// can, keeping its own line breaks; continued list items line up after
// their bullet.
func wrap(text string, width int) []string {
	var lines []string
	for _, para := range strings.Split(strings.ReplaceAll(text, "\t", "    "), "\n") {
		para = strings.TrimRight(para, " ")
		indent := para[:len(para)-len(strings.TrimLeft(para, " "))]
		if rest := para[len(indent):]; strings.HasPrefix(rest, "- ") || strings.HasPrefix(rest, "* ") {
			indent += "  "
		}
		if len(indent) > width/2 {
			indent = ""
		}
		for len([]rune(para)) > width {
			r := []rune(para)
			cut := strings.LastIndex(string(r[:width+1]), " ")
			if cut <= len(indent) {
				cut = len(string(r[:width]))
			}
			lines = append(lines, para[:cut])
			para = indent + strings.TrimLeft(para[cut:], " ")
		}
		lines = append(lines, para)
	}
	return lines
}
