package workspace

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"orchard/internal/config"
	"orchard/internal/inbox"
	"orchard/internal/status"
	"orchard/internal/tmux"
)

// AgentFlags are the claude flags that start Claude as agent: its system
// prompt, read from a file written here (a prompt spans lines and quotes,
// which a tmux command line can't carry verbatim), and its model.
func AgentFlags(a config.Agent) (string, error) {
	prompt, err := a.SystemPrompt()
	if err != nil {
		return "", fmt.Errorf("agent %s: %w", a.Name, err)
	}
	if strings.TrimSpace(prompt) == "" {
		return "", fmt.Errorf("agent %s: needs prompt or prompt_file", a.Name)
	}
	dir := filepath.Join(status.Dir(), "agents")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, url.PathEscape(a.Name)+".md")
	if err := os.WriteFile(path, []byte(prompt), 0o600); err != nil {
		return "", err
	}
	return " --append-system-prompt \"$(cat " + ShellQuote(path) + ")\"" + ModelFlag(a.Model), nil
}

// ModelFlag is claude's --model flag for model, or "" for the default.
func ModelFlag(model string) string {
	if model == "" {
		return ""
	}
	return " --model " + ShellQuote(model)
}

// LookupAgent is the configured agent called name, with an error listing
// the configured ones when there is none.
func LookupAgent(cfg *config.Config, name string) (config.Agent, error) {
	if a, ok := cfg.Agent(name); ok {
		return a, nil
	}
	if len(cfg.Agents) == 0 {
		return config.Agent{}, errors.New("no agents configured ([[agents]] in the orchard config)")
	}
	names := make([]string, len(cfg.Agents))
	for i, a := range cfg.Agents {
		names[i] = a.Name
	}
	return config.Agent{}, fmt.Errorf("no agent %q (configured: %s)", name, strings.Join(names, ", "))
}

// AgentSession is the name of agent's chat session; the sessions of the
// tasks sent to it are named under it (AgentSession/<from>).
func AgentSession(agent string) string { return tmux.SanitizeName("agent/" + agent) }

// AgentAccount is the account agent runs in: its own, else its folder's.
func AgentAccount(cfg *config.Config, a config.Agent) (string, config.Account) {
	if acct, ok := cfg.Accounts[a.Account]; ok {
		return a.Account, acct
	}
	return cfg.AccountFor(a.Dir)
}

// EnsureAgent opens agent's chat session when it isn't running: Claude in
// its folder, with its prompt and no task.
func EnsureAgent(cfg *config.Config, srv tmux.Server, a config.Agent) (string, error) {
	name := AgentSession(a.Name)
	if srv.Sessions()[name] {
		return name, nil
	}
	flags, err := AgentFlags(a)
	if err != nil {
		return name, err
	}
	if err := os.MkdirAll(a.Dir, 0o755); err != nil {
		return name, err
	}
	_, acct := AgentAccount(cfg, a)
	if _, err := EnsureWith(cfg, srv, name, a.Dir, acct, "claude"+flags); err != nil {
		return name, err
	}
	return name, inbox.SaveMeta(status.Key(srv.Socket, name), inbox.Meta{Agent: a.Name, Created: time.Now()})
}

// EnsureAgents keeps every configured agent's chat session open, so each
// stays in the sidebar like a contact.
func EnsureAgents(cfg *config.Config, srv tmux.Server) error {
	var errs []error
	asleep := map[string]bool{}
	for _, s := range Sleeping(srv.Socket) {
		asleep[s.Name] = true
	}
	for _, a := range cfg.Agents {
		if asleep[AgentSession(a.Name)] {
			continue
		}
		if _, err := EnsureAgent(cfg, srv, a); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
