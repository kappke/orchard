//go:build linux

package ports

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Listening returns one listener per port, owned by the lowest pid that
// holds the socket (forked workers share their parent's socket), read from
// /proc. Only processes whose fds we can read (our own) are found.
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
			environ, _ := os.ReadFile(dir + "/environ")
			socket, pane := ParseTmuxEnv(string(environ))
			byPort[port] = Listener{Port: port, PID: pid, Cmd: command(dir), Cwd: cwd, TmuxSocket: socket, TmuxPane: pane}
		}
	}
	return collect(byPort)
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
