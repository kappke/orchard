package launch

import (
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

// dependency is a program orchard can't start without. Keep the versions in
// sync with the README's Requirements.
type dependency struct {
	name    string
	args    []string
	minimum [2]int
	why     string
}

var dependencies = []dependency{
	// display-popup -T and the popup-*/pane-border-indicators options.
	{"tmux", []string{"-V"}, [2]int{3, 3}, "popup titles and border options"},
	{"git", []string{"--version"}, [2]int{2, 17}, "git worktree remove"},
}

var versionRe = regexp.MustCompile(`(\d+)\.(\d+)`)

// parseVersion reads the first "major.minor" in out ("tmux 3.5a",
// "git version 2.39.3 (Apple Git-146)").
func parseVersion(out string) (v [2]int, ok bool) {
	m := versionRe.FindStringSubmatch(out)
	if m == nil {
		return v, false
	}
	v[0], _ = strconv.Atoi(m[1])
	v[1], _ = strconv.Atoi(m[2])
	return v, true
}

func older(v, minimum [2]int) bool {
	return v[0] < minimum[0] || v[0] == minimum[0] && v[1] < minimum[1]
}

// checkDependencies fails when a required program is missing or too old.
// Versions it can't parse (dev builds like "tmux master") pass.
func checkDependencies() error {
	var problems []string
	for _, d := range dependencies {
		want := fmt.Sprintf("%s %d.%d or newer", d.name, d.minimum[0], d.minimum[1])
		out, err := exec.Command(d.name, d.args...).Output()
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s not found (needs %s)", d.name, want))
			continue
		}
		if v, ok := parseVersion(string(out)); ok && older(v, d.minimum) {
			problems = append(problems, fmt.Sprintf("%s is %d.%d, needs %s (%s)",
				d.name, v[0], v[1], want, d.why))
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("missing requirements:\n  %s", strings.Join(problems, "\n  "))
	}
	return nil
}
