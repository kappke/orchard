package config

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
)

type Account struct {
	Dir   string   `toml:"dir"`
	Repos []string `toml:"repos"`
}

type Window struct {
	Name string `toml:"name"`
	Cmd  string `toml:"cmd"`
}

type Config struct {
	Root           string             `toml:"root"`
	Editor         string             `toml:"editor"`
	Socket         string             `toml:"socket"`
	SidebarWidth   int                `toml:"sidebar_width"`
	Prune          []string           `toml:"prune"`
	Windows        []Window           `toml:"windows"`
	DefaultAccount string             `toml:"default_account"`
	Accounts       map[string]Account `toml:"accounts"`
}

var defaultPrune = []string{
	"node_modules", ".next", ".turbo", ".cache", "dist", "build", "target", "out",
	"vendor", ".venv", "venv", "__pycache__", ".pytest_cache", ".mypy_cache", ".tox",
	".idea", ".vscode", ".direnv", ".terraform",
	"src", "internal", "cmd", "pkg", "api", "test", "tests", "docs", "examples", "scripts", "bin",
	"archive",
}

func Path() string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		dir = filepath.Join(home(), ".config")
	}
	return filepath.Join(dir, "orchard", "config.toml")
}

func Load() (*Config, error) {
	c := &Config{}
	_, err := toml.DecodeFile(Path(), c)
	missing := errors.Is(err, fs.ErrNotExist)
	if err != nil && !missing {
		return nil, err
	}
	c.applyDefaults(missing)
	return c, nil
}

// applyDefaults fills unset fields. The two-account mapping is only assumed
// when there is no config file at all; an existing file is taken literally.
func (c *Config) applyDefaults(noFile bool) {
	if c.Root == "" {
		c.Root = "~/projects"
	}
	if c.Editor == "" {
		c.Editor = os.Getenv("EDITOR")
	}
	if c.Editor == "" {
		c.Editor = "nvim"
	}
	if c.Socket == "" {
		c.Socket = "work"
	}
	if c.SidebarWidth == 0 {
		c.SidebarWidth = 30
	}
	if c.Prune == nil {
		c.Prune = defaultPrune
	}
	if c.Windows == nil {
		c.Windows = []Window{
			{Name: "ai", Cmd: "claude"},
			{Name: "term"},
			{Name: "code", Cmd: c.Editor + " ."},
		}
	}
	if noFile {
		c.DefaultAccount = "me"
		c.Accounts = map[string]Account{
			"me":   {Dir: "~/.claude"},
			"work": {Dir: "~/.claude-work", Repos: []string{"~/projects/work/**"}},
		}
	}
	if len(c.Accounts) == 0 {
		dir := os.Getenv("CLAUDE_CONFIG_DIR")
		if dir == "" {
			dir = "~/.claude"
		}
		c.DefaultAccount = "default"
		c.Accounts = map[string]Account{"default": {Dir: dir}}
	}
	if c.DefaultAccount == "" {
		c.DefaultAccount = c.AccountNames()[0]
	}

	c.Root = Expand(c.Root)
	for name, a := range c.Accounts {
		a.Dir = Expand(a.Dir)
		for i, r := range a.Repos {
			a.Repos[i] = Expand(r)
		}
		c.Accounts[name] = a
	}
}

func (c *Config) AccountNames() []string {
	names := make([]string, 0, len(c.Accounts))
	for n := range c.Accounts {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// AccountFor returns the first account (by name) with a glob matching
// repoPath, falling back to the default account.
func (c *Config) AccountFor(repoPath string) (string, Account) {
	for _, name := range c.AccountNames() {
		for _, pattern := range c.Accounts[name].Repos {
			if GlobMatch(pattern, repoPath) {
				return name, c.Accounts[name]
			}
		}
	}
	return c.DefaultAccount, c.Accounts[c.DefaultAccount]
}

// GlobMatch supports `*` and `?` within a path segment and `**` across
// segments. A trailing `/**` also matches the directory itself.
func GlobMatch(pattern, path string) bool {
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(pattern); i++ {
		switch ch := pattern[i]; {
		case strings.HasPrefix(pattern[i:], "/**") && i+3 == len(pattern):
			b.WriteString("(/.*)?")
			i += 2
		case strings.HasPrefix(pattern[i:], "**"):
			b.WriteString(".*")
			i++
		case ch == '*':
			b.WriteString("[^/]*")
		case ch == '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(string(ch)))
		}
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	return err == nil && re.MatchString(filepath.Clean(path))
}

func Expand(p string) string {
	if p == "~" {
		return home()
	}
	if strings.HasPrefix(p, "~/") {
		return filepath.Join(home(), p[2:])
	}
	return os.ExpandEnv(p)
}

func home() string {
	h, _ := os.UserHomeDir()
	return h
}
