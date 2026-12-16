// Package inbox holds messages between agent sessions (orchard send/report)
// until they can be delivered, plus metadata about spawned sessions.
// Everything is keyed by status.Key(socket, session).
package inbox

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"orchard/internal/status"
)

type Message struct {
	From string    `json:"from"`
	Text string    `json:"text"`
	Time time.Time `json:"time"`
}

func dir(key string) string {
	return filepath.Join(status.Dir(), "inbox", url.PathEscape(key))
}

func Put(key string, m Message) error {
	d := dir(key)
	if err := os.MkdirAll(d, 0o700); err != nil {
		return err
	}
	if m.Time.IsZero() {
		m.Time = time.Now()
	}
	data, _ := json.Marshal(m)
	name := fmt.Sprintf("%020d-%d", m.Time.UnixNano(), os.Getpid())
	tmp := filepath.Join(d, "."+name)
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(d, name+".json"))
}

// Take removes and returns all pending messages, oldest first. Each file is
// claimed by rename, so concurrent deliverers never deliver one twice.
func Take(key string) []Message {
	var msgs []Message
	for _, name := range pending(key) {
		path := filepath.Join(dir(key), name)
		claimed := path + ".taken"
		if os.Rename(path, claimed) != nil {
			continue
		}
		data, err := os.ReadFile(claimed)
		_ = os.Remove(claimed)
		var m Message
		if err == nil && json.Unmarshal(data, &m) == nil {
			msgs = append(msgs, m)
		}
	}
	return msgs
}

func Count(key string) int {
	return len(pending(key))
}

func pending(key string) []string {
	entries, _ := os.ReadDir(dir(key))
	var names []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".json") && !strings.HasPrefix(e.Name(), ".") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	return names
}

// Format renders messages as one prompt for Claude.
func Format(msgs []Message) string {
	var b strings.Builder
	for i, m := range msgs {
		if i > 0 {
			b.WriteString("\n\n")
		}
		fmt.Fprintf(&b, "[orchard] Message from session %q:\n%s", m.From, m.Text)
	}
	return b.String()
}

// Meta describes a session created by `orchard spawn`.
type Meta struct {
	Parent string `json:"parent"` // status key of the spawning session
	// ParentID is the spawning session's tmux.SessionID: Parent goes stale
	// when that session is renamed outside RenameSession, this doesn't.
	ParentID string `json:"parent_id,omitempty"`
	Branch   string `json:"branch"`
	Brief    string `json:"brief"` // path of the brief file
	Routine  string `json:"routine,omitempty"`
	Agent    string `json:"agent,omitempty"` // [[agents]] name it runs as
	Model    string `json:"model,omitempty"` // spawn --model, over the agent's
	// ReplyTo is the status key of the session the work is for when that
	// isn't Parent: an agent's task replies to whoever sent it, not the
	// agent's chat it nests under.
	ReplyTo string    `json:"reply_to,omitempty"`
	Created time.Time `json:"created"`
}

// ParentName is the current name of the session that spawned this one, given
// the running sessions' ids (tmux.Server.SessionIDs); "" when there is none.
func (m Meta) ParentName(ids map[string]string) string {
	if name, ok := ids[m.ParentID]; ok && m.ParentID != "" {
		return name
	}
	_, name, _ := strings.Cut(m.Parent, "/")
	return name
}

func metaPath(key string) string {
	return filepath.Join(status.Dir(), "meta", url.PathEscape(key)+".json")
}

func SaveMeta(key string, m Meta) error {
	if err := os.MkdirAll(filepath.Dir(metaPath(key)), 0o700); err != nil {
		return err
	}
	data, _ := json.MarshalIndent(m, "", "  ")
	return os.WriteFile(metaPath(key), data, 0o600)
}

func LoadMeta(key string) (Meta, bool) {
	data, err := os.ReadFile(metaPath(key))
	var m Meta
	if err != nil || json.Unmarshal(data, &m) != nil {
		return Meta{}, false
	}
	return m, true
}

// Forget drops a killed session's inbox and metadata.
func Forget(key string) {
	_ = os.RemoveAll(dir(key))
	_ = os.Remove(metaPath(key))
}

// Rename moves a renamed session's inbox and metadata to its new key and
// repoints the sessions it spawned.
func Rename(from, to string) error {
	if err := os.Rename(dir(from), dir(to)); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(metaPath(from), metaPath(to)); err != nil && !os.IsNotExist(err) {
		return err
	}
	entries, _ := os.ReadDir(filepath.Dir(metaPath(to)))
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok {
			continue
		}
		key, err := url.PathUnescape(name)
		if err != nil {
			continue
		}
		if m, ok := LoadMeta(key); ok && m.Parent == from {
			m.Parent = to
			if err := SaveMeta(key, m); err != nil {
				return err
			}
		}
	}
	return nil
}
