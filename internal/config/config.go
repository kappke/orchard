package config

import (
	"errors"
	"fmt"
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

// IsDefaultDir reports whether the account is Claude's own default config
// dir, ~/.claude, which Claude only fully uses with CLAUDE_CONFIG_DIR unset.
func (a Account) IsDefaultDir() bool {
	return filepath.Clean(Expand(a.Dir)) == filepath.Join(home(), ".claude")
}

type Window struct {
	Name string `toml:"name"`
	Cmd  string `toml:"cmd"`
}

type Config struct {
	Roots          Roots              `toml:"root"`
	Editor         string             `toml:"editor"`
	Socket         string             `toml:"socket"`
	SidebarWidth   int                `toml:"sidebar_width"`
	RightbarWidth  int                `toml:"rightbar_width"`
	ChatDir        string             `toml:"chat_dir"`
	Prune          []string           `toml:"prune"`
	Windows        []Window           `toml:"windows"`
	DefaultAccount string             `toml:"default_account"`
	Accounts       map[string]Account `toml:"accounts"`
	Setup          []Setup            `toml:"setup"`
	Routines       []Routine          `toml:"routines"`
}

// Roots is `root` in the config: one folder or a list of them.
type Roots []string

func (r *Roots) UnmarshalTOML(v any) error {
	switch v := v.(type) {
	case string:
		*r = Roots{v}
	case []any:
		*r = nil
		for _, e := range v {
			s, ok := e.(string)
			if !ok {
				return fmt.Errorf("root: expected strings, got %T", e)
			}
			*r = append(*r, s)
		}
	default:
		return fmt.Errorf("root: expected a string or a list of strings, got %T", v)
	}
	return nil
}

// Setup prepares new worktrees of matching repos: Copy and Link take paths
// relative to the repo (globs allowed) and source them from the main
// checkout; Run is a shell command run in the new worktree afterwards.
type Setup struct {
	Repos []string `toml:"repos"`
	Copy  []string `toml:"copy"`
	Link  []string `toml:"link"`
	Run   string   `toml:"run"`
}

// Routine starts Claude on Brief whenever Schedule (a cron expression)
// matches. With Repo it runs in that repo: in a worktree for Branch, which
// may contain {date} and {time}, or in the main checkout when Branch is
// empty. Without Repo it runs in Dir (default ~).
type Routine struct {
	Name      string `toml:"name"`
	Schedule  string `toml:"schedule"`
	Repo      string `toml:"repo,omitempty"`
	Branch    string `toml:"branch,omitempty"`
	Dir       string `toml:"dir,omitempty"`
	Brief     string `toml:"brief,omitempty"`
	BriefFile string `toml:"brief_file,omitempty"`
}

// Routine returns the routine called name.
func (c *Config) Routine(name string) (Routine, bool) {
	for _, r := range c.Routines {
		if r.Name == name {
			return r, true
		}
	}
	return Routine{}, false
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

// StateDir is where orchard keeps state that outlives a run:
// $XDG_STATE_HOME/orchard, default ~/.local/state/orchard.
func StateDir() string {
	dir := os.Getenv("XDG_STATE_HOME")
	if dir == "" {
		dir = filepath.Join(home(), ".local", "state")
	}
	return filepath.Join(dir, "orchard")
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
	if len(c.Roots) == 0 {
		c.Roots = Roots{"~/projects"}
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
	if c.RightbarWidth == 0 {
		c.RightbarWidth = 40
	}
	if c.ChatDir == "" {
		c.ChatDir = "~/chats"
	}
	c.ChatDir = Expand(c.ChatDir)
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

	for i, r := range c.Roots {
		c.Roots[i] = Expand(r)
	}
	for name, a := range c.Accounts {
		a.Dir = Expand(a.Dir)
		for i, r := range a.Repos {
			a.Repos[i] = Expand(r)
		}
		c.Accounts[name] = a
	}
	for _, s := range c.Setup {
		for i, r := range s.Repos {
			s.Repos[i] = Expand(r)
		}
	}
	for i := range c.Routines {
		r := &c.Routines[i]
		if r.Dir == "" {
			r.Dir = "~"
		}
		r.Dir = Expand(r.Dir)
		if r.BriefFile != "" {
			r.BriefFile = Expand(r.BriefFile)
		}
	}
}

// SetupsFor returns the [[setup]] blocks whose repos globs match repoPath,
// in file order.
func (c *Config) SetupsFor(repoPath string) []Setup {
	var out []Setup
	for _, s := range c.Setup {
		for _, pattern := range s.Repos {
			if GlobMatch(pattern, repoPath) {
				out = append(out, s)
				break
			}
		}
	}
	return out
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
