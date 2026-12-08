package routine

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadExecutions(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t0 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	appendEvent(Execution{Routine: "deps", Session: "web", Start: t0})
	appendEvent(Execution{Routine: "deps", Session: "web", End: t0.Add(time.Minute), Log: "/l/1.log"})
	appendEvent(Execution{Routine: "deps", Session: "web", Start: t0.Add(time.Hour)})
	appendEvent(Execution{Routine: "inbox", Start: t0.Add(2 * time.Hour), Error: "no brief"})

	runs := LoadExecutions()
	if len(runs) != 3 {
		t.Fatalf("got %d runs: %+v", len(runs), runs)
	}
	if runs[0].Routine != "inbox" || runs[0].Error == "" {
		t.Errorf("newest first, failed: %+v", runs[0])
	}
	if !runs[1].End.IsZero() {
		t.Errorf("second deps run still open: %+v", runs[1])
	}
	if runs[2].Log != "/l/1.log" || runs[2].End.IsZero() {
		t.Errorf("first deps run should be finished: %+v", runs[2])
	}
}

func TestLoadExecutionsSavedOutputs(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	dir := LogDir("hours")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"2026-12-04T08-30-00.log", "2026-12-07T08-15-00.log", "notes.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	recorded := filepath.Join(dir, "2026-12-07T08-15-00.log")
	t0 := time.Date(2026, 12, 7, 8, 15, 0, 0, time.Local)
	appendEvent(Execution{Routine: "hours", Session: "routine/hours", Start: t0})
	appendEvent(Execution{Routine: "hours", Session: "routine/hours", End: t0.Add(time.Minute), Log: recorded})

	runs := LoadExecutions()
	if len(runs) != 2 {
		t.Fatalf("got %d runs: %+v", len(runs), runs)
	}
	if runs[0].Session != "routine/hours" || runs[1].Log != filepath.Join(dir, "2026-12-04T08-30-00.log") || runs[1].Routine != "hours" {
		t.Errorf("runs: %+v", runs)
	}
}
