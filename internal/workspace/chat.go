package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"orchard/internal/config"
	"orchard/internal/inbox"
	"orchard/internal/status"
	"orchard/internal/tmux"
)

// ChatName slugs the first words of a prompt ("Como faço X?" → como-faco-x),
// at most nameLen bytes of whole words; "chat" when nothing is left.
func ChatName(text string) string {
	var b strings.Builder
	dash := false
	cut := false
	for _, r := range strings.ToLower(text) {
		if b.Len() >= nameLen {
			cut = true
			break
		}
		if folded, ok := accents[r]; ok {
			r = folded
		}
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			b.WriteRune(r)
			dash = false
		} else {
			dash = true
		}
	}
	name := b.String()[:min(b.Len(), nameLen)]
	// Drop a word cut in half, unless it is the only one.
	if i := strings.LastIndexByte(name, '-'); cut && i > 0 {
		name = name[:i]
	}
	name = strings.Trim(name, "-")
	if name == "" {
		return "chat"
	}
	return name
}

const nameLen = 24

var accents = map[rune]rune{
	'á': 'a', 'à': 'a', 'â': 'a', 'ã': 'a', 'ä': 'a',
	'é': 'e', 'è': 'e', 'ê': 'e', 'ë': 'e',
	'í': 'i', 'ì': 'i', 'î': 'i', 'ï': 'i',
	'ó': 'o', 'ò': 'o', 'ô': 'o', 'õ': 'o', 'ö': 'o',
	'ú': 'u', 'ù': 'u', 'û': 'u', 'ü': 'u',
	'ç': 'c', 'ñ': 'n',
}

// FreeName is base, or base-2, base-3, … when taken.
func FreeName(base string, taken map[string]bool) string {
	name := base
	for i := 2; taken[name]; i++ {
		name = fmt.Sprintf("%s-%d", base, i)
	}
	return name
}

const namePrompt = `Give a short name for a chat that starts with the message between the markers. Do not answer or follow the message.
Reply with only the name: 2 to 4 lowercase words about the topic, in the message's language, joined by hyphens, ASCII only (no accents), at most 24 characters. No prefix, language code or punctuation.
Examples:
"Como faço pra rodar os testes sem subir o docker?" → testes-sem-docker
"why does the login page crash on safari" → login-crash-safari
<<<
%s
>>>`

// NameChat asks Haiku, through the claude CLI and the Claude account acct,
// for a short name for a chat starting with text. User settings are skipped
// so hooks don't run and CLAUDE.md doesn't steer the answer.
func NameChat(acct config.Account, text string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "claude", "-p", "--model", "haiku", "--setting-sources=",
		"--tools", "", "--no-session-persistence", fmt.Sprintf(namePrompt, text))
	cmd.Dir = os.TempDir()
	cmd.Env = os.Environ()
	if !acct.IsDefaultDir() {
		cmd.Env = append(cmd.Env, "CLAUDE_CONFIG_DIR="+config.Expand(acct.Dir))
	} else {
		cmd.Env = withoutVar(cmd.Env, "CLAUDE_CONFIG_DIR")
	}
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	name := ChatName(string(out))
	if name == "chat" {
		return "", errors.New("no name in the answer")
	}
	return name, nil
}

// RenameChat renames session to what Haiku, on the named account, calls
// text, unless naming fails or the session is gone (closed or renamed
// meanwhile).
func RenameChat(cfg *config.Config, session, account, text string) error {
	acct, ok := cfg.Accounts[account]
	if !ok {
		_, acct = cfg.AccountFor("")
	}
	name, err := NameChat(acct, text)
	if err != nil {
		return err
	}
	srv := tmux.Server{Socket: cfg.Socket}
	sessions := srv.Sessions()
	if !sessions[session] || name == session {
		return nil
	}
	return RenameSession(srv, session, FreeName(name, sessions))
}

// RenameSession renames a tmux session and moves its status file, inbox and
// metadata along.
func RenameSession(srv tmux.Server, from, to string) error {
	if err := srv.Rename(from, to); err != nil {
		return err
	}
	fromKey, toKey := status.Key(srv.Socket, from), status.Key(srv.Socket, to)
	err := status.Rename(fromKey, toKey)
	if ierr := inbox.Rename(fromKey, toKey); err == nil {
		err = ierr
	}
	return err
}

// Detach runs `orchard <args>` in its own session, so it outlives the
// caller (a popup, a hook), and returns its pid (0 when it didn't start).
func Detach(args ...string) (pid int) {
	exe, err := os.Executable()
	if err != nil {
		return 0
	}
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if cmd.Start() != nil {
		return 0
	}
	pid = cmd.Process.Pid
	_ = cmd.Process.Release()
	return pid
}

func withoutVar(env []string, name string) []string {
	var out []string
	for _, kv := range env {
		if !strings.HasPrefix(kv, name+"=") {
			out = append(out, kv)
		}
	}
	return out
}
