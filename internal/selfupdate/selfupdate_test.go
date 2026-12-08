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
