package inbox

import (
	"strings"
	"testing"
	"time"
)

func TestPutTakeOrderAndClaim(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	key := "work/api/feat-x"
	base := time.Now()
	for i, text := range []string{"first", "second", "third"} {
		if err := Put(key, Message{From: "api", Text: text, Time: base.Add(time.Duration(i) * time.Millisecond)}); err != nil {
			t.Fatal(err)
		}
	}
	if n := Count(key); n != 3 {
		t.Fatalf("Count = %d", n)
	}
	msgs := Take(key)
	if len(msgs) != 3 || msgs[0].Text != "first" || msgs[2].Text != "third" {
		t.Fatalf("Take = %+v", msgs)
	}
	if again := Take(key); len(again) != 0 || Count(key) != 0 {
		t.Fatalf("messages delivered twice: %+v", again)
	}
}

func TestFormat(t *testing.T) {
	got := Format([]Message{{From: "api", Text: "use v2"}, {From: "user", Text: "also docs"}})
	if !strings.Contains(got, `Message from session "api":`+"\nuse v2") || !strings.Contains(got, "also docs") {
		t.Fatal(got)
	}
}

func TestMeta(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	if _, ok := LoadMeta("work/x"); ok {
		t.Fatal("meta for unknown session")
	}
	if err := SaveMeta("work/x", Meta{Parent: "work/api"}); err != nil {
		t.Fatal(err)
	}
	if m, ok := LoadMeta("work/x"); !ok || m.Parent != "work/api" {
		t.Fatalf("got %+v %v", m, ok)
	}
	Forget("work/x")
	if _, ok := LoadMeta("work/x"); ok {
		t.Fatal("meta survived Forget")
	}
}

func TestRename(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	if err := Put("work/old", Message{From: "user", Text: "hi"}); err != nil {
		t.Fatal(err)
	}
	if err := SaveMeta("work/old", Meta{Routine: "nightly"}); err != nil {
		t.Fatal(err)
	}
	if err := SaveMeta("work/child", Meta{Parent: "work/old"}); err != nil {
		t.Fatal(err)
	}
	if err := Rename("work/old", "work/new"); err != nil {
		t.Fatal(err)
	}
	if Count("work/old") != 0 || Count("work/new") != 1 {
		t.Fatal("inbox not moved")
	}
	if m, ok := LoadMeta("work/new"); !ok || m.Routine != "nightly" {
		t.Fatalf("meta not moved: %+v %v", m, ok)
	}
	if m, _ := LoadMeta("work/child"); m.Parent != "work/new" {
		t.Fatalf("child parent = %q", m.Parent)
	}
	if err := Rename("work/none", "work/other"); err != nil {
		t.Fatalf("renaming a session without inbox: %v", err)
	}
}
