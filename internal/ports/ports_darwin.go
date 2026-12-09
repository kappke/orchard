package ports

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Listening returns one listener per port, from lsof: one call for the
// listening sockets, one for the owners' working directories, and ps for
// their names (lsof's is the kernel's p_comm: Claude Code shows as its
// version, "2.1.339"). Without root lsof only sees our own processes, like
// /proc on Linux.
func Listening() []Listener {
	// lsof exits 1 when nothing matches; the output is all that matters.
	out := lsof("-nP", "-iTCP", "-sTCP:LISTEN", "-F", "pcn")
	byPort := ParseLsof(out)
	if len(byPort) == 0 {
		return nil
	}
	seen := map[int]bool{}
	var pids []string
	for _, l := range byPort {
		if !seen[l.PID] {
			seen[l.PID] = true
			pids = append(pids, strconv.Itoa(l.PID))
		}
	}
	list := strings.Join(pids, ",")
	cwds := ParseLsofCwd(lsof("-a", "-d", "cwd", "-p", list, "-F", "pn"))
	names := ParsePsComm(run("ps", "-o", "pid=,comm=", "-p", list))
	for port, l := range byPort {
		l.Cwd = cwds[l.PID]
		if name := names[l.PID]; name != "" {
			l.Cmd = name
		}
		byPort[port] = l
	}
	return collect(byPort)
}

func lsof(args ...string) string { return run("lsof", args...) }

func run(name string, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, name, args...).Output()
	return string(out)
}
