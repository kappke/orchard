package config

import (
	"bufio"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ProjectsPath is the list of repos shown in the sidebar: one path per line,
// `~` allowed, `#` comments. Missing or empty means "show every repo".
func ProjectsPath() string {
	return filepath.Join(filepath.Dir(Path()), "projects")
}

func LoadProjects() (map[string]bool, error) {
	f, err := os.Open(ProjectsPath())
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]bool{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return ParseProjects(f), nil
}

func ParseProjects(f io.Reader) map[string]bool {
	set := map[string]bool{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		set[filepath.Clean(Expand(line))] = true
	}
	return set
}

func SaveProjects(set map[string]bool) error {
	home := home()
	lines := make([]string, 0, len(set))
	for p := range set {
		if rel, ok := strings.CutPrefix(p, home+"/"); ok {
			p = "~/" + rel
		}
		lines = append(lines, p)
	}
	sort.Strings(lines)
	body := "# Repos shown in the orchard sidebar (toggle with `s`, see all with `a`).\n" +
		strings.Join(lines, "\n") + "\n"
	if err := os.MkdirAll(filepath.Dir(ProjectsPath()), 0o755); err != nil {
		return err
	}
	return os.WriteFile(ProjectsPath(), []byte(body), 0o644)
}
