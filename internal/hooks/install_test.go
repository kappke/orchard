package hooks

import (
	"encoding/json"
	"os"
	"path/filepath"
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
	if err := Install(dir, "/old/bin/orchard", false); err != nil {
		t.Fatal(err)
	}
	if err := Install(dir, "/new/bin/orchard", false); err != nil {
		t.Fatal(err)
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

	if err := Install(dir, "/new/bin/orchard", true); err != nil {
		t.Fatal(err)
	}
	hooks = read(t, path)["hooks"].(map[string]any)
	if len(hooks) != 1 || len(hooks["Stop"].([]any)) != 1 {
		t.Fatalf("after remove: %v", hooks)
	}
}

func TestInstallCreatesMissingFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "new-config")
	if err := Install(dir, "/bin/orchard", false); err != nil {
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
