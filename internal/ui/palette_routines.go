package ui

import (
	"errors"
	"fmt"
	"io"
	"os/exec"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"orchard/internal/config"
	"orchard/internal/routine"
	"orchard/internal/selfupdate"
	"orchard/internal/status"
)

// configCommands: editing the config file, and adding, listing and running
// routines and their past runs.
func (p *Palette) configCommands() []paletteItem {
	cmd := func(text string, act func() tea.Cmd) paletteItem {
		return paletteItem{name: text, glyph: dimStyle.Render("›"), act: act}
	}
	items := []paletteItem{
		cmd("Edit config ("+tildePath(config.Path())+")", p.editConfig),
		cmd("Update orchard (git pull + build)", p.update),
	}
	if commits := selfupdate.Load().Commits; len(commits) > 0 {
		items = append(items, cmd("What's new in orchard (last update)", func() tea.Cmd { return p.showChangelog(commits) }))
	}
	items = append(items,
		paletteItem{name: "New routine…", glyph: primaryStyle.Render("›"), style: primaryStyle, act: p.newRoutine},
	)
	if len(p.cfg.Routines) > 0 {
		items = append(items,
			cmd("Routines", func() tea.Cmd { return p.pick("routine", p.routineItems(p.routineActions)) }),
			cmd("Run routine…", func() tea.Cmd { return p.pick("run", p.routineItems(p.runRoutine)) }),
		)
	}
	if len(p.cfg.Routines) > 0 || len(p.executions) > 0 {
		items = append(items, cmd("Routine runs", func() tea.Cmd { return p.pick("runs", p.executionItems("")) }))
	}
	return items
}

// update starts `orchard update` detached and shows a spinner until it
// ends; enter leaves it running in the background, with the sidebar showing
// it from then on.
func (p *Palette) update() tea.Cmd {
	if err := selfupdate.Start(); err != nil {
		p.msg = "error: " + err.Error()
		return nil
	}
	p.updating = true
	return spinTick()
}

func (p *Palette) updateTick() tea.Cmd {
	switch s := selfupdate.Load(); s.Phase {
	case selfupdate.Running:
		p.spin++
		return spinTick()
	case selfupdate.Done:
		if len(s.Commits) == 0 {
			return tea.Quit
		}
		p.updating = false
		return p.showChangelog(s.Commits)
	default:
		p.updating = false
		p.msg = "error: " + s.Err
		return nil
	}
}

// showChangelog lists the commits an update pulled, newest first.
func (p *Palette) showChangelog(commits []selfupdate.Commit) tea.Cmd {
	items := make([]paletteItem, 0, len(commits))
	for _, c := range commits {
		items = append(items, paletteItem{name: c.Subject, detail: c.Hash, glyph: dimStyle.Render("•")})
	}
	if len(items) == 0 {
		items = append(items, paletteItem{name: "no new commits in the last update", glyph: dimStyle.Render("•")})
	}
	return p.pick(fmt.Sprintf("orchard: %d new commits", len(commits)), items)
}

// edit opens path in the configured editor inside the popup; done turns the
// editor's exit into the palette's result.
func (p *Palette) edit(path string, done func(error) tea.Msg) tea.Cmd {
	c := exec.Command("sh", "-c", p.cfg.Editor+` "$1"`, "sh", path)
	return tea.ExecProcess(c, done)
}

// editConfig opens the config file (created from the example when missing)
// and checks it parses once the editor exits.
func (p *Palette) editConfig() tea.Cmd {
	if err := config.EnsureFile(); err != nil {
		p.msg = "error: " + err.Error()
		return nil
	}
	return p.edit(config.Path(), func(err error) tea.Msg {
		if err != nil {
			return doneMsg{err: err}
		}
		cfg, err := config.Load()
		if err != nil {
			return configErrMsg{err}
		}
		return doneMsg{err: routine.StartDaemon(cfg)}
	})
}

// configErrMsg: the edited config doesn't load, so orchard (this palette
// included) would fail on its next start.
type configErrMsg struct{ err error }

// newRoutine asks for a routine's name, schedule, place (a folder, or a repo
// and branch) and brief, then appends it to the config.
func (p *Palette) newRoutine() tea.Cmd {
	r := &config.Routine{}
	// retry asks again with what was typed, showing why it was refused.
	retry := func(err error, label, input string, next func(string) tea.Cmd) tea.Cmd {
		p.msg = "error: " + err.Error()
		return p.askFor(label, input, next)
	}
	step := func(label, hint, initial string, next func(string) tea.Cmd) tea.Cmd {
		p.msg = ""
		p.askFor(label, initial, next)
		p.askHint = hint
		return nil
	}

	var name, schedule, folder, branch, brief func(string) tea.Cmd
	brief = func(text string) tea.Cmd {
		r.Brief = text
		if err := routine.Validate(*r); err != nil {
			return retry(err, "brief", text, brief)
		}
		return p.saveRoutine(*r)
	}
	askBrief := func() tea.Cmd {
		return step("brief", "what Claude does each run · multi-line: edit the config", "", brief)
	}
	folder = func(input string) tea.Cmd {
		dir, err := existingDir(input)
		if err != nil {
			return retry(err, "folder", input, folder)
		}
		r.Repo, r.Branch, r.Dir = "", "", tildePath(dir)
		return askBrief()
	}
	branch = func(text string) tea.Cmd {
		r.Branch = text
		return askBrief()
	}
	where := func() tea.Cmd {
		items := []paletteItem{{name: "Folder", detail: "no repo · session routine/" + r.Name, glyph: dimStyle.Render("›"),
			act: func() tea.Cmd { return step("folder", "", "~", folder) }}}
		for _, repo := range p.repos {
			items = append(items, paletteItem{name: repo.Name, glyph: dimStyle.Render("›"), act: func() tea.Cmd {
				r.Repo = repo.Name
				return step("branch", "empty: main checkout · {date} {time} make a fresh worktree per run", "", branch)
			}})
		}
		p.msg = ""
		return p.pick("runs in", items)
	}
	schedule = func(text string) tea.Cmd {
		if _, err := routine.Parse(text); err != nil {
			return retry(err, "schedule", text, schedule)
		}
		r.Schedule = text
		return where()
	}
	name = func(text string) tea.Cmd {
		switch _, taken := p.cfg.Routine(text); {
		case text == "":
			return retry(errors.New("empty name"), "name", text, name)
		case taken:
			return retry(fmt.Errorf("routine %s exists", text), "name", text, name)
		}
		r.Name = text
		return step("schedule", "minute hour day month weekday (0 9 * * mon), or @hourly @daily @weekly", "", schedule)
	}
	return step("routine name", "", "", name)
}

func (p *Palette) saveRoutine(r config.Routine) tea.Cmd {
	p.msg = "saving " + r.Name + "…"
	return func() tea.Msg {
		if err := config.AppendRoutine(r); err != nil {
			return doneMsg{err: err}
		}
		cfg, err := config.Load()
		if err != nil {
			return doneMsg{err: err}
		}
		return doneMsg{err: routine.StartDaemon(cfg)}
	}
}

// routineItems lists the routines with their schedule and next run; picking
// one runs act on it.
func (p *Palette) routineItems(act func(config.Routine) tea.Cmd) []paletteItem {
	now := time.Now()
	var items []paletteItem
	for _, r := range p.cfg.Routines {
		it := paletteItem{name: r.Name, detail: r.Schedule + "  " + tildePath(routine.Where(r)),
			glyph: dimStyle.Render("›"), act: func() tea.Cmd { return act(r) }}
		switch next, err := routine.Next(r, now); {
		case err != nil:
			it.hint, it.glyph = "invalid", dangerStyle.Render("✗")
		case !next.IsZero():
			it.hint = "next " + next.Format("Mon 01-02 15:04")
		}
		items = append(items, it)
	}
	return items
}

func (p *Palette) routineActions(r config.Routine) tea.Cmd {
	items := []paletteItem{{name: "Run now", glyph: primaryStyle.Render("›"), style: primaryStyle,
		act: func() tea.Cmd { return p.runRoutine(r) }}}
	if runs := p.executionItems(r.Name); len(runs) > 0 {
		items = append(items, paletteItem{name: fmt.Sprintf("Past runs (%d)", len(runs)), glyph: dimStyle.Render("›"),
			act: func() tea.Cmd { return p.pick("runs of "+r.Name, runs) }})
	}
	items = append(items, paletteItem{name: "Edit config", glyph: dimStyle.Render("›"), act: p.editConfig})
	return p.pick(r.Name, items)
}

func (p *Palette) runRoutine(r config.Routine) tea.Cmd {
	if err := routine.Validate(r); err != nil {
		p.msg = "error: " + err.Error()
		return nil
	}
	p.msg = "starting " + r.Name + "…"
	cfg := p.cfg
	return func() tea.Msg { return doneMsg{err: routine.Run(cfg, io.Discard, r, time.Now())} }
}

// executionItems lists past runs (of one routine, or all for ""), newest
// first. A running one switches to its session, a finished one opens its
// saved output; failed and ended ones only show their status.
func (p *Palette) executionItems(name string) []paletteItem {
	latest := map[string]bool{} // sessions whose newest run was already listed
	var items []paletteItem
	for _, e := range p.executions {
		if name != "" && e.Routine != name {
			continue
		}
		newest := !latest[e.Session]
		latest[e.Session] = true
		it := paletteItem{name: e.Routine, detail: e.Start.Format("Mon 2006-01-02 15:04")}
		switch {
		case e.Error != "":
			it.glyph, it.hint = dangerStyle.Render("✗"), "failed: "+truncate(e.Error, 40)
		case !e.End.IsZero() && e.Log != "":
			it.glyph, it.hint = idleStyle.Render("✓"), "done "+e.End.Format("15:04")+" · open output"
			it.act = func() tea.Cmd { return p.edit(e.Log, func(err error) tea.Msg { return doneMsg{err: err} }) }
		case !e.End.IsZero():
			it.glyph, it.hint = idleStyle.Render("✓"), "done "+e.End.Format("15:04")
		case newest && p.sessions[e.Session]:
			st := p.states[status.Key(p.cfg.Socket, e.Session)]
			it.glyph, it.hint = stateGlyph(true, st), "running in "+e.Session
			it.act = func() tea.Cmd { return p.switchTo(e.Session) }
		case e.Existed:
			it.glyph, it.hint = dimStyle.Render("→"), "sent to open "+e.Session
		default:
			it.glyph, it.hint = dimStyle.Render("·"), "ended, no output saved"
		}
		if name != "" {
			it.name, it.detail = it.detail, ""
		}
		items = append(items, it)
	}
	return items
}

// inputFooter for an open input: what to type, then the keys.
func (p *Palette) inputFooter() string {
	if p.askHint == "" {
		return "enter ok · esc back"
	}
	return p.askHint + " · enter ok · esc back"
}
