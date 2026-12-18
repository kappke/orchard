package workspace

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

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

// SnapshotBackups is how many earlier snapshots SaveSnapshot keeps.
const SnapshotBackups = 3

// snapshotFile lives in the state dir, not the runtime dir with the status
// files, so it survives a reboot. n > 0 is the nth backup, newest first.
func snapshotFile(socket string, n int) string {
	name := url.PathEscape(socket)
	if n > 0 {
		name += fmt.Sprintf(".%d", n)
	}
	return filepath.Join(config.StateDir(), "sessions", name+".json")
}

// rotateSnapshots moves the current snapshot to backup 1, shifting the
// older ones down and dropping the last.
func rotateSnapshots(socket string) {
	for n := SnapshotBackups; n > 0; n-- {
		_ = os.Rename(snapshotFile(socket, n-1), snapshotFile(socket, n))
	}
}

// dropsSessions: next lacks a session prev had. Only then is prev worth a
// backup; a crash or a fresh server would otherwise overwrite it with less.
func dropsSessions(prev, next []SavedSession) bool {
	kept := map[string]bool{}
	for _, s := range next {
		kept[s.Name] = true
	}
	for _, s := range prev {
		if !kept[s.Name] {
			return true
		}
	}
	return false
}

// SaveSnapshot records srv's sessions for Restore. While the server is down
// it keeps the last snapshot: that is the state to bring back. Routine
// sessions are left out, since they close themselves once done. A snapshot
// that loses sessions first moves the previous one to a backup.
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
		if s, ok := saveSession(srv.Socket, ids, name, dir); ok {
			saved = append(saved, s)
		}
	}
	data, _ := json.MarshalIndent(saved, "", "  ")
	path := snapshotFile(srv.Socket, 0)
	if old, err := os.ReadFile(path); err == nil {
		var prev []SavedSession
		// Put to sleep, not lost: Wake brings them back.
		asleep := map[string]bool{}
		for _, s := range Sleeping(srv.Socket) {
			asleep[s.Name] = true
		}
		if json.Unmarshal(old, &prev) == nil {
			_ = recordClosed(srv.Socket, ids, prev, saved, asleep)
		}
		if bytes.Equal(old, data) {
			return nil
		}
		if dropsSessions(slices.DeleteFunc(prev, func(s SavedSession) bool { return asleep[s.Name] }), saved) {
			rotateSnapshots(srv.Socket)
		}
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

// LoadSnapshot is the last SaveSnapshot of socket (n = 0), or its nth
// backup.
func LoadSnapshot(socket string, n int) []SavedSession {
	var saved []SavedSession
	data, err := os.ReadFile(snapshotFile(socket, n))
	if err == nil {
		_ = json.Unmarshal(data, &saved)
	}
	return saved
}

// Snapshot describes a saved snapshot: N as LoadSnapshot takes it.
type Snapshot struct {
	N        int
	Saved    time.Time
	Sessions []SavedSession
}

// Snapshots lists the snapshot of socket and its backups, newest first.
func Snapshots(socket string) []Snapshot {
	var list []Snapshot
	for n := 0; n <= SnapshotBackups; n++ {
		fi, err := os.Stat(snapshotFile(socket, n))
		if err != nil {
			continue
		}
		list = append(list, Snapshot{N: n, Saved: fi.ModTime(), Sessions: LoadSnapshot(socket, n)})
	}
	return list
}

// Restore recreates the sessions of snapshot n (0 = the last, see
// LoadSnapshot) missing from srv, resuming the Claude conversation of each
// where one was recorded (the other Claude windows get a plain shell rather
// than a fresh Claude). Sessions whose folder is gone are skipped. Returns
// the names it created.
func Restore(cfg *config.Config, srv tmux.Server, n int) ([]string, error) {
	var restored []string
	running := srv.Sessions()
	for _, s := range LoadSnapshot(srv.Socket, n) {
		if running[s.Name] {
			continue
		}
		if fi, err := os.Stat(s.Dir); err != nil || !fi.IsDir() {
			continue
		}
		if err := recreate(cfg, srv, s); err != nil {
			return restored, err
		}
		running[s.Name] = true
		restored = append(restored, s.Name)
	}
	return restored, nil
}

// saveSession is session name as Restore and Wake recreate it; false for
// routine sessions, which close themselves once done.
func saveSession(socket string, ids map[string]string, name, dir string) (SavedSession, bool) {
	key := status.Key(socket, name)
	s := SavedSession{Name: name, Dir: dir}
	if meta, ok := inbox.LoadMeta(key); ok {
		if meta.Routine != "" {
			return s, false
		}
		s.Parent = meta.ParentName(ids)
		s.Branch, s.Agent, s.Model = meta.Branch, meta.Agent, meta.Model
	}
	if st, ok := status.Read(key); ok {
		s.Claude, s.Config = st.Claude, st.Config
	}
	return s, true
}

// recreate opens s again, resuming its Claude conversation, and restores
// its spawn metadata unless the session already has some.
func recreate(cfg *config.Config, srv tmux.Server, s SavedSession) error {
	if err := create(srv, s.Name, s.Dir, s.account(cfg), withClaudeCmd(cfg.Windows, s.claudeCmd(cfg))); err != nil {
		return err
	}
	key := status.Key(srv.Socket, s.Name)
	if _, ok := inbox.LoadMeta(key); !ok && (s.Parent != "" || s.Agent != "") {
		meta := inbox.Meta{Branch: s.Branch, Agent: s.Agent, Model: s.Model}
		if s.Parent != "" {
			meta.Parent = status.Key(srv.Socket, s.Parent)
		}
		_ = inbox.SaveMeta(key, meta)
	}
	return nil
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
