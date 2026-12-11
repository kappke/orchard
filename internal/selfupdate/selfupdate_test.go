package selfupdate

import (
	"testing"
	"time"
)

func TestLoadDeadRunIsFailed(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	if s := Load(); s.Phase != "" {
		t.Fatalf("no state file: got %+v", s)
	}
	save(State{Phase: Running, PID: 1 << 30})
	if s := Load(); s.Phase != Failed {
		t.Fatalf("dead pid: got %+v, want failed", s)
	}
}

func TestParseLog(t *testing.T) {
	got := parseLog("cfe89ca\t1765440000\tPalette: New project…\n328722e\t1765353600\tRoutines: don't reap\tyet\nbroken line\n")
	if len(got) != 2 || got[0].Hash != "cfe89ca" || got[0].Subject != "Palette: New project…" || got[1].Subject != "Routines: don't reap\tyet" {
		t.Fatalf("got %+v", got)
	}
	if !got[0].Time.Equal(time.Unix(1765440000, 0)) {
		t.Errorf("time = %v", got[0].Time)
	}
	if got := parseLog(""); len(got) != 0 {
		t.Fatalf("empty log: %+v", got)
	}
}
