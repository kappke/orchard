package hooks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallIsIdempotentAndKeepsOtherHooks(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	initial := `{"model":"opus","hooks":{"Stop":[{"hooks":[{"type":"command","command":"notify-send done"}]}]}}`
	if err := os.WriteFile(path, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}

	// Install twice, the second time from a different binary path.
	if _, err := Install(dir, "/old/bin/orchard", false); err != nil {
		t.Fatal(err)
	}
	if changed, err := Install(dir, "/new/bin/orchard", false); err != nil || !changed {
		t.Fatalf("new binary: changed=%v err=%v", changed, err)
	}
	// Nothing to do: no write, and the backup keeps the previous version.
	bak, _ := os.ReadFile(path + ".orchard.bak")
	if changed, err := Install(dir, "/new/bin/orchard", false); err != nil || changed {
		t.Fatalf("same binary: changed=%v err=%v", changed, err)
	}
	if again, _ := os.ReadFile(path + ".orchard.bak"); string(again) != string(bak) {
		t.Error("backup rewritten without a change")
	}

	s := read(t, path)
	if s["model"] != "opus" {
		t.Errorf("model lost: %v", s["model"])
	}
	hooks := s["hooks"].(map[string]any)
	stop := hooks["Stop"].([]any)
	if len(stop) != 2 {
		t.Fatalf("Stop groups = %d, want 2 (user + orchard): %v", len(stop), stop)
	}
	if cmd := command(stop[1]); cmd != "/new/bin/orchard hook stop" {
		t.Errorf("orchard Stop command = %q", cmd)
	}
	notif := hooks["Notification"].([]any)[0].(map[string]any)
	if notif["matcher"] != "permission_prompt|elicitation_dialog" {
		t.Errorf("Notification matcher = %v", notif["matcher"])
	}

	if _, err := Install(dir, "/new/bin/orchard", true); err != nil {
		t.Fatal(err)
	}
	hooks = read(t, path)["hooks"].(map[string]any)
	if len(hooks) != 1 || len(hooks["Stop"].([]any)) != 1 {
		t.Fatalf("after remove: %v", hooks)
	}
}

func TestInstallCreatesMissingFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "new-config")
	if _, err := Install(dir, "/bin/orchard", false); err != nil {
		t.Fatal(err)
	}
	if _, ok := read(t, filepath.Join(dir, "settings.json"))["hooks"]; !ok {
		t.Fatal("no hooks written")
	}
}

func TestShellQuote(t *testing.T) {
	if got := shellQuote("/home/me/My Apps/orchard"); got != `'/home/me/My Apps/orchard'` {
		t.Fatal(got)
	}
	if !isOrchardCmd(`'/home/me/My Apps/orchard' hook idle`) {
		t.Fatal("quoted path not recognized")
	}
	if isOrchardCmd("my-tool hook idle") {
		t.Fatal("foreign hook recognized")
	}
}

func read(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var s map[string]any
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func command(group any) string {
	h := group.(map[string]any)["hooks"].([]any)[0].(map[string]any)
	return h["command"].(string)
}

func TestAllowRulesMergeAndRemove(t *testing.T) {
	settings := map[string]any{"permissions": map[string]any{
		"allow": []any{"Bash(npm test:*)", "Bash(orchard spawn:*)"},
		"deny":  []any{"Bash(rm:*)"},
	}}
	merged := Merge(settings, "/bin/orchard", false)
	perms := merged["permissions"].(map[string]any)
	allow := perms["allow"].([]any)
	if len(allow) != 1+len(allowRules) || allow[0] != "Bash(npm test:*)" {
		t.Fatalf("allow = %v", allow)
	}
	merged = Merge(merged, "/bin/orchard", true)
	perms = merged["permissions"].(map[string]any)
	if got := perms["allow"].([]any); len(got) != 1 || perms["deny"] == nil {
		t.Fatalf("after remove: %v", perms)
	}
}

func TestInstallSkill(t *testing.T) {
	dir := t.TempDir()
	if changed, err := InstallSkill(dir, false); err != nil || !changed {
		t.Fatalf("first install: changed=%v err=%v", changed, err)
	}
	if changed, err := InstallSkill(dir, false); err != nil || changed {
		t.Fatalf("second install: changed=%v err=%v", changed, err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "skills", "orchard-delegate", "SKILL.md"))
	if err != nil || !strings.Contains(string(data), "name: orchard-delegate") {
		t.Fatalf("skill not written: %v", err)
	}
	if _, err := InstallSkill(dir, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "skills", "orchard-delegate")); !os.IsNotExist(err) {
		t.Fatal("skill not removed")
	}
}
