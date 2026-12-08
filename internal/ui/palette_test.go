package ui

import (
	"strings"
	"testing"

	"orchard/internal/config"
)

func TestFuzzy(t *testing.T) {
	if _, _, ok := fuzzy("orc", "web  main"); ok {
		t.Error("orc should not match web  main")
	}
	_, pos, ok := fuzzy("or fix", "orchard  fix-login")
	if !ok || len(pos) != 5 || pos[0] != 0 || pos[2] != 9 {
		t.Errorf("or fix: ok=%v pos=%v", ok, pos)
	}
	tight, _, _ := fuzzy("api", "api  main")
	loose, _, _ := fuzzy("api", "a-pretty-impl  main")
	if tight <= loose {
		t.Errorf("consecutive match should score higher: %d <= %d", tight, loose)
	}
}

func TestTailFit(t *testing.T) {
	for _, c := range []struct {
		in   string
		n    int
		want string
	}{
		{"short", 10, "short"},
		{"a long prompt", 8, "… prompt"},
		{"abc", 1, "…"},
		{"açúcar demais", 7, "…demais"},
	} {
		if got := tailFit(c.in, c.n); got != c.want {
			t.Errorf("tailFit(%q, %d) = %q, want %q", c.in, c.n, got, c.want)
		}
	}
}

func TestPaletteKillsFirst(t *testing.T) {
	for _, c := range []struct {
		name    string
		parents map[string]string
		want    []string
	}{
		{"tree", map[string]string{"app/fix": "app"},
			[]string{"Kill session tree (app + 1 spawned)", "Kill current session (app/fix)", "Kill session…"}},
		{"no tree", nil,
			[]string{"Kill current session (app/fix)", "Kill session…"}},
	} {
		p := &Palette{
			cfg:      &config.Config{},
			sessions: map[string]bool{"app": true, "app/fix": true},
			parents:  c.parents,
			paths:    map[string]string{"app/fix": "/tmp"},
			current:  "app/fix",
		}
		for _, query := range []string{">", ">kill"} {
			p.query = query
			var got []string
			for _, it := range p.items()[:len(c.want)] {
				got = append(got, it.name)
			}
			if strings.Join(got, "|") != strings.Join(c.want, "|") {
				t.Errorf("%s, query %q: got %q, want %q", c.name, query, got, c.want)
			}
		}
	}
}
