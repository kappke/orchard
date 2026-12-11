// Package notice keeps the notifications menu: entries sessions leave for
// the user (`orchard notice`), mostly routines posting what a run found.
// Each one is a JSON file in $XDG_STATE_HOME/orchard/notices, so they
// survive reboots and concurrent writers never clash.
package notice

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"orchard/internal/config"
)

// Keep is how many notices are kept; posting drops the oldest beyond it.
const Keep = 200

type Notice struct {
	ID      string    `json:"id"`
	Time    time.Time `json:"time"`
	Title   string    `json:"title"`
	Body    string    `json:"body,omitempty"`
	Session string    `json:"session,omitempty"` // session that posted it
	Routine string    `json:"routine,omitempty"` // routine whose run posted it
	Log     string    `json:"log,omitempty"`     // the run's saved output
	Read    bool      `json:"read,omitempty"`
}

// From names who posted n, for lists.
func (n Notice) From() string {
	switch {
	case n.Routine != "":
		return "routine " + n.Routine
	case n.Session != "":
		return n.Session
	}
	return "orchard"
}

func Dir() string { return filepath.Join(config.StateDir(), "notices") }

func path(id string) string { return filepath.Join(Dir(), id+".json") }

// Post saves n as a new unread notice and returns it with its id.
func Post(n Notice) (Notice, error) {
	n.Title = strings.TrimSpace(n.Title)
	n.Body = strings.TrimSpace(n.Body)
	if n.Title == "" {
		return n, errors.New("empty notice")
	}
	if n.Time.IsZero() {
		n.Time = time.Now()
	}
	n.ID = fmt.Sprintf("%020d-%d", n.Time.UnixNano(), os.Getpid())
	n.Read = false
	if err := save(n); err != nil {
		return n, err
	}
	prune()
	return n, nil
}

func save(n Notice) error {
	if err := os.MkdirAll(Dir(), 0o700); err != nil {
		return err
	}
	data, _ := json.MarshalIndent(n, "", "  ")
	tmp := filepath.Join(Dir(), "."+n.ID)
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path(n.ID))
}

// List returns every notice, newest first.
func List() []Notice {
	entries, _ := os.ReadDir(Dir())
	var out []Notice
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || strings.HasPrefix(id, ".") {
			continue
		}
		if n, ok := Get(id); ok {
			out = append(out, n)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out
}

func Get(id string) (Notice, bool) {
	data, err := os.ReadFile(path(id))
	var n Notice
	if err != nil || json.Unmarshal(data, &n) != nil {
		return Notice{}, false
	}
	n.ID = id
	return n, true
}

func Unread() int {
	count := 0
	for _, n := range List() {
		if !n.Read {
			count++
		}
	}
	return count
}

// Update rewrites the notice id with change applied.
func Update(id string, change func(*Notice)) error {
	n, ok := Get(id)
	if !ok {
		return fmt.Errorf("no notice %s", id)
	}
	change(&n)
	return save(n)
}

func MarkRead(id string) error {
	return Update(id, func(n *Notice) { n.Read = true })
}

func MarkAllRead() error {
	var errs []error
	for _, n := range List() {
		if !n.Read {
			errs = append(errs, MarkRead(n.ID))
		}
	}
	return errors.Join(errs...)
}

func Remove(id string) error {
	if err := os.Remove(path(id)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// RemoveRead deletes the notices already read.
func RemoveRead() error {
	var errs []error
	for _, n := range List() {
		if n.Read {
			errs = append(errs, Remove(n.ID))
		}
	}
	return errors.Join(errs...)
}

// BySession returns the notices session posted since t, newest first.
func BySession(session string, since time.Time) []Notice {
	var out []Notice
	for _, n := range List() {
		if n.Session == session && !n.Time.Before(since) {
			out = append(out, n)
		}
	}
	return out
}

func prune() {
	all := List()
	for _, n := range all[min(len(all), Keep):] {
		_ = Remove(n.ID)
	}
}
