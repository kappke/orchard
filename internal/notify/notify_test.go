package notify

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// stub puts a script that logs its arguments on an otherwise empty PATH.
func stub(t *testing.T, name string) string {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	script := "#!/bin/sh\nfor a in \"$@\"; do printf '%s|' \"$a\"; done >> " + log + "\n"
	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	return log
}

func logged(t *testing.T, log string) string {
	t.Helper()
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestSendPrefersNotifySend(t *testing.T) {
	log := stub(t, "notify-send")
	Send("orchard: api finished", "done")
	if got := logged(t, log); got != "-a|orchard|orchard: api finished|done|" {
		t.Fatalf("notify-send args = %q", got)
	}
}

func TestSendFallsBackToBusctl(t *testing.T) {
	log := stub(t, "busctl")
	Send("title", "body")
	got := logged(t, log)
	if !strings.Contains(got, "org.freedesktop.Notifications|Notify|susssasa{sv}i|orchard|0||title|body|") {
		t.Fatalf("busctl args = %q", got)
	}
}

func TestSendWithoutAnyToolIsSilent(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	Send("title", "body")
}
