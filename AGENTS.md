# AGENTS.md

orchard: a Go (bubbletea) terminal workspace on tmux: a session per repo/worktree, with Claude Code status, PRs and ports in side panes. Single binary, `cmd/orchard`.

## Layout

- `internal/config` — TOML config, defaults, account glob matching. Defaults must stay in sync with `config.example.toml`.
- `internal/git` — repo discovery (`FindRepos`), `git worktree list --porcelain` parsing, worktree creation.
- `internal/tmux` — `Server{Socket}` wrapper around `tmux -L`, session naming. Always strips `TMUX`/`TMUX_PANE` for inner-server calls.
- `internal/status` — per-session JSON state files; `Hook` is the Claude Code hook entry point.
- `internal/hooks` — `orchard install`: hooks and allow rules in each `CLAUDE_CONFIG_DIR/settings.json` (recognizes its own hooks by `orchard hook <event>`), plus the embedded `skill/SKILL.md` (orchard-delegate). Edit the skill there and re-run `orchard install`.
- `internal/launch` — creates the outer `-L orchard` session; `outer.tmux.conf` is embedded.
- `internal/ui` — the sidebar model.
- `internal/workspace` — repo lookup, `Ensure` (create the session for a worktree) and `AddWorktree` (git worktree + `[[setup]]` copy/link/run from the main checkout); shared by the UI and the CLI. Always create worktrees through `workspace.AddWorktree`, not `git.AddWorktree`, so setup applies. `chat.go`: chat naming (`ChatName`, `NameChat` via Haiku, `RenameChat`), `RenameSession` (tmux + status + inbox) and `Detach` (run `orchard <args>` in its own session).
- `internal/delegate` — agent CLI (`list`, `spawn`, `send`, `report`) and `Hook`, the Claude Code hook handler.
- `internal/routine` — `[[routines]]`: cron parser (`Parse`, `Matches`, `Next`), `Run` (via `delegate.Spawn`), and the scheduler `Daemon`.
- `internal/inbox` — queued messages and spawn metadata (parent session), keyed like status files.
- `internal/notify` — desktop notifications (notify-send, else busctl).
- `internal/github` — open PRs via the `gh` CLI, check rollup summary.
- `internal/ports` — listening TCP ports with owning process, from `/proc` (Linux only).

## Decisions

- Nested tmux: outer `-L orchard` (sidebar pane 0, inner client pane 1, rightbar pane 2), inner `-L <socket>` (default `work`). Outer panes carry `@orchard-role` (`sidebar`/`work`/`rightbar`); the UIs find the inner client by role (`tmux.WorkPanes`). The launcher recreates the layout when sidebar or work is missing and re-adds a missing rightbar on reattach.
- Accounts: sessions get `CLAUDE_CONFIG_DIR` only for accounts outside `~/.claude` (`Account.IsDefaultDir`). Set to `~/.claude`, Claude reads `~/.claude/.claude.json` instead of `~/.claude.json`, losing user/local MCP servers added with `claude mcp add`. Inner-server calls also drop it from the environment, so a server started from inside a session doesn't pass that account to every session.
- Session names: `repo` for the main worktree, `repo/<worktree dir>` for linked ones. Uses the directory, not the branch, so names survive checkouts.
- Status files are keyed `<socket>/<session>` so other tmux servers can't collide.
- Repo discovery checks for `.git` before applying prune names, and never descends into a repo.
- Visible repos live in `~/.config/orchard/projects` (plain path list, not TOML, so the UI can rewrite it without touching config comments). Empty = show all.
- Base = the repo's default branch (`origin/HEAD`, else local `main`/`master`), not the main checkout. `ListWorktrees` puts it first; when no worktree has it, a `Missing` placeholder stands in (enter creates the worktree; the CLI skips it). Use `Repo.Main()` for the main checkout, never `Worktrees[0]`.
- Sidebar layout: lazydocker-style boxed panels, `[1] Sessions` (running sessions, `sessionOrder`: repo sessions, then sessions matching no worktree by name, as `row.session`; spawned sessions nested under their parent) above `[2] Repos`; `1`–`4` focus a panel, jumping to the other pane when needed (`tmux.FocusRole` selects it and passes the key on), focused border is blue bold (matches the inner tmux bar) and plain while the work pane has focus, the cursor row is reversed in the focused panel and only magenta bold text elsewhere (blue is taken by the current session), the right border doubles as a scrollbar. Too short for both → only the focused panel.
- Rightbar (`orchard rightbar`, `internal/ui/rightbar.go`): `[3] Pull requests` for the current session's tree (root = the session that spawned the rest; `gh pr list --head <branch>`, at most every 60s per worktree, cached by worktree path in `$XDG_STATE_HOME/orchard/prs.json` and shown stale while refreshing; `r` forces), `[4] Ports` for the same tree, each listener under the session whose worktree holds its cwd (sessions at `$HOME` and Claude's own listeners are skipped). Each source polls on its own timer (current session 300ms, sessions 2s, ports 3s) so none waits on another. Fixed width `rightbar_width`, re-applied by `sidebar-width restore`.
- `root` is one folder or a list (`config.Roots`). Tree folders and colliding repo names come from `git.RelPath`: relative to the deepest containing root, prefixed by the root's basename only when there are several roots, so single-root names and sessions are unchanged.
- Two views: picked repos as a flat list, and `a` (all) as a folder tree under the roots, one top-level folder per root when there are several (`internal/ui/tree.go`). Folder rows have `repo == -1`.
- Panel cycling: `Tab` / `Shift+Tab` walk `[1]` → `[2]` → work → `[3]` → `[4]` from every pane, so apps in the work pane never receive Tab. The sidebar and rightbar step through their own panels and hand focus on at the ends (`tmux.FocusRole`). From the work pane, outer.tmux.conf unzooms, then types `3` (or `1` without a rightbar) / `2` into the leftmost/rightmost pane *before* `select-pane`: typed after, the focus-in event is lost and the panel stays unhighlighted. Alt+Tab is not bound.
- Palette (`orchard palette`, `internal/ui/palette.go`): `C-p` in outer.tmux.conf opens it in a `display-popup`, whose command gets no format expansion (the shell reads `@orchard-exe`) and no `TMUX_PANE` (`tmux.currentPane` falls back to the client's active pane). Default list: sessions and worktrees, fuzzy-matched, plus "New chat: <query>" (a repo-less session in `chat_dir`, default `~/chats`, not `~`: Claude Code never persists trust for the home folder; with Claude started on the text, first named by `workspace.ChatName` from its first words, then renamed by a detached `orchard chat-name` that asks Haiku via `claude -p --model haiku --setting-sources=` (no SDK dependency; user settings skipped so hooks and CLAUDE.md stay out; ~2s); `chat`, `chat-2`, … without text). A leading `>` lists commands; new chats go to `chat_dir`, the current session's folder or a typed folder (no per-repo chat entries). It exits after an action succeeds; errors stay on screen.
- `q`/`Q` kill the outer server (no detach: the layout is cheap to rebuild); the inner server is never touched. The launcher recreates the outer session if the sidebar pane is gone.
- Sidebar width: saved to `$XDG_STATE_HOME/orchard/sidebar-width` only on deliberate resizes (`<`/`>`, border drag binding). Never save from resize hooks: unzoom after a terminal resize reports a scaled width. Window/client resize hooks and unzoom call `orchard sidebar-width restore`.
- Messages are never typed into a busy Claude (a permission prompt would take the text as its answer). They are typed (bracketed paste) only when the status is idle; otherwise the Stop hook returns `{"decision":"block","reason":<messages>}`. The inbox claims each file by rename, so it is never delivered twice.
- Notifications only for unwatched sessions (`Server.Watched`), and only on state changes. Parent→child messages don't notify; reports do.
- `orchard hook` never fails and never loads config: it must not slow or break Claude.
- Routines: one scheduler per user (`orchard routine daemon`, flock on `$XDG_STATE_HOME/orchard/routines.lock`), started detached by the launcher when routines exist, logging to `routines.log`. It wakes each minute, reloads the config, and fires matching routines not already run that minute (`routines.json` holds last runs). Missed runs are skipped. Routine sessions have no parent; repo-less ones are named `routine/<name>` and run in `dir`. `inbox.Meta.Routine` marks them: the Stop hook starts `orchard routine reap` detached (a hook can't kill its own session), which saves the scrollback to `routines/<name>/` and kills the session, unless it is watched, has queued messages or is no longer idle. Worktrees are kept.
- Sessions outside repos: `n` in the sidebar opens one in any folder with the configured windows (`workspace.EnsureAt`), asking for a name (default: the folder's). `R` in `[1]` renames them; repo sessions can't be renamed since their names come from the worktree. A rename moves the status file, inbox and meta, and repoints children's `Meta.Parent` (`status.Rename`, `inbox.Rename`).
- Dependencies: bubbletea, lipgloss, BurntSushi/toml only. Polling (2s) instead of fsnotify.

## Testing

`go test ./...` covers parsing, naming, globs and hook merging. To test the UI end to end, run outer/inner tmux on throwaway sockets with `XDG_CONFIG_HOME`/`XDG_RUNTIME_DIR` pointed at a temp dir, then drive it with `send-keys` and `capture-pane`.
