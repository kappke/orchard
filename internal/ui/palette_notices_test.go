package ui

import (
	"slices"
	"testing"
)

func TestWrap(t *testing.T) {
	got := wrap("one two three four\n  - indented item that wraps\n\nend", 12)
	want := []string{"one two", "three four", "  - indented", "    item", "    that", "    wraps", "", "end"}
	if !slices.Equal(got, want) {
		t.Errorf("wrap = %q, want %q", got, want)
	}
	if got := wrap("abcdefghijklmno", 5); !slices.Equal(got, []string{"abcde", "fghij", "klmno"}) {
		t.Errorf("wrap without spaces = %q", got)
	}
}
