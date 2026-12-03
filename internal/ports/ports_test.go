package ports

import "testing"

func TestParseTCP(t *testing.T) {
	data := `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 12345 1 0000000000000000 100 0 0 10 0
   1: 0100007F:1F91 0100007F:9C40 01 00000000:00000000 00:00000000 00000000  1000        0 12346 1 0000000000000000 20 4 30 10 -1
   2: 00000000:1435 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 0 1 0000000000000000 100 0 0 10 0
`
	got := ParseTCP(data)
	if len(got) != 1 || got[12345] != 8080 {
		t.Fatalf("got %v, want {12345: 8080}", got)
	}
}

func TestOwner(t *testing.T) {
	dirs := map[string]string{"app": "/p/app", "app/wt": "/p/app/.worktrees/wt", "apple": "/p/apple"}
	for cwd, want := range map[string]string{
		"/p/app":                   "app",
		"/p/app/web":               "app",
		"/p/app/.worktrees/wt/api": "app/wt",
		"/p/apple":                 "apple",
		"/p/other":                 "",
	} {
		if got := Owner(cwd, dirs); got != want {
			t.Errorf("Owner(%q) = %q, want %q", cwd, got, want)
		}
	}
}
