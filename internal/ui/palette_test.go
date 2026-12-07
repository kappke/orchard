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
