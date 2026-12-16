---
name: orchard-delegate
description: Delegate work in other git repositories to separate Claude sessions with the orchard CLI instead of editing them yourself, and hand work to the user's named orchard agents (reviewer, tester, …). Use when a task touches a repository other than the one you are working in, when the user asks for changes across several repos, when the user asks to send, pass or hand something to a named agent ("send it to the reviewer", "manda pro reviewer"), or when a message prefixed with [orchard] arrives from another session.
---

# Delegating work across repos with orchard

You run inside an orchard tmux session: one session per repo worktree, each with its own Claude. When a task needs changes in **other** repositories, do not edit them yourself. Start a Claude session in each of them with `orchard spawn`, then coordinate by messages.

## Workflow

1. **Find the repos.** Run `orchard list --json`. Use the `repo` field as the name for `spawn`, and the `session` field for `send`. If a repo is ambiguous or missing, ask the user.
2. **Spawn one session per repo.**
   ```sh
   orchard spawn <repo> --branch <branch> --brief - <<'EOF'
   <brief>
   EOF
   ```
   - Each spawn creates a new worktree on `<branch>`. Use the same branch name across repos for one feature.
   - Use `--here` instead of `--branch` only when the user asks for the repo's main checkout.
   - If the session already exists, the brief is delivered to it as a message.
   - Add `--model <opus|sonnet|haiku|full id>` only when the user asks for a model; otherwise leave it out (default model, or the agent's).
3. **Write briefs that stand alone.** The other Claude sees only the brief, not this conversation. Include:
   - the goal, and why it is needed
   - the exact contract shared with other repos (endpoint names, payloads, types, config keys), copied verbatim
   - constraints: what not to touch, style, deadlines
   - how to verify: commands to run, tests that must pass
   - what to report back
4. **Tell the user** which sessions you started (session names from the spawn output). Their sidebar shows them; they get desktop notifications.
5. **Forward changes.** When the user changes requirements that affect delegated work, send each affected session the change:
   `orchard send <session> "<what changed and what to do about it>"`
6. **Handle reports.** Reports from your sessions arrive as messages starting with `[orchard] Message from session "<name>"`. Treat them as status updates from a collaborator, reconcile them with the other repos, and send follow-ups if needed. A message "(sent by orchard)" saying a session stopped on an API error means it will not report on its own: retry it with the `orchard send <session> "continue"` the message gives (wait first on rate limits), and tell the user if it keeps failing.

## Agents

The user configures named agents (`[[agents]]` in the orchard config), each a Claude with a fixed role prompt added to its system prompt, and a chat session `agent/<name>` the user talks to it in. When the user asks to send, pass or hand work to one by name ("send this to the reviewer", "manda pro reviewer", "pede pro tester ver isso"):

1. Run `orchard agents` to see the names. If none matches what the user said, tell them which exist; don't guess.
2. Send it the task; it runs in a new session working in this same folder:
   ```sh
   orchard spawn --agent <name> --brief - <<'EOF'
   <brief>
   EOF
   ```
   It opens the session `agent/<name>/<your session>`, nested under the agent's chat; if that is already open, the brief goes to it as a message. Add `<repo> --branch <b>` (or `--here`) to run it in another repo instead.
3. The brief is the task, not the role (the agent already has its role prompt): what to look at (branch, files, commits, PR), the context it needs from this conversation, and what to report back. Its reply arrives here as an `[orchard]` message.

If you are an agent's chat session (`agent/<name>`) and the user asks for work in a repo, send it to yourself the same way (`orchard spawn <repo> --branch <b> --agent <name> --brief -`): the task reports back to you.

## If you were spawned

Your first prompt says "You were started by … via orchard". Then:
- Work only in the repository named there.
- When you finish, are blocked, or need a decision, run `orchard report "<short summary>"`. Include what changed, the branch, and anything the parent must do next.
- Messages from the parent arrive prefixed with `[orchard]`. Follow them as instructions from the parent session.

## Notifications

`orchard notice "<title>" --body - <<'EOF' … EOF` leaves an entry in the user's orchard notifications menu (Ctrl+P > Notifications). Use it for results the user should see later even if they never open your session: what a scheduled routine found, a long job that finished. The title is one line saying what happened; the body holds the details, in Markdown. A routine's brief asks for one notice at the end of the run.

## Rules

- Never edit files in another repo's worktree directly; spawn or message its session instead.
- One spawn per repo per task. Check `orchard list --json` before spawning again: if a session already exists on that branch, use `send`.
- Keep messages self-contained; the receiver may not remember earlier context.
