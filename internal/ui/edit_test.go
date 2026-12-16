package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestEdit(t *testing.T) {
	type key = tea.KeyMsg
	runes := func(s string) key { return key{Type: tea.KeyRunes, Runes: []rune(s)} }
	alt := func(k key) key { k.Alt = true; return k }
	// | marks the cursor.
	for _, c := range []struct {
		before string
		keys   []key
		after  string
	}{
		{"fix |", []key{runes("bug")}, "fix bug|"},
		{"fix the| login", []key{alt(key{Type: tea.KeyLeft})}, "fix |the login"},
		{"fix |the login", []key{{Type: tea.KeyCtrlRight}}, "fix the| login"},
		{"fix the login|", []key{alt(runes("b")), alt(runes("b"))}, "fix |the login"},
		{"|fix the", []key{alt(runes("f"))}, "fix| the"},
		{"fix the login|", []key{{Type: tea.KeyCtrlW}}, "fix the |"},
		{"fix the login|", []key{alt(key{Type: tea.KeyBackspace})}, "fix the |"},
		{"fix |the login", []key{alt(runes("d"))}, "fix | login"},
		{"fix |the", []key{{Type: tea.KeyCtrlU}}, "|the"},
		{"fix |the", []key{{Type: tea.KeyCtrlK}}, "fix |"},
		{"fix |the", []key{{Type: tea.KeyCtrlA}, runes("> ")}, "> |fix the"},
		{"f|ix", []key{{Type: tea.KeyEnd}, {Type: tea.KeyBackspace}}, "fi|"},
		{"f|ix", []key{{Type: tea.KeyDelete}}, "f|x"},
		{"ação| é", []key{{Type: tea.KeyLeft}, {Type: tea.KeyBackspace}}, "aç|o é"},
		{"|", []key{{Type: tea.KeyRunes, Runes: []rune("line one\nline two"), Paste: true}}, "line one line two|"},
	} {
		i := strings.Index(c.before, "|")
		s, back := c.before[:i]+c.before[i+1:], len([]rune(c.before[i+1:]))
		for _, k := range c.keys {
			var ok bool
			if s, back, ok = edit(s, back, k); !ok {
				t.Fatalf("%q: %v not an editing key", c.before, k)
			}
		}
		r := []rune(s)
		if got := string(r[:len(r)-back]) + "|" + string(r[len(r)-back:]); got != c.after {
			t.Errorf("%q + %v = %q, want %q", c.before, c.keys, got, c.after)
		}
	}
	if _, _, ok := edit("x", 0, key{Type: tea.KeyUp}); ok {
		t.Error("up taken as an editing key")
	}
}

func TestEditLines(t *testing.T) {
	plain := func(lines []string) string { return stripANSI(strings.Join(lines, "|")) }
	if got := plain(editLines("> ", "abcdefgh", 0, 6, 5)); got != "> abcd|  efgh|   " {
		t.Errorf("wrapped = %q", got)
	}
	if got := plain(editLines("> ", "ab cdef gh", 0, 7, 5)); got != "> ab |  cdef |  gh " {
		t.Errorf("word wrapped = %q", got)
	}
	// Long text keeps the cursor's line in view, the prefix on top.
	if got := plain(editLines("> ", "abcdefghijkl", 0, 6, 2)); got != "> ijkl|   " {
		t.Errorf("scrolled to the end = %q", got)
	}
	if got := plain(editLines("> ", "abcdefghijkl", 12, 6, 2)); got != "> abcd|  efgh" {
		t.Errorf("cursor at the start = %q", got)
	}
}
