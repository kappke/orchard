package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"orchard/internal/config"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestSetup(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	write(t, filepath.Join(src, ".env"), "A=1")
	write(t, filepath.Join(src, ".env.local"), "B=2")
	write(t, filepath.Join(src, "conf/dev/x.json"), "{}")
	write(t, filepath.Join(src, "node_modules/pkg/index.js"), "js")
	write(t, filepath.Join(dst, ".env.local"), "kept")

	err := Setup([]config.Setup{{
		Copy: []string{".env*", "conf", "missing"},
		Link: []string{"node_modules"},
		Run:  "echo ran > ran.txt",
	}}, src, dst)
	if err != nil {
		t.Fatal(err)
	}

	if got := read(t, filepath.Join(dst, ".env")); got != "A=1" {
		t.Errorf(".env = %q", got)
	}
	if got := read(t, filepath.Join(dst, ".env.local")); got != "kept" {
		t.Errorf("existing .env.local was overwritten: %q", got)
	}
	if got := read(t, filepath.Join(dst, "conf/dev/x.json")); got != "{}" {
		t.Errorf("conf not copied recursively: %q", got)
	}
	if target, err := os.Readlink(filepath.Join(dst, "node_modules")); err != nil || target != filepath.Join(src, "node_modules") {
		t.Errorf("node_modules link = %q, %v", target, err)
	}
	if got := read(t, filepath.Join(dst, "ran.txt")); got != "ran\n" {
		t.Errorf("run didn't run in the worktree: %q", got)
	}
}

func TestSetupRunFailure(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	write(t, filepath.Join(src, ".env"), "A=1")
	err := Setup([]config.Setup{{Run: "echo boom >&2; exit 3"}, {Copy: []string{".env"}}}, src, dst)
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v, want the command's last output line", err)
	}
	if got := read(t, filepath.Join(dst, ".env")); got != "A=1" {
		t.Errorf("later blocks should still apply after a failure, .env = %q", got)
	}
}
