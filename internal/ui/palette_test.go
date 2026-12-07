package ui

import "testing"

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
