package notice

import (
	"testing"
	"time"
)

func TestPostListAndTidy(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t0 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	if _, err := Post(Notice{Title: "  "}); err == nil {
		t.Error("posted an empty notice")
	}
	old, _ := Post(Notice{Title: "deps checked", Session: "routine/deps", Routine: "deps", Time: t0})
	newer, _ := Post(Notice{Title: "build done", Body: "  all green \n", Session: "api", Time: t0.Add(time.Hour)})

	all := List()
	if len(all) != 2 || all[0].ID != newer.ID || all[1].ID != old.ID {
		t.Fatalf("List = %+v", all)
	}
	if all[0].Body != "all green" || all[0].From() != "api" || all[1].From() != "routine deps" {
		t.Errorf("fields: %+v", all)
	}
	if Unread() != 2 {
		t.Errorf("Unread = %d", Unread())
	}
	if got := BySession("api", t0); len(got) != 1 || got[0].ID != newer.ID {
		t.Errorf("BySession = %+v", got)
	}
	if got := BySession("api", t0.Add(2*time.Hour)); len(got) != 0 {
		t.Errorf("BySession after the post = %+v", got)
	}

	if err := MarkRead(old.ID); err != nil {
		t.Fatal(err)
	}
	if Unread() != 1 {
		t.Errorf("Unread after MarkRead = %d", Unread())
	}
	if err := RemoveRead(); err != nil {
		t.Fatal(err)
	}
	if all := List(); len(all) != 1 || all[0].ID != newer.ID {
		t.Errorf("after RemoveRead: %+v", all)
	}
	if err := MarkAllRead(); err != nil || Unread() != 0 {
		t.Errorf("MarkAllRead: %v, %d unread", err, Unread())
	}
}

func TestPostKeepsTheNewest(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t0 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	for i := range Keep + 3 {
		if _, err := Post(Notice{Title: "n", Time: t0.Add(time.Duration(i) * time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	all := List()
	if len(all) != Keep || !all[len(all)-1].Time.Equal(t0.Add(3*time.Minute)) {
		t.Fatalf("kept %d, oldest %v", len(all), all[len(all)-1].Time)
	}
}
