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
	dirs := map[string]string{
		"app": "/p/app", "app/wt": "/p/app/.worktrees/wt", "apple": "/p/apple",
		"chat": "/p/shared", "reviews": "/p/shared",
	}
	for cwd, want := range map[string]string{
		"/p/app":                   "app",
		"/p/app/web":               "app",
		"/p/app/.worktrees/wt/api": "app/wt",
		"/p/apple":                 "apple",
		"/p/other":                 "",
		"/p/shared/web":            "",
	} {
		if got := Owner(cwd, dirs); got != want {
			t.Errorf("Owner(%q) = %q, want %q", cwd, got, want)
		}
	}
}

func TestParseTmuxEnv(t *testing.T) {
	socket, pane := ParseTmuxEnv("PWD=/p\x00TMUX=/run/user/1000/tmux-1000/work,466676,19\x00TMUX_PANE=%55\x00")
	if socket != "/run/user/1000/tmux-1000/work" || pane != "%55" {
		t.Fatalf("got %q %q", socket, pane)
	}
	if socket, pane := ParseTmuxEnv("PWD=/p\x00"); socket != "" || pane != "" {
		t.Fatalf("no tmux: got %q %q", socket, pane)
	}
}

func TestParseLsof(t *testing.T) {
	out := "p613\ncControlCenter\nf8\nn*:7000\nf9\nn[::]:7000\n" +
		"p900\ncnode\nf20\nn127.0.0.1:5173\nf21\nn[::1]:5173\n" +
		"p800\ncnode\nf3\nn*:5173\n" +
		"p0\ncbogus\nn*:1\n"
	got := ParseLsof(out)
	want := map[int]Listener{
		7000: {Port: 7000, PID: 613, Cmd: "ControlCenter"},
		5173: {Port: 5173, PID: 800, Cmd: "node"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for port, l := range want {
		if got[port] != l {
			t.Errorf("port %d: got %+v, want %+v", port, got[port], l)
		}
	}
}

func TestParseLsofCwd(t *testing.T) {
	got := ParseLsofCwd("p613\nfcwd\nn/\np900\nfcwd\nn/Users/me/app web\n")
	if len(got) != 2 || got[613] != "/" || got[900] != "/Users/me/app web" {
		t.Fatalf("got %v", got)
	}
}

func TestParsePsComm(t *testing.T) {
	got := ParsePsComm("  613 /System/Library/CoreServices/ControlCenter.app/Contents/MacOS/ControlCenter\n" +
		"16341 claude\n  700 /Applications/Visual Studio Code.app/Contents/MacOS/Electron\n\n")
	want := map[int]string{613: "ControlCenter", 16341: "claude", 700: "Electron"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for pid, name := range want {
		if got[pid] != name {
			t.Errorf("pid %d: got %q, want %q", pid, got[pid], name)
		}
	}
}
