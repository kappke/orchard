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
	"time"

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
	ChatDir        string             `toml:"chat_dir"`
	ConfirmYes     bool               `toml:"confirm_default_yes"`
	SleepAfter     string             `toml:"sleep_after"`
	Prune          []string           `toml:"prune"`
	Windows        []Window           `toml:"windows"`
	DefaultAccount string             `toml:"default_account"`
	Accounts       map[string]Account `toml:"accounts"`
	Setup          []Setup            `toml:"setup"`
	Routines       []Routine          `toml:"routines"`
	Agents         []Agent            `toml:"agents"`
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
	Agent     string `toml:"agent,omitempty"`
	Model     string `toml:"model,omitempty"`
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

// Agent is a named Claude role: its Prompt (or the contents of PromptFile)
// is appended to Claude's system prompt in its chat session (agent/<name>,
// always open, in Dir) and in each task session sent to it.
type Agent struct {
	Name        string `toml:"name"`
	Description string `toml:"description,omitempty"`
	Prompt      string `toml:"prompt,omitempty"`
	PromptFile  string `toml:"prompt_file,omitempty"`
	Model       string `toml:"model,omitempty"`
	Dir         string `toml:"dir,omitempty"`     // its chat's folder; default chat_dir
	Account     string `toml:"account,omitempty"` // default: the account of Dir
}

// Agent returns the agent called name.
func (c *Config) Agent(name string) (Agent, bool) {
	for _, a := range c.Agents {
		if a.Name == name {
			return a, true
		}
	}
	return Agent{}, false
}

// SystemPrompt is the agent's Prompt, or its PromptFile's contents.
func (a Agent) SystemPrompt() (string, error) {
	if a.PromptFile == "" {
		return a.Prompt, nil
	}
	data, err := os.ReadFile(a.PromptFile)
	return string(data), err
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
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	c.applyDefaults()
	if _, err := c.sleepAfter(); err != nil {
		return nil, err
	}
	return c, nil
}

// SleepAfterDuration is how long a session tree goes unused before orchard
// puts it to sleep; 0 never.
func (c *Config) SleepAfterDuration() time.Duration {
	d, _ := c.sleepAfter()
	return d
}

func (c *Config) sleepAfter() (time.Duration, error) {
	switch c.SleepAfter {
	case "0", "off", "never":
		return 0, nil
	}
	d, err := time.ParseDuration(c.SleepAfter)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("sleep_after: %q is not a duration like \"1h\" or \"30m\" (\"off\" disables)", c.SleepAfter)
	}
	return d, nil
}

// applyDefaults fills unset fields: the values config.example.toml lists.
func (c *Config) applyDefaults() {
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
	if c.SleepAfter == "" {
		c.SleepAfter = "1h"
	}
	if c.SidebarWidth == 0 {
		c.SidebarWidth = 30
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
	if len(c.Accounts) == 0 {
		c.DefaultAccount = "me"
		c.Accounts = map[string]Account{"me": {Dir: "~/.claude"}}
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
	for i := range c.Agents {
		a := &c.Agents[i]
		if a.PromptFile != "" {
			a.PromptFile = Expand(a.PromptFile)
		}
		if a.Dir == "" {
			a.Dir = c.ChatDir
		}
		a.Dir = Expand(a.Dir)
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
