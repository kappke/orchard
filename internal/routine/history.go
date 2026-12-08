package routine

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"orchard/internal/config"
)

// Execution is one run of a routine, from $XDG_STATE_HOME/orchard/routine-runs.jsonl.
// That file is append-only: a start event when the run begins and an end
// event when Reap closes its session, merged by LoadExecutions.
type Execution struct {
	Routine string    `json:"routine"`
	Session string    `json:"session,omitempty"`
	Start   time.Time `json:"start,omitzero"`
	Existed bool      `json:"existed,omitempty"` // the brief went to an already open session
	Error   string    `json:"error,omitempty"`
	End     time.Time `json:"end,omitzero"`
	Log     string    `json:"log,omitempty"`
}

func historyPath() string { return filepath.Join(config.StateDir(), "routine-runs.jsonl") }

// appendEvent adds one line; O_APPEND keeps concurrent writers (the
// scheduler, reaps) from overwriting each other.
func appendEvent(e Execution) {
	data, err := json.Marshal(e)
	if err != nil || os.MkdirAll(config.StateDir(), 0o700) != nil {
		return
	}
	f, err := os.OpenFile(historyPath(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(data, '\n'))
}

// LoadExecutions returns every run, newest first: the recorded ones, each
// end event folded into the latest unfinished start of the same routine and
// session, plus saved outputs no record points to (runs from before the
// history existed).
func LoadExecutions() []Execution {
	runs := loadHistory()
	known := map[string]bool{}
	for _, r := range runs {
		known[r.Log] = true
	}
	for _, r := range savedOutputs() {
		if !known[r.Log] {
			runs = append(runs, r)
		}
	}
	sort.SliceStable(runs, func(i, j int) bool { return runs[i].Start.After(runs[j].Start) })
	return runs
}

// savedOutputs are the logs Reap left in each routine's LogDir, named after
// the session's start time.
func savedOutputs() []Execution {
	paths, _ := filepath.Glob(filepath.Join(config.StateDir(), "routines", "*", "*.log"))
	var runs []Execution
	for _, path := range paths {
		start, err := time.ParseInLocation(logTimeLayout, strings.TrimSuffix(filepath.Base(path), ".log"), time.Local)
		if err != nil {
			continue
		}
		e := Execution{Routine: filepath.Base(filepath.Dir(path)), Start: start, End: start, Log: path}
		if info, err := os.Stat(path); err == nil {
			e.End = info.ModTime()
		}
		runs = append(runs, e)
	}
	return runs
}

func loadHistory() []Execution {
	f, err := os.Open(historyPath())
	if err != nil {
		return nil
	}
	defer f.Close()
	var runs []Execution
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var e Execution
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		if e.Start.IsZero() {
			for i := len(runs) - 1; i >= 0; i-- {
				r := &runs[i]
				if r.Routine == e.Routine && r.Session == e.Session && r.End.IsZero() && r.Error == "" {
					r.End, r.Log = e.End, e.Log
					break
				}
			}
			continue
		}
		runs = append(runs, e)
	}
	return runs
}
