// Package ports lists listening TCP ports with the process that owns each,
// read from /proc (Linux only; elsewhere it returns nothing).
package ports

import (
	"os"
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
}

// Listening returns one listener per port, owned by the lowest pid that
// holds the socket (forked workers share their parent's socket). Only
// processes whose fds we can read (our own) are found.
func Listening() []Listener {
	inodes := map[uint64]int{}
	for _, f := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		if data, err := os.ReadFile(f); err == nil {
			for inode, port := range ParseTCP(string(data)) {
				inodes[inode] = port
			}
		}
	}
	if len(inodes) == 0 {
		return nil
	}
	byPort := map[int]Listener{}
	pids, _ := filepath.Glob("/proc/[0-9]*")
	for _, dir := range pids {
		pid, err := strconv.Atoi(filepath.Base(dir))
		if err != nil {
			continue
		}
		fds, err := os.ReadDir(dir + "/fd")
		if err != nil {
			continue
		}
		for _, fd := range fds {
			link, err := os.Readlink(dir + "/fd/" + fd.Name())
			if err != nil || !strings.HasPrefix(link, "socket:[") {
				continue
			}
			inode, err := strconv.ParseUint(strings.TrimSuffix(link[len("socket:["):], "]"), 10, 64)
			port, ok := inodes[inode]
			if err != nil || !ok {
				continue
			}
			if l, seen := byPort[port]; seen && l.PID < pid {
				continue
			}
			cwd, _ := os.Readlink(dir + "/cwd")
			byPort[port] = Listener{Port: port, PID: pid, Cmd: command(dir), Cwd: cwd}
		}
	}
	out := make([]Listener, 0, len(byPort))
	for _, l := range byPort {
		// Claude Code's own IDE/MCP listeners would show in every session.
		if !strings.Contains(l.Cmd, "claude") {
			out = append(out, l)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Port < out[j].Port })
	return out
}

// command is the program name from argv[0]; comm can be a renamed thread
// (node reports "MainThread").
func command(procDir string) string {
	if cmdline, err := os.ReadFile(procDir + "/cmdline"); err == nil {
		arg0, _, _ := strings.Cut(string(cmdline), "\x00")
		if arg0 = filepath.Base(strings.TrimSpace(arg0)); arg0 != "." && arg0 != "" {
			return strings.TrimPrefix(strings.TrimSuffix(arg0, "-wrapped"), ".")
		}
	}
	comm, _ := os.ReadFile(procDir + "/comm")
	return strings.TrimSpace(string(comm))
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
// deepest one, or "" when none does.
func Owner(cwd string, dirs map[string]string) string {
	best, bestLen := "", -1
	for key, dir := range dirs {
		if dir == "" {
			continue
		}
		if (cwd == dir || strings.HasPrefix(cwd, strings.TrimSuffix(dir, "/")+"/")) && len(dir) > bestLen {
			best, bestLen = key, len(dir)
		}
	}
	return best
}
