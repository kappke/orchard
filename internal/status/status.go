// Package status stores Claude Code state per tmux session as small JSON
// files, written by `orchard hook` and read by the sidebar.
package status

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	Working = "working"
	Waiting = "waiting"
	Idle    = "idle"
)

type State struct {
	State  string `json:"state"`
	Pane   string `json:"pane,omitempty"`       // tmux pane Claude runs in
	Claude string `json:"claude,omitempty"`     // Claude Code session id, for --resume
	Config string `json:"config_dir,omitempty"` // CLAUDE_CONFIG_DIR Claude runs with
	// Error is why the last turn stopped (an API error) when it didn't
	// finish; State is Idle then, since Claude takes input again.
	Error string `json:"error,omitempty"`
	// Background: the last turn ended with Claude's own background tasks or
	// scheduled wakeups pending, which sleeping the session would kill.
	Background bool      `json:"background,omitempty"`
	Updated    time.Time `json:"updated"`
}

func Dir() string {
	base := os.Getenv("XDG_RUNTIME_DIR")
	if base == "" {
		base = filepath.Join(os.TempDir(), fmt.Sprintf("orchard-%d", os.Getuid()))
		return base
	}
	return filepath.Join(base, "orchard")
}

// Key namespaces a session by tmux socket so sessions with the same name on
// different servers don't collide.
func Key(socket, session string) string {
	return socket + "/" + session
}

func file(key string) string {
	return filepath.Join(Dir(), url.PathEscape(key)+".json")
}

func Write(key, state, pane string) error {
	return Save(key, State{State: state, Pane: pane})
}

// Save writes s as the session's state, stamped with the current time.
func Save(key string, s State) error {
	if err := os.MkdirAll(Dir(), 0o700); err != nil {
		return err
	}
	s.Updated = time.Now()
	data, _ := json.Marshal(s)
	tmp := file(key) + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, file(key))
}

func Remove(key string) {
	_ = os.Remove(file(key))
}

func ReadAll() map[string]State {
	states := map[string]State{}
	entries, _ := os.ReadDir(Dir())
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok {
			continue
		}
		key, err := url.PathUnescape(name)
		if err != nil {
			continue
		}
		data, err := os.ReadFile(filepath.Join(Dir(), e.Name()))
		if err != nil {
			continue
		}
		var s State
		if json.Unmarshal(data, &s) == nil {
			states[key] = s
		}
	}
	return states
}

func Read(key string) (State, bool) {
	data, err := os.ReadFile(file(key))
	var s State
	if err != nil || json.Unmarshal(data, &s) != nil {
		return State{}, false
	}
	return s, true
}

// Rename moves a renamed session's state to its new key.
func Rename(from, to string) error {
	if err := os.Rename(file(from), file(to)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
