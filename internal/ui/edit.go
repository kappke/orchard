package ui

import (
	"strings"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// edit applies a readline-style editing key to s, whose cursor sits back
// runes from the end (so code that replaces s keeps the cursor at its end).
// Reports whether k was an editing key. Pasted newlines and tabs become
// spaces: the text ends up on a shell command line.
//
//	←/→ ctrl+b/f         a character      alt+←/→ ctrl+←/→ alt+b/f  a word
//	home/end ctrl+a/e    the ends         backspace delete ctrl+d   a character
//	ctrl+w alt+backspace ctrl+h  word back alt+d alt+delete         word ahead
//	ctrl+u               to the start     ctrl+k                    to the end
func edit(s string, back int, k tea.KeyMsg) (string, int, bool) {
	r := []rune(s)
	pos := len(r) - min(max(back, 0), len(r))
	cut := func(from, to int) {
		r = append(r[:from:from], r[to:]...)
		pos = from
	}
	switch k.Type {
	case tea.KeyRunes, tea.KeySpace:
		if k.Alt && !k.Paste && len(k.Runes) == 1 {
			switch k.Runes[0] {
			case 'b':
				pos = wordLeft(r, pos)
			case 'f':
				pos = wordRight(r, pos)
			case 'd':
				cut(pos, wordRight(r, pos))
			default:
				return s, back, false
			}
			break
		}
		in := []rune(strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", " ").Replace(string(k.Runes)))
		r = append(r[:pos:pos], append(in, r[pos:]...)...)
		pos += len(in)
	case tea.KeyLeft:
		if k.Alt {
			pos = wordLeft(r, pos)
		} else {
			pos = max(pos-1, 0)
		}
	case tea.KeyRight:
		if k.Alt {
			pos = wordRight(r, pos)
		} else {
			pos = min(pos+1, len(r))
		}
	case tea.KeyCtrlB:
		pos = max(pos-1, 0)
	case tea.KeyCtrlF:
		pos = min(pos+1, len(r))
	case tea.KeyCtrlLeft:
		pos = wordLeft(r, pos)
	case tea.KeyCtrlRight:
		pos = wordRight(r, pos)
	case tea.KeyHome, tea.KeyCtrlA, tea.KeyCtrlHome:
		pos = 0
	case tea.KeyEnd, tea.KeyCtrlE, tea.KeyCtrlEnd:
		pos = len(r)
	case tea.KeyBackspace:
		if k.Alt {
			cut(wordLeft(r, pos), pos)
		} else if pos > 0 {
			cut(pos-1, pos)
		}
	// Most terminals send ctrl+backspace as ctrl+h.
	case tea.KeyCtrlW, tea.KeyCtrlH:
		cut(wordLeft(r, pos), pos)
	case tea.KeyDelete:
		if k.Alt {
			cut(pos, wordRight(r, pos))
		} else if pos < len(r) {
			cut(pos, pos+1)
		}
	case tea.KeyCtrlD:
		if pos < len(r) {
			cut(pos, pos+1)
		}
	case tea.KeyCtrlU:
		cut(0, pos)
	case tea.KeyCtrlK:
		cut(pos, len(r))
	default:
		return s, back, false
	}
	return string(r), len(r) - pos, true
}

func isWord(c rune) bool { return unicode.IsLetter(c) || unicode.IsDigit(c) || c == '_' }

// wordLeft: the start of the word before pos, over any separators first.
func wordLeft(r []rune, pos int) int {
	for pos > 0 && !isWord(r[pos-1]) {
		pos--
	}
	for pos > 0 && isWord(r[pos-1]) {
		pos--
	}
	return pos
}

// wordRight: the end of the word after pos, over any separators first.
func wordRight(r []rune, pos int) int {
	for pos < len(r) && !isWord(r[pos]) {
		pos++
	}
	for pos < len(r) && isWord(r[pos]) {
		pos++
	}
	return pos
}

// editLines draws s after prefix, wrapped to width w (continuation lines
// indented under the text), with the cursor back runes from the end shown
// reversed. At most maxLines lines, scrolled to keep the cursor in view.
func editLines(prefix, s string, back, w, maxLines int) []string {
	indent := lipgloss.Width(prefix)
	width := max(w-indent, 1)
	r := []rune(s)
	pos := len(r) - min(max(back, 0), len(r))
	cursor := lipgloss.NewStyle().Reverse(true)

	type span struct{ from, to int }
	var rows []span
	from, used := 0, 0
	for i := 0; i < len(r); i++ {
		cw := lipgloss.Width(string(r[i]))
		if used+cw > width && i > from {
			// Break after the row's last space, unless the word fills it.
			end := i
			for j := i; j > from; j-- {
				if r[j-1] == ' ' {
					end = j
					break
				}
			}
			rows = append(rows, span{from, end})
			from, used = end, lipgloss.Width(string(r[end:i]))
		}
		used += cw
	}
	rows = append(rows, span{from, len(r)})
	// The cursor past the end needs a cell of its own.
	if pos == len(r) && used >= width {
		rows = append(rows, span{len(r), len(r)})
	}

	at := len(rows) - 1
	for i, row := range rows {
		if pos >= row.from && pos < row.to {
			at = i
			break
		}
	}
	first := max(at-maxLines+1, 0)
	if last := len(rows) - 1; last-first+1 > maxLines && at < first+maxLines {
		rows = rows[:first+maxLines]
	}
	rows = rows[first:]

	lines := make([]string, len(rows))
	for i, row := range rows {
		var b strings.Builder
		for j := row.from; j < row.to; j++ {
			if j == pos {
				b.WriteString(cursor.Render(string(r[j])))
			} else {
				b.WriteRune(r[j])
			}
		}
		if pos == len(r) && i == len(rows)-1 && row.to == len(r) {
			b.WriteString(cursor.Render(" "))
		}
		lead := strings.Repeat(" ", indent)
		if i == 0 {
			lead = prefix
		}
		lines[i] = lead + b.String()
	}
	return lines
}
