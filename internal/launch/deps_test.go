package launch

import "testing"

func TestParseVersion(t *testing.T) {
	cases := []struct {
		out   string
		want  [2]int
		ok    bool
		older bool
	}{
		{"tmux 3.5a\n", [2]int{3, 5}, true, false},
		{"tmux 3.2a\n", [2]int{3, 2}, true, true},
		{"tmux next-3.6\n", [2]int{3, 6}, true, false},
		{"tmux 3.10\n", [2]int{3, 10}, true, false},
		{"tmux master\n", [2]int{}, false, false},
		{"git version 2.39.3 (Apple Git-146)\n", [2]int{2, 39}, true, false},
	}
	for _, c := range cases {
		v, ok := parseVersion(c.out)
		if v != c.want || ok != c.ok {
			t.Errorf("parseVersion(%q) = %v, %v", c.out, v, ok)
		}
		if ok && older(v, [2]int{3, 3}) != c.older && v[0] == 3 {
			t.Errorf("older(%v, 3.3) = %v", v, !c.older)
		}
	}
}
