package selfupdate

import "testing"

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
	got := parseLog("cfe89ca\tPalette: New project…\n328722e\tRoutines: don't reap\tyet\n")
	if len(got) != 2 || got[0] != (Commit{"cfe89ca", "Palette: New project…"}) || got[1].Subject != "Routines: don't reap\tyet" {
		t.Fatalf("got %+v", got)
	}
	if got := parseLog(""); len(got) != 0 {
		t.Fatalf("empty log: %+v", got)
	}
}
