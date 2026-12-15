// Package routine runs the [[routines]] from the config: scheduled Claude
// sessions, fired by `orchard routine daemon`.
package routine

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"orchard/internal/config"
	"orchard/internal/delegate"
	"orchard/internal/inbox"
	"orchard/internal/notice"
	"orchard/internal/notify"
	"orchard/internal/status"
	"orchard/internal/tmux"
)

// Run starts r now, recording the run in the history.
func Run(cfg *config.Config, out io.Writer, r config.Routine, now time.Time) error {
	spawned, err := spawn(cfg, out, r, now)
	saveLastRun(r.Name, now, err)
	e := Execution{Routine: r.Name, Session: spawned.Session, Start: now, Existed: spawned.Existed}
	if err != nil {
		e.Error = err.Error()
	}
	appendEvent(e)
	return err
}

func spawn(cfg *config.Config, out io.Writer, r config.Routine, now time.Time) (delegate.Spawned, error) {
	brief := r.Brief
	if r.BriefFile != "" {
		data, err := os.ReadFile(r.BriefFile)
		if err != nil {
			return delegate.Spawned{}, err
		}
		brief = string(data)
	}
	opts := delegate.SpawnOpts{Brief: brief, Routine: r.Name, Agent: r.Agent, Model: r.Model}
	if r.Repo == "" {
		opts.Dir, opts.Session = r.Dir, "routine/"+r.Name
	} else {
		opts.Repo, opts.Branch, opts.Here = r.Repo, Expand(r.Branch, now), r.Branch == ""
	}
	return delegate.New(cfg, out).Spawn(opts)
}

// Expand fills {date} (2006-01-02) and {time} (1504) in a branch template.
func Expand(branch string, now time.Time) string {
	return strings.NewReplacer("{date}", now.Format("2006-01-02"), "{time}", now.Format("1504")).Replace(branch)
}

func Validate(r config.Routine) error {
	if r.Name == "" {
		return errors.New("routine without a name")
	}
	if _, err := Parse(r.Schedule); err != nil {
		return fmt.Errorf("routine %s: %w", r.Name, err)
	}
	if strings.TrimSpace(r.Brief) == "" && r.BriefFile == "" {
		return fmt.Errorf("routine %s: needs brief or brief_file", r.Name)
	}
	if r.Repo == "" && r.Branch != "" {
		return fmt.Errorf("routine %s: branch needs a repo", r.Name)
	}
	return nil
}

// Where describes the folder a routine runs in.
func Where(r config.Routine) string {
	switch {
	case r.Repo == "":
		return r.Dir
	case r.Branch == "":
		return r.Repo + " (main checkout)"
	}
	return r.Repo + " @ " + r.Branch
}

// Next is the routine's next run after now (zero when its schedule never
// matches again), or why it can't run.
func Next(r config.Routine, now time.Time) (time.Time, error) {
	if err := Validate(r); err != nil {
		return time.Time{}, err
	}
	s, _ := Parse(r.Schedule)
	return s.Next(now), nil
}

// LastRun is the outcome of a routine's latest run, kept in
// $XDG_STATE_HOME/orchard/routines.json.
type LastRun struct {
	Time  time.Time `json:"time"`
	Error string    `json:"error,omitempty"`
}

func statePath() string { return filepath.Join(config.StateDir(), "routines.json") }

func LoadLastRuns() map[string]LastRun {
	runs := map[string]LastRun{}
	if data, err := os.ReadFile(statePath()); err == nil {
		_ = json.Unmarshal(data, &runs)
	}
	return runs
}

func saveLastRun(name string, t time.Time, runErr error) {
	runs := LoadLastRuns()
	lr := LastRun{Time: t}
	if runErr != nil {
		lr.Error = runErr.Error()
	}
	runs[name] = lr
	data, _ := json.MarshalIndent(runs, "", "  ")
	if err := os.MkdirAll(config.StateDir(), 0o700); err != nil {
		return
	}
	tmp := statePath() + ".tmp"
	if os.WriteFile(tmp, data, 0o600) == nil {
		_ = os.Rename(tmp, statePath())
	}
}

// List prints each routine with its schedule, next and last run.
func List(cfg *config.Config, out io.Writer) error {
	if len(cfg.Routines) == 0 {
		fmt.Fprintln(out, "no routines; add [[routines]] to", config.Path())
		return nil
	}
	runs := LoadLastRuns()
	now := time.Now()
	routines := append([]config.Routine(nil), cfg.Routines...)
	sort.SliceStable(routines, func(i, j int) bool { return routines[i].Name < routines[j].Name })
	for _, r := range routines {
		next := "-"
		if t, err := Next(r, now); err != nil {
			next = "invalid: " + err.Error()
		} else if !t.IsZero() {
			next = t.Format("Mon 2006-01-02 15:04")
		}
		last := "never"
		if lr, ok := runs[r.Name]; ok {
			last = lr.Time.Format("Mon 2006-01-02 15:04")
			if lr.Error != "" {
				last += " (failed: " + lr.Error + ")"
			}
		}
		fmt.Fprintf(out, "%s  [%s]  %s\n  next: %s\n  last: %s\n  logs: %s\n", r.Name, r.Schedule, Where(r), next, last, LogDir(r.Name))
	}
	if !DaemonRunning() {
		fmt.Fprintln(out, "\nthe scheduler is not running; `orchard` starts it, or run `orchard routine daemon`")
	}
	return nil
}

func lockPath() string { return filepath.Join(config.StateDir(), "routines.lock") }

// lock takes the scheduler lock, so only one daemon fires routines. The lock
// is released when the process exits.
func lock() (*os.File, error) {
	if err := os.MkdirAll(config.StateDir(), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(lockPath(), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func DaemonRunning() bool {
	f, err := lock()
	if err != nil {
		return errors.Is(err, syscall.EWOULDBLOCK)
	}
	f.Close()
	return false
}

// Daemon fires routines whose schedule matches the current minute. It
// reloads the config every minute, so edits apply without a restart.
// Runs missed while it was down are skipped, as with cron.
func Daemon(out io.Writer) error {
	f, err := lock()
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return errors.New("the routine scheduler is already running")
	}
	if err != nil {
		return err
	}
	defer f.Close()
	fmt.Fprintf(out, "%s scheduler started (pid %d)\n", time.Now().Format(time.DateTime), os.Getpid())
	if cfg, err := config.Load(); err == nil {
		for _, r := range cfg.Routines {
			if err := Validate(r); err != nil {
				fmt.Fprintf(out, "skipping invalid %v\n", err)
			}
		}
	}

	for {
		now := time.Now()
		time.Sleep(now.Truncate(time.Minute).Add(time.Minute).Sub(now))
		tick(out, time.Now().Truncate(time.Minute))
	}
}

// StartDaemon starts `orchard routine daemon` in the background, detached
// from the terminal and logging to routines.log, unless there are no
// routines or it is already running.
func StartDaemon(cfg *config.Config) error {
	if len(cfg.Routines) == 0 || DaemonRunning() {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	log, err := os.OpenFile(filepath.Join(config.StateDir(), "routines.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer log.Close()
	cmd := exec.Command(exe, "routine", "daemon")
	cmd.Stdout, cmd.Stderr = log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func tick(out io.Writer, minute time.Time) {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(out, "%s config: %v\n", minute.Format(time.DateTime), err)
		return
	}
	runs := LoadLastRuns()
	for _, r := range cfg.Routines {
		if err := Validate(r); err != nil {
			continue
		}
		s, _ := Parse(r.Schedule)
		if !s.Matches(minute) || !runs[r.Name].Time.Before(minute) {
			continue
		}
		fmt.Fprintf(out, "%s running %s\n", minute.Format(time.DateTime), r.Name)
		if err := Run(cfg, out, r, minute); err != nil {
			fmt.Fprintf(out, "%s %s failed: %v\n", minute.Format(time.DateTime), r.Name, err)
		}
	}
}

// logTimeLayout names a saved output after its session's start time.
const logTimeLayout = "2006-01-02T15-04-05"

// LogDir holds the saved output of a routine's runs.
func LogDir(name string) string {
	return filepath.Join(config.StateDir(), "routines", strings.ReplaceAll(name, "/", "_"))
}

// Reap ends a routine's session once its Claude finished (called detached by
// the Stop hook): it saves the pane's scrollback to the routine's log dir,
// kills the session and drops its status and inbox. Messages that arrived
// meanwhile keep it alive.
func Reap(key, pane string) error {
	time.Sleep(time.Second)
	socket, session, ok := strings.Cut(key, "/")
	meta, hasMeta := inbox.LoadMeta(key)
	if !ok || !hasMeta || meta.Routine == "" || inbox.Count(key) > 0 {
		return nil
	}
	if st, _ := status.Read(key); st.State != status.Idle {
		return nil
	}
	srv := tmux.Server{Socket: socket}
	logPath := ""
	if out, err := srv.Output("capture-pane", "-p", "-J", "-S", "-", "-t", pane); err == nil {
		dir := LogDir(meta.Routine)
		if os.MkdirAll(dir, 0o700) == nil {
			logPath = filepath.Join(dir, meta.Created.Format(logTimeLayout)+".log")
			_ = os.WriteFile(logPath, []byte(out+"\n"), 0o600)
		}
	}
	err := srv.Kill(session)
	appendEvent(Execution{Routine: meta.Routine, Session: session, End: time.Now(), Log: logPath})
	status.Remove(key)
	inbox.Forget(key)
	title := publish(meta.Routine, session, meta.Created, logPath)
	notify.Send("orchard: routine "+meta.Routine+" finished", title)
	return err
}

// publish links the run's output to the notices its session posted, or
// posts one saying it finished when Claude posted none. It returns the
// title of the run's newest notice.
func publish(name, session string, start time.Time, logPath string) string {
	posted := notice.BySession(session, start)
	for _, n := range posted {
		if logPath != "" {
			_ = notice.Update(n.ID, func(n *notice.Notice) { n.Log = logPath })
		}
	}
	if len(posted) > 0 {
		return posted[0].Title
	}
	n := notice.Notice{Title: "Routine " + name + " finished", Body: "It posted no results; the output has the whole session.",
		Session: session, Routine: name, Log: logPath}
	if logPath == "" {
		n.Body = "It posted no results, and its output could not be saved."
	}
	_, _ = notice.Post(n)
	return n.Title
}
