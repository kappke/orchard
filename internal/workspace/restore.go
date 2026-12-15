package workspace

import (
	"bytes"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"orchard/internal/config"
	"orchard/internal/inbox"
	"orchard/internal/status"
	"orchard/internal/tmux"
)

// SavedSession is a session as Restore recreates it.
type SavedSession struct {
	Name   string `json:"name"`
	Dir    string `json:"dir"`
	Claude string `json:"claude,omitempty"`     // Claude Code session id to resume
	Config string `json:"config_dir,omitempty"` // CLAUDE_CONFIG_DIR Claude ran with
	Parent string `json:"parent,omitempty"`     // session that spawned it
	Branch string `json:"branch,omitempty"`
	Agent  string `json:"agent,omitempty"` // [[agents]] name it was spawned as
	Model  string `json:"model,omitempty"` // spawn --model, over the agent's
}

// snapshotFile lives in the state dir, not the runtime dir with the status
// files, so it survives a reboot.
func snapshotFile(socket string) string {
	return filepath.Join(config.StateDir(), "sessions", url.PathEscape(socket)+".json")
}

// SaveSnapshot records srv's sessions for Restore. While the server is down
// it keeps the last snapshot: that is the state to bring back. Routine
// sessions are left out, since they close themselves once done.
func SaveSnapshot(srv tmux.Server) error {
	out, err := srv.Output("list-sessions", "-F", "#{session_name}\t#{session_path}")
	if err != nil {
		return nil
	}
	ids := srv.SessionIDs()
	saved := []SavedSession{}
	for _, line := range strings.Split(out, "\n") {
		name, dir, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		key := status.Key(srv.Socket, name)
		s := SavedSession{Name: name, Dir: dir}
		if meta, ok := inbox.LoadMeta(key); ok {
			if meta.Routine != "" {
				continue
			}
			s.Parent = meta.ParentName(ids)
			s.Branch, s.Agent, s.Model = meta.Branch, meta.Agent, meta.Model
		}
		if st, ok := status.Read(key); ok {
			s.Claude, s.Config = st.Claude, st.Config
		}
		saved = append(saved, s)
	}
	data, _ := json.MarshalIndent(saved, "", "  ")
	path := snapshotFile(srv.Socket)
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// LoadSnapshot is the last SaveSnapshot of socket.
func LoadSnapshot(socket string) []SavedSession {
	var saved []SavedSession
	data, err := os.ReadFile(snapshotFile(socket))
	if err == nil {
		_ = json.Unmarshal(data, &saved)
	}
	return saved
}

// Restore recreates the snapshot's sessions missing from srv, resuming the
// Claude conversation of each where one was recorded (the other Claude
// windows get a plain shell rather than a fresh Claude). Sessions whose
// folder is gone are skipped. Returns the names it created.
func Restore(cfg *config.Config, srv tmux.Server) ([]string, error) {
	var restored []string
	running := srv.Sessions()
	for _, s := range LoadSnapshot(srv.Socket) {
		if running[s.Name] {
			continue
		}
		if fi, err := os.Stat(s.Dir); err != nil || !fi.IsDir() {
			continue
		}
		if err := create(srv, s.Name, s.Dir, s.account(cfg), withClaudeCmd(cfg.Windows, s.claudeCmd(cfg))); err != nil {
			return restored, err
		}
		running[s.Name] = true
		restored = append(restored, s.Name)
		key := status.Key(srv.Socket, s.Name)
		if _, ok := inbox.LoadMeta(key); !ok && (s.Parent != "" || s.Agent != "") {
			meta := inbox.Meta{Branch: s.Branch, Agent: s.Agent, Model: s.Model}
			if s.Parent != "" {
				meta.Parent = status.Key(srv.Socket, s.Parent)
			}
			_ = inbox.SaveMeta(key, meta)
		}
	}
	return restored, nil
}

// claudeCmd resumes the conversation, as its agent when that is still
// configured and on the model it was spawned with: --resume keeps neither
// an appended system prompt nor --model.
func (s SavedSession) claudeCmd(cfg *config.Config) string {
	if s.Claude == "" {
		return ""
	}
	cmd := "claude --resume " + ShellQuote(s.Claude)
	flags := ModelFlag(s.Model)
	if a, ok := cfg.Agent(s.Agent); ok && s.Agent != "" {
		if s.Model != "" {
			a.Model = s.Model
		}
		if f, err := AgentFlags(a); err == nil {
			flags = f
		}
	}
	return cmd + flags
}

// account is the recorded CLAUDE_CONFIG_DIR, else the folder's account from
// the config. An unset dir can't mean ~/.claude: a session once restored
// into the wrong account records it too, and would stay there for good.
func (s SavedSession) account(cfg *config.Config) config.Account {
	if s.Config != "" {
		return config.Account{Dir: s.Config}
	}
	_, acct := cfg.AccountFor(s.Dir)
	return acct
}
