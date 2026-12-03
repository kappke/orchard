package routine

import (
	"testing"
	"time"

	"orchard/internal/config"
)

func at(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", s, time.Local)
	if err != nil {
		panic(err)
	}
	return t
}

func TestMatches(t *testing.T) {
	cases := []struct {
		expr, when string
		want       bool
	}{
		{"* * * * *", "2026-12-03 10:17", true},
		{"0 9 * * 1-5", "2026-12-03 09:00", true}, // Thursday
		{"0 9 * * 1-5", "2026-12-05 09:00", false},
		{"0 9 * * mon-fri", "2026-12-04 09:00", true},
		{"*/15 * * * *", "2026-12-03 10:45", true},
		{"*/15 * * * *", "2026-12-03 10:46", false},
		{"5/20 * * * *", "2026-12-03 10:45", true},
		{"0 0 * * 7", "2026-12-06 00:00", true}, // Sunday as 7
		{"30 8 1,15 * *", "2026-12-15 08:30", true},
		{"0 0 1 jan *", "2027-01-01 00:00", true},
		{"@daily", "2026-12-03 00:00", true},
		{"@daily", "2026-12-03 00:01", false},
		// Both day fields restricted: either matches.
		{"0 0 13 * 5", "2026-12-04 00:00", true}, // Friday the 4th
		{"0 0 13 * 5", "2026-12-13 00:00", true}, // Sunday the 13th
		{"0 0 13 * 5", "2026-12-14 00:00", false},
	}
	for _, c := range cases {
		s, err := Parse(c.expr)
		if err != nil {
			t.Fatalf("%s: %v", c.expr, err)
		}
		if got := s.Matches(at(c.when)); got != c.want {
			t.Errorf("%s at %s = %v, want %v", c.expr, c.when, got, c.want)
		}
	}
}

func TestParseErrors(t *testing.T) {
	for _, expr := range []string{"", "* * * *", "60 * * * *", "* 24 * * *", "* * 0 * *", "5-1 * * * *", "*/0 * * * *", "* * * foo *"} {
		if _, err := Parse(expr); err == nil {
			t.Errorf("Parse(%q) succeeded", expr)
		}
	}
}

func TestNext(t *testing.T) {
	s, _ := Parse("0 9 * * 1")
	if got := s.Next(at("2026-12-03 10:00")); !got.Equal(at("2026-12-07 09:00")) {
		t.Fatalf("next = %v", got)
	}
	if got := s.Next(at("2026-12-07 09:00")); !got.Equal(at("2026-12-14 09:00")) {
		t.Fatalf("next after a match = %v", got)
	}
	never, _ := Parse("0 0 31 2 *")
	if got := never.Next(at("2026-12-03 10:00")); !got.IsZero() {
		t.Fatalf("Feb 31 next = %v", got)
	}
}

func TestExpand(t *testing.T) {
	if got := Expand("routine/deps-{date}-{time}", at("2026-12-03 09:05")); got != "routine/deps-2026-12-03-0905" {
		t.Fatal(got)
	}
}

func TestValidate(t *testing.T) {
	ok := config.Routine{Name: "a", Schedule: "@daily", Brief: "x"}
	if err := Validate(ok); err != nil {
		t.Fatal(err)
	}
	for _, r := range []config.Routine{
		{Schedule: "@daily", Brief: "x"},
		{Name: "a", Schedule: "nope", Brief: "x"},
		{Name: "a", Schedule: "@daily"},
		{Name: "a", Schedule: "@daily", Brief: "x", Branch: "b"},
	} {
		if Validate(r) == nil {
			t.Errorf("Validate(%+v) succeeded", r)
		}
	}
}
