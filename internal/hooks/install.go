// Package hooks installs orchard into Claude Code config dirs (one per
// CLAUDE_CONFIG_DIR): status hooks and allow rules in settings.json, and the
// orchard-delegate skill.
package hooks

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const marker = " hook "

//go:embed skill/SKILL.md
var skillMD []byte

const skillName = "orchard-delegate"

// allowRules let agents run the delegation commands without a permission
// prompt in every session.
var allowRules = []string{
	"Bash(orchard list:*)",
	"Bash(orchard spawn:*)",
	"Bash(orchard agents:*)",
	"Bash(orchard send:*)",
	"Bash(orchard report:*)",
	"Bash(orchard notice:*)",
}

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
	// A turn cut short by an API error fires this instead of Stop, which
	// would leave the session "working" for good.
	{"StopFailure", "", "failed"},
	{"SessionEnd", "", "end"},
}

// Install rewrites the orchard entries in <dir>/settings.json, leaving every
// other hook and setting untouched. With remove=true it only strips them.
// It reports whether the file changed: when the entries are already right it
// writes nothing (no backup either), so running it on every start is cheap.
func Install(dir, exe string, remove bool) (bool, error) {
	path := filepath.Join(dir, "settings.json")
	settings := map[string]any{}
	data, err := os.ReadFile(path)
	exists := err == nil
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if remove {
			return false, nil
		}
	case err != nil:
		return false, err
	default:
		if err := json.Unmarshal(data, &settings); err != nil {
			return false, err
		}
	}
	// Before Merge, which edits settings in place.
	before, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return false, err
	}

	out, err := json.MarshalIndent(Merge(settings, exe, remove), "", "  ")
	if err != nil {
		return false, err
	}
	if exists && bytes.Equal(before, out) {
		return false, nil
	}
	if exists {
		if err := os.WriteFile(path+".orchard.bak", data, 0o600); err != nil {
			return false, err
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false, err
	}
	return true, os.WriteFile(path, append(out, '\n'), 0o644)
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
	mergeAllow(settings, remove)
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

func mergeAllow(settings map[string]any, remove bool) {
	perms, _ := settings["permissions"].(map[string]any)
	if perms == nil {
		perms = map[string]any{}
	}
	ours := map[string]bool{}
	for _, r := range allowRules {
		ours[r] = true
	}
	list, _ := perms["allow"].([]any)
	var kept []any
	for _, r := range list {
		if rule, _ := r.(string); !ours[rule] {
			kept = append(kept, r)
		}
	}
	if !remove {
		for _, r := range allowRules {
			kept = append(kept, r)
		}
	}
	if len(kept) == 0 {
		delete(perms, "allow")
	} else {
		perms["allow"] = kept
	}
	if len(perms) == 0 {
		delete(settings, "permissions")
	} else {
		settings["permissions"] = perms
	}
}

// InstallSkill writes (or with remove, deletes) <dir>/skills/orchard-delegate,
// reporting whether anything changed.
func InstallSkill(dir string, remove bool) (bool, error) {
	skillDir := filepath.Join(dir, "skills", skillName)
	path := filepath.Join(skillDir, "SKILL.md")
	current, err := os.ReadFile(path)
	if remove {
		if _, statErr := os.Stat(skillDir); statErr != nil {
			return false, nil
		}
		return true, os.RemoveAll(skillDir)
	}
	if err == nil && bytes.Equal(current, skillMD) {
		return false, nil
	}
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		return false, err
	}
	return true, os.WriteFile(path, skillMD, 0o644)
}
