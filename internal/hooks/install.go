// Package hooks merges orchard's status hooks into Claude Code settings.json
// files, one per CLAUDE_CONFIG_DIR.
package hooks

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const marker = " hook "

type event struct {
	name, matcher, state string
}

var events = []event{
	{"SessionStart", "", "idle"},
	{"UserPromptSubmit", "", "working"},
	// Clears "waiting" once a permission prompt has been answered.
	{"PostToolUse", "", "working"},
	{"PermissionRequest", "", "waiting"},
	{"Notification", "permission_prompt|elicitation_dialog", "waiting"},
	{"Stop", "", "stop"},
	{"SessionEnd", "", "end"},
}

// Install rewrites the orchard entries in <dir>/settings.json, leaving every
// other hook and setting untouched. With remove=true it only strips them.
func Install(dir, exe string, remove bool) error {
	path := filepath.Join(dir, "settings.json")
	settings := map[string]any{}
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return err
	default:
		if err := json.Unmarshal(data, &settings); err != nil {
			return err
		}
		if err := os.WriteFile(path+".orchard.bak", data, 0o600); err != nil {
			return err
		}
	}

	merged := Merge(settings, exe, remove)
	out, err := json.MarshalIndent(merged, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, append(out, '\n'), 0o644)
}

func Merge(settings map[string]any, exe string, remove bool) map[string]any {
	hooks, _ := settings["hooks"].(map[string]any)
	if hooks == nil {
		hooks = map[string]any{}
	}
	cmdPrefix := shellQuote(exe) + marker

	for name, v := range hooks {
		groups, _ := v.([]any)
		kept := groups[:0]
		for _, g := range groups {
			if !isOurs(g) {
				kept = append(kept, g)
			}
		}
		if len(kept) == 0 {
			delete(hooks, name)
		} else {
			hooks[name] = kept
		}
	}

	if !remove {
		for _, e := range events {
			group := map[string]any{
				"hooks": []any{map[string]any{
					"type":    "command",
					"command": cmdPrefix + e.state,
					"timeout": 5,
				}},
			}
			if e.matcher != "" {
				group["matcher"] = e.matcher
			}
			list, _ := hooks[e.name].([]any)
			hooks[e.name] = append(list, group)
		}
	}

	if len(hooks) == 0 {
		delete(settings, "hooks")
	} else {
		settings["hooks"] = hooks
	}
	return settings
}

// isOurs matches groups written by any orchard binary path, so reinstalling
// after moving the binary replaces stale entries instead of duplicating them.
func isOurs(group any) bool {
	g, _ := group.(map[string]any)
	list, _ := g["hooks"].([]any)
	for _, h := range list {
		hm, _ := h.(map[string]any)
		cmd, _ := hm["command"].(string)
		if isOrchardCmd(cmd) {
			return true
		}
	}
	return false
}

func isOrchardCmd(cmd string) bool {
	bin, rest, ok := strings.Cut(cmd, marker)
	if !ok {
		return false
	}
	bin = strings.Trim(bin, "'")
	return filepath.Base(bin) == "orchard" && !strings.Contains(rest, " ")
}

func shellQuote(s string) string {
	if !strings.ContainsAny(s, " '\"$`\\") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
