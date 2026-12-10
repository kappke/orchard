// Package ports lists listening TCP ports with the process that owns each:
// from /proc on Linux, from lsof on macOS; elsewhere it returns nothing.
package ports

import (
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type Listener struct {
	Port int
	PID  int
	Cmd  string
	Cwd  string
	// TmuxSocket and TmuxPane come from the process's $TMUX and $TMUX_PANE
	// (Linux only): processes that left their pane's process tree (detached
	// by a container runtime, a daemonizing script) still carry them.
	TmuxSocket, TmuxPane string
	// Session runs the process in one of its panes; set by the caller, since
	// this package doesn't know tmux.
	Session string
}

// ParseTmuxEnv reads a NUL-separated environment (/proc/<pid>/environ) and
// returns the tmux socket path from $TMUX and the pane from $TMUX_PANE.
func ParseTmuxEnv(environ string) (socket, pane string) {
	for _, kv := range strings.Split(environ, "\x00") {
		if v, ok := strings.CutPrefix(kv, "TMUX="); ok {
			socket, _, _ = strings.Cut(v, ",")
		} else if v, ok := strings.CutPrefix(kv, "TMUX_PANE="); ok {
			pane = v
		}
	}
	return socket, pane
}

// collect drops Claude Code's own IDE/MCP listeners, which would show in
// every session, and sorts the rest by port.
func collect(byPort map[int]Listener) []Listener {
	out := make([]Listener, 0, len(byPort))
	for _, l := range byPort {
		if !strings.Contains(l.Cmd, "claude") {
			out = append(out, l)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Port < out[j].Port })
	return out
}

// ParseLsof reads `lsof -F pcn` output for listening TCP sockets and returns
// one listener per port, owned by the lowest pid (forked workers share their
// parent's socket). Cwd is left empty. Addresses look like *:8080,
// 127.0.0.1:8080 or [::1]:8080.
func ParseLsof(out string) map[int]Listener {
	byPort := map[int]Listener{}
	var pid int
	var cmd string
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		val := line[1:]
		switch line[0] {
		case 'p':
			pid, _ = strconv.Atoi(val)
			cmd = ""
		case 'c':
			cmd = val
		case 'n':
			i := strings.LastIndex(val, ":")
			port, err := strconv.Atoi(val[i+1:])
			if i < 0 || err != nil || pid == 0 {
				continue
			}
			if l, seen := byPort[port]; seen && l.PID < pid {
				continue
			}
			byPort[port] = Listener{Port: port, PID: pid, Cmd: cmd}
		}
	}
	return byPort
}

// ParseLsofCwd reads `lsof -d cwd -F pn` output and returns pid → cwd.
func ParseLsofCwd(out string) map[int]string {
	cwds := map[int]string{}
	var pid int
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		switch line[0] {
		case 'p':
			pid, _ = strconv.Atoi(line[1:])
		case 'n':
			if pid != 0 {
				cwds[pid] = line[1:]
			}
		}
	}
	return cwds
}

// ParsePsComm reads `ps -o pid=,comm=` output and returns pid → program
// name (the basename: comm is argv[0] or the executable's full path, which
// may hold spaces).
func ParsePsComm(out string) map[int]string {
	names := map[int]string{}
	for _, line := range strings.Split(out, "\n") {
		pidStr, comm, ok := strings.Cut(strings.TrimSpace(line), " ")
		pid, err := strconv.Atoi(pidStr)
		if comm = strings.TrimSpace(comm); ok && err == nil && comm != "" {
			names[pid] = filepath.Base(comm)
		}
	}
	return names
}

// ParseTCP reads /proc/net/tcp{,6} and returns socket inode → port for
// sockets in the LISTEN state.
func ParseTCP(data string) map[uint64]int {
	out := map[uint64]int{}
	for _, line := range strings.Split(data, "\n")[1:] {
		f := strings.Fields(line)
		if len(f) < 10 || f[3] != "0A" {
			continue
		}
		_, hexPort, ok := strings.Cut(f[1], ":")
		port, err := strconv.ParseInt(hexPort, 16, 32)
		inode, err2 := strconv.ParseUint(f[9], 10, 64)
		if ok && err == nil && err2 == nil && inode != 0 {
			out[inode] = int(port)
		}
	}
	return out
}

// Owner returns the key whose directory contains cwd, preferring the
// deepest one, or "" when none does or when several keys share the deepest
// directory (sessions opened in the same folder): picking one would be a
// guess, and map order would change it on every refresh.
func Owner(cwd string, dirs map[string]string) string {
	best, bestDir, bestLen := "", "", -1
	tied := false
	for key, dir := range dirs {
		if dir == "" || (cwd != dir && !strings.HasPrefix(cwd, strings.TrimSuffix(dir, "/")+"/")) {
			continue
		}
		switch {
		case len(dir) > bestLen:
			best, bestDir, bestLen, tied = key, dir, len(dir), false
		case dir == bestDir:
			tied = true
		}
	}
	if tied {
		return ""
	}
	return best
}
