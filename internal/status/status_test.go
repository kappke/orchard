package status

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteReadRemove(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	key := Key("work", "api/feat-x")
	if _, ok := Read(key); ok {
		t.Fatal("state for unknown session")
	}
	if err := Write(key, Working, "%3"); err != nil {
		t.Fatal(err)
	}
	s, ok := Read(key)
	if !ok || s.State != Working || s.Pane != "%3" || s.Updated.IsZero() {
		t.Fatalf("Read = %+v, %v", s, ok)
	}
	Remove(key)
	if _, ok := Read(key); ok {
		t.Fatal("state survived Remove")
	}
}

// Session names hold "/", which must not become a subdirectory.
func TestKeysAreEscapedIntoOneDir(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	keys := []string{Key("work", "api"), Key("work", "api/feat-x"), Key("other", "api")}
	for _, k := range keys {
		if err := Write(k, Idle, ""); err != nil {
			t.Fatal(err)
		}
	}
	entries, _ := os.ReadDir(Dir())
	for _, e := range entries {
		if e.IsDir() || strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("unexpected entry %s", e.Name())
		}
	}
	all := ReadAll()
	if len(all) != len(keys) {
		t.Fatalf("ReadAll = %v", all)
	}
	for _, k := range keys {
		if all[k].State != Idle {
			t.Errorf("%s = %+v", k, all[k])
		}
	}
}

func TestReadAllSkipsGarbage(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	_ = Write(Key("work", "ok"), Waiting, "")
	_ = os.WriteFile(filepath.Join(Dir(), "broken.json"), []byte("{"), 0o600)
	_ = os.WriteFile(filepath.Join(Dir(), "notes.txt"), []byte("x"), 0o600)
	_ = os.MkdirAll(filepath.Join(Dir(), "briefs"), 0o700)
	all := ReadAll()
	if len(all) != 1 || all["work/ok"].State != Waiting {
		t.Fatalf("ReadAll = %v", all)
	}
}

func TestRename(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	if err := Rename("work/none", "work/other"); err != nil {
		t.Fatalf("renaming a session without state: %v", err)
	}
	_ = Write("work/chat", Idle, "%1")
	if err := Rename("work/chat", "work/topic"); err != nil {
		t.Fatal(err)
	}
	if _, ok := Read("work/chat"); ok {
		t.Error("old key kept")
	}
	if s, ok := Read("work/topic"); !ok || s.Pane != "%1" {
		t.Errorf("new key = %+v, %v", s, ok)
	}
}

func TestDirWithoutRuntimeDir(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "")
	if d := Dir(); !strings.HasPrefix(d, os.TempDir()) || !strings.Contains(d, "orchard-") {
		t.Fatalf("Dir = %s", d)
	}
}
