# orchard

**A terminal workspace for all your repos, worktrees and Claude Code agents.**

orchard turns one terminal into a workspace for everything under `~/projects`. Every repo and worktree gets its own tmux session, ready with Claude, a shell and your editor, and one keystroke takes you to any of them. Around your work sit:

- **Sessions and repos** on the left, with live Claude status: working, waiting on you, or idle
- **Pull requests and listening ports** in the sidebar, for the session you're in and every session it spawned
- **Agents that delegate:** Claude can split a task into new worktrees, message them, and get reports back, all nested under the session that started it

![orchard: sessions, repos, PRs and ports in the sidebar, Claude on the right](docs/demo.gif)

`●` Claude working · `!` Claude waiting for you · `○` session open, idle · blank = no session

`✉2` messages waiting to be delivered · `↳api` session spawned by `api` · repos with a live session always show, even when not picked

## Requirements

| program | version | for |
|---|---|---|
| [tmux](https://github.com/tmux/tmux) | 3.3+ (3.6+ for a blank pane divider; older ones draw it concealed) | everything |
| git | 2.17+ | repos and worktrees |
| Go | the version in `go.mod` | building |
| [Claude Code](https://docs.claude.com/en/docs/claude-code) | recent | the `ai` window, status hooks, agents |
| [gh](https://cli.github.com), logged in | 2.0+ | `[4] Pull requests` (optional) |
| `notify-send` or `busctl` | any | desktop notifications (optional, Linux) |

`orchard` checks tmux and git on start and refuses to run with a missing or older one. `[5] Ports` reads `/proc` on Linux and runs `lsof` and `ps` on macOS.

## Install

```sh
go build -o ~/.local/bin/orchard ./cmd/orchard
orchard                      # from a plain terminal (not inside tmux)
```

`orchard update` (or "Update orchard" in the `C-p` palette) pulls the clone it was built from, rebuilds it in place of the running binary, reinstalls the hooks and the orchard-delegate skill from it and restarts the sidebar on it (`orchard update <dir>` when the binary was built with `-trimpath`). Then it lists the commits it pulled in a popup, grouped by day. "Orchard changelog" in the palette lists the clone's history the same way (the last 300 commits), marking the ones the last update pulled as new; `enter` on a commit shows its whole message.

On every start, `orchard` sets up every account dir from the config, plus `$CLAUDE_CONFIG_DIR` when it's set (writing only what is missing or points at another binary; `orchard install` does the same by hand):
- status hooks in `settings.json` (backed up to `settings.json.orchard.bak` before each change)
- allow rules for `orchard list`, `spawn`, `agents`, `send`, `report` and `notice`, so agents can delegate without a permission prompt
- the `orchard-delegate` skill (`skills/orchard-delegate/SKILL.md`), which teaches agents to delegate work in other repos instead of editing them

`orchard uninstall` removes all three. The old names `install-hooks` / `remove-hooks` still work.

## Keys

| key | action |
|---|---|
| `j` / `k` | move |
| `1` – `5` | focus `[1] Agents` (shown when agents are configured), `[2] Sessions`, `[3] Repos`, `[4] Pull requests` or `[5] Ports` (unfolding it if folded). In `[4]` / `[5]`, `enter` opens the PR or `http://localhost:<port>` in the browser and `r` refreshes the PRs |
| `z` | fold the focused panel to its title line (or unfold it); its number or a click unfolds it. Remembered in `~/.local/state/orchard/folded-panels` |
| `Tab` | focus the work pane |
| `enter` | open the session (create if missing) and focus it; on a repo row, opens the main worktree |
| `h` / `l`, `space` | collapse / expand a folder or repo; `h` on something already collapsed jumps to its parent folder |
| `w` | new worktree for the selected repo: type a branch; an existing local/remote branch is checked out, otherwise it's created from HEAD |
| `n` | new session outside any repo: type a folder, then a name (defaults to the folder's); it gets the usual windows. Sessions outside repos (yours, `home`, repo-less routines) are listed under `[2] Sessions` |
| `R` | rename a session outside any repo (in `[2] Sessions`) |
| `x` | on a running session: kill it (asks y/N). On a worktree with no session: delete the worktree with `git worktree remove` (asks y/N; refused if it has changes; the branch is kept) |
| `/` | filter repos by name (`esc` clears) |
| `s` | pick / unpick the repo under the cursor; on a folder, picks every repo inside (or unpicks them all if they are all picked) |
| `a` | toggle between picked repos (flat list) and all repos (folder tree; picked repos show `✓`, folders show how many are picked) |
| `r` | rescan repos and worktrees |
| `N` | open the [notifications](#notifications); the footer shows `N <n> new` while some are unread |
| `?` | key help |
| `q` / `Q` | quit: shut down the sidebar layout. Project sessions on `-L work` keep running; `orchard` rebuilds the layout |
| `<` / `>` | make the sidebar narrower / wider (or drag the border with the mouse) |
| **`Alt+↑`** / **`Alt+↓`** | switch to the previous / next running session, in sidebar order. Works from the session pane too, and doesn't move focus |
| **`Alt+B`** / **`Alt+S`** | in a session: focus the sidebar · in the sidebar: hide it · hidden: show and focus it |
| **`Ctrl+P`** | popup from any pane, on the command list: *Jump to session…* first (enter lists sessions and worktrees to fuzzy-jump to; esc goes back); type a question and pick *Ask Claude* to start Claude on it in `chat_dir` (default `~/chats`: Claude Code never remembers trusting `~`); the other commands: *New chat* (in `chat_dir`), *New chat here* (the current session's folder), *New chat in repo…* (pick a repo, or type a path such as `~/notes` for any folder) (with several accounts, `Tab` picks which one the chat opens with, starting from the one the config assigns to its folder; each chat opens named after its first words, and Haiku renames it to a short topic a few seconds later; `chat`, `chat-2`, … without a prompt), new worktree (here or pick a repo), delete the current worktree or a picked one (refused when it has uncommitted changes; the branch stays; sessions running in it are killed), *New project…* (an empty git repo or a clone under `root`: a git URL, or `owner/repo` through `gh`, opened right away), kill the current session, its whole tree (the session that spawned the rest plus everything spawned from it) or a picked one, *Reopen closed session…* (the last 15 session trees you closed, each brought back whole with its Claude conversations resumed), *Notifications* (see [Notifications](#notifications)), *Edit config* (opens the config file in your editor, created from the example when missing; a config that no longer parses offers to reopen it), *New routine…*, *Routines*, *Run routine…* and *Routine runs* (see [Routines](#routines)), focus a panel, quit. Typing edits like a shell prompt (←/→ and `Ctrl+B`/`F` by character, `Alt`/`Ctrl`+←/→ and `Alt+B`/`F` by word, `Home`/`End`, `Ctrl+A`/`E`, `Ctrl+W`, `Alt+Backspace`, `Alt+D`, `Ctrl+U`, `Ctrl+K` in prompts) and long text wraps over several lines |

## Picking projects

Until you pick a repo, the sidebar shows every repo it finds. After the first `s`, it shows only your picks. To add more, press `a`, find a repo (`/` to filter), press `s`, then press `a` again.

Picks are saved to `~/.config/orchard/projects`: one path per line, `~` allowed, `#` comments. You can edit this file by hand; restart the sidebar to apply the changes.

To stop the project sessions too: `tmux -L work kill-server`.

Clicking a pane with the mouse also moves focus. In the sidebar a click opens the session or worktree under it (creating the session if needed) or expands / collapses a repo or folder; in `[4] Pull requests` and `[5] Ports` a click selects a row and a second click opens it; the wheel scrolls the panel under the pointer, and the row under it is highlighted. The `Ctrl+P` palette takes clicks, hover and the wheel too.

## How it works

- **Two tmux servers.** The outer server (`tmux -L orchard`) holds two panes: `orchard ui` (sessions, repos, and the open PRs (via `gh`) and listening ports of the current session's tree) and `tmux -L work attach`. It has no prefix and no status bar, so every key except `Alt+B` and `Ctrl+P` reaches the inner tmux. The inner server starts with orchard's defaults (mouse, focus events, no Esc delay, extended keys, true color, `detach-on-destroy off`, a blue status bar), then loads your own tmux config as tmux would (`/etc/tmux.conf`, `~/.tmux.conf`, `~/.config/tmux/tmux.conf`), so your settings win. `~/.config/orchard/inner.tmux.conf` replaces the defaults entirely. They apply when the inner server starts.
- **Sessions.** The main worktree's session is named `repo`; a linked worktree's is `repo/<dir>`. `.`, `:` and whitespace become `_`. Each new session gets windows `ai` (`claude`), `term` and `code` (`nvim .`), with `CLAUDE_CONFIG_DIR` set for the session.
- **Worktrees** created with `w` go to `<repo>.worktrees/<branch>` next to the repo (a `/` in the branch name becomes `-`). `[[setup]]` blocks in the config prepare them: copy files like `.env` from the main checkout, symlink paths, and run a command such as `bun install --frozen-lockfile` (see `internal/config/config.example.toml`). A failing step is shown, but the session still opens.
- **Refresh.** Sessions and status refresh every 2s. Worktree lists of the repos on screen refresh every 10s, so ones made in a terminal show up on their own. A session matching no known worktree (a fresh spawn) re-lists every repo right away. New repos still need `r`.
- **Status.** Claude Code hooks call `orchard hook <state>`. It looks up the tmux session of the pane Claude runs in and writes `$XDG_RUNTIME_DIR/orchard/<socket>%2F<session>.json`. The sidebar polls every 2s.

  | hook | state |
  |---|---|
  | SessionStart | idle |
  | Stop | idle, or deliver waiting messages (see below) |
  | StopFailure (the turn ended on an API error, e.g. "The response stopped arriving") | idle with the error: `✗` in the sidebar and a notification; the next prompt clears it. A routine's session closes as after Stop. A spawned session's parent (or whoever sent an agent its task) gets a message with the error and the `orchard send <session> "continue"` that retries it |
  | UserPromptSubmit, PostToolUse | working |
  | PermissionRequest, Notification (`permission_prompt`, `elicitation_dialog`) | waiting |
  | SessionEnd | removed |
- **Restore.** The sidebar saves the running sessions every 2s to `~/.local/state/orchard/sessions/<socket>.json`: folder, Claude conversation id (from the hooks), Claude account and parent session. When `orchard` starts a fresh work server (after `tmux kill-server`, a crash or a reboot), it recreates those sessions and resumes each Claude with `claude --resume <id>`. Claude windows with no recorded conversation get a plain shell; sessions whose folder is gone and routine sessions are skipped. `orchard restore` does the same for sessions missing from a running server. Each time a snapshot loses sessions (a crash, a fresh server, a kill), the previous one is kept as a backup first, up to 3 (`<socket>.1.json`, newest first): `orchard restore --list` shows them, `orchard restore <n>` brings back backup `n`.
- **Sleep.** `s` on a session in `[1]`/`[2]` (or Ctrl+P > "Sleep session tree", or `orchard sleep <session>`) closes it and every session it spawned, freeing their processes, and keeps them listed last, below an `asleep` divider, each sleeping tree as one dimmed `z` row with `+N` for the sessions folded under it. Enter on one (or opening it from `[3]`, Ctrl+P or `orchard wake`) reopens its whole tree where it was and resumes each Claude. Trees nobody looked at, typed in or had Claude working in for `sleep_after` (default `1h`, `"off"` disables) go to sleep by themselves; agents' chats, routine sessions, `home` and trees with a Claude waiting, Claude background tasks pending, a process running in a terminal (a dev server, tests; a window's own configured `cmd`, like the editor, doesn't count) or messages queued stay. An agent's chat comes back fresh when killed (`x`); `s` closes it until you open it or send it a task. A message or spawn to a sleeping session wakes it. `x` on a sleeping session forgets it. Kept in `~/.local/state/orchard/sleeping/<socket>.json`, so it survives reboots.

## Agents working across repos

An agent can hand work in other repos to new Claude sessions instead of editing them itself:

```sh
orchard list --json                                   # repos, worktrees, sessions, status
orchard spawn web --branch feat/accounts --brief "…"  # new worktree + session; Claude starts on the brief
orchard spawn web --here --brief "…"                  # same, in the main checkout
orchard spawn web --here --model haiku --brief "…"    # on another model (alias or full id)
orchard send web/feat-accounts "also keep /users"     # follow-up instructions
orchard report "done: renamed, redirect added"        # from a spawned session, to its parent
orchard notice "nightly deps: 3 outdated" --body -    # an entry in your notifications menu
```

- **`spawn`** creates `<repo>.worktrees/<branch>` (or reuses the worktree already on that branch), opens the session with that repo's account, and starts `claude` on a brief. The brief says where to work and how to report back. Your view stays where it is. If the session already exists, the brief is sent to it as a message. `--model` picks the Claude model (over an agent's `model`); restored sessions keep it.
- **Messages** (`send`, `report`) wait in an inbox (`$XDG_RUNTIME_DIR/orchard/inbox/`):
  - if the target's Claude is idle, the message is typed in straight away
  - if it is working or waiting on you, the message goes in when it finishes its turn: the Stop hook hands it to Claude as its next instruction
- **Desktop notifications** for sessions you are not looking at:
  - a session was spawned
  - a session needs you (permission prompt or question)
  - a session finished its turn
  - a child session reported back

  They use `notify-send` when installed, otherwise D-Bus via `busctl`.

`--brief -` and `send <session> -` read from stdin; `--brief-file <path>` reads a file.

### Agents

Named Claude roles with a fixed prompt, added to Claude's system prompt (`claude --append-system-prompt`). Each one is like a contact in the sidebar's `[1] Agents` panel, at the top: its chat session `agent/<name>` is always open (in `dir`, default `chat_dir`; `enter` opens it, `x` restarts it with a fresh chat), and every task sent to it is a session nested under that chat, in that panel rather than `[2] Sessions`.

```toml
[[agents]]
name = "reviewer"
description = "reviews the current branch's changes"
model = "opus"            # optional
prompt = """
You are a code reviewer. Review the diff against the default branch for
bugs and risky changes. Do not edit files; report your findings.
"""                       # or prompt_file = "~/notes/reviewer.md"
```

In any session, tell Claude "send it to the reviewer" (the orchard-delegate skill knows what that means). It runs:

```sh
orchard agents                                     # the configured agents
orchard spawn --agent reviewer --brief "…"         # session agent/reviewer/<this session>, in this folder
orchard spawn web --branch feat/x --agent reviewer --brief "…"   # in another repo
```

The task replies to the session that asked with `orchard send` (a desktop notification when you aren't watching it); asking again from the same session sends the new brief to its open task session. You can also talk to the agent in its chat and have it start tasks itself; those report back to the chat. Restored sessions resume with their agent's current prompt. A routine runs as an agent with `agent = "<name>"`.

## Routines

Scheduled Claude sessions. Add `[[routines]]` to the config (see [`config.example.toml`](internal/config/config.example.toml)):

```toml
[[routines]]
name = "deps"
schedule = "0 9 * * mon"          # cron: minute hour day month weekday, or @daily etc.
repo = "web"                      # omit to run in `dir` (default ~) instead
branch = "routine/deps-{date}"    # omit for the main checkout; {date} {time} make a fresh worktree per run
brief = "Update outdated dependencies, run the tests, open a PR."
```

```sh
orchard routine list          # schedules, next and last runs
orchard routine run deps      # run one now
```

The `Ctrl+P` palette does the same from inside orchard: *New routine…* asks for the name, schedule, folder or repo (and branch) and brief, and appends the block to the config (edit it there for a multi-line brief or `brief_file`); *Routines* lists them with their next run (pick one to run it now or see its runs); *Run routine…* runs one now; *Routine runs* lists past runs, newest first, with their status: running (enter switches to its session), done (enter opens the saved output in your editor), failed to start, sent to an already open session, or ended without saved output (killed or closed by hand). Runs are recorded in `~/.local/state/orchard/routine-runs.jsonl`.

The brief asks Claude to post its results to the [notifications](#notifications) when it is done. When Claude finishes, the routine's session closes by itself and its output is saved to `~/.local/state/orchard/routines/<name>/`, linked from the run's notification (a run that posted nothing gets a "finished" one); a desktop notification shows its title. If you're watching the session at that moment, it stays open: you've taken over. Worktrees a routine created are kept.

`orchard` starts the scheduler in the background (`orchard routine daemon`, log in `~/.local/state/orchard/routines.log`). It reloads the config every minute, so new routines apply without a restart. Runs missed while it was down are skipped. If a routine's session is still open, the new brief is sent to it as a message.

## Notifications

A menu of entries sessions leave for you, mostly routines posting what a run found. Any Claude in orchard can post one:

```sh
orchard notice "<one-line title>" --body - <<'EOF'
<details, in Markdown>
EOF
```

`N` in the sidebar (or `Ctrl+P` › *Notifications*) lists them, newest first, unread ones marked `●`. `enter` shows one (and marks it read), with *Open output* for a routine run's saved output, *Go to <session>* while its session runs, and *Delete*; `esc` goes back. *Mark all read* and *Delete read* tidy the list. `orchard notices [--json]` lists them in a terminal. They live in `~/.local/state/orchard/notices/` (the newest 200 are kept). A post from a session you aren't watching also sends a desktop notification.

## Config

`~/.config/orchard/config.toml` — see [`config.example.toml`](internal/config/config.example.toml). `orchard` (or `orchard install`) writes it from that file on the first run: repos under `~/projects`, one Claude account in `~/.claude`. The built-in defaults match that file, so a missing or partial config behaves the same.

To change the outer layout or keys without rebuilding, copy `internal/launch/outer.tmux.conf` to `~/.config/orchard/outer.tmux.conf`. It's used for new outer sessions (`tmux -L orchard kill-server` to restart).

## Terminal setup for Alt+B / Alt+S

The terminal must send `ESC b` / `ESC s` for these shortcuts. Both keys are taken by the outer tmux, so apps inside sessions never receive them.

**macOS:** make Option act as Alt.
- Ghostty: `macos-option-as-alt = true`
- Kitty: `macos_option_as_alt yes`
- iTerm2: Settings → Profiles → Keys → Left Option key → `Esc+`

**Linux:** Alt+B works as is. To use Super+B instead, have the terminal translate it:
- Ghostty: `keybind = super+b=text:\x1bb` (and `super+s=text:\x1bs`)
- Kitty: `map super+b send_text all \x1bb` (and `map super+s send_text all \x1bs`)

> The desktop environment and window manager see Super shortcuts before the terminal does. If Hyprland, GNOME, KDE, etc. bind Super+B, the terminal never receives it. Unbind it there or choose another key.

## Development

```sh
go test ./...
```
