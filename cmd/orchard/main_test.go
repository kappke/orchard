package main

import (
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"orchard/internal/testenv"
)

func TestParseFlagsAroundPositionals(t *testing.T) {
	for _, args := range [][]string{
		{"web", "--branch", "x", "--here"},
		{"--branch", "x", "web", "--here"},
		{"--here", "--branch=x", "web"},
	} {
		fs := flag.NewFlagSet("spawn", flag.ContinueOnError)
		branch := fs.String("branch", "", "")
		here := fs.Bool("here", false, "")
		rest, err := parse(fs, args)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if !reflect.DeepEqual(rest, []string{"web"}) || *branch != "x" || !*here {
			t.Errorf("%v: rest=%v branch=%q here=%v", args, rest, *branch, *here)
		}
	}
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	fs.SetOutput(&strings.Builder{})
	if _, err := parse(fs, []string{"--nope"}); err == nil {
		t.Error("unknown flag accepted")
	}
}

func TestReadText(t *testing.T) {
	if got, _ := readText("plain", ""); got != "plain" {
		t.Errorf("text = %q", got)
	}
	file := filepath.Join(t.TempDir(), "brief.md")
	_ = os.WriteFile(file, []byte("from file\n"), 0o600)
	if got, _ := readText("ignored", file); got != "from file\n" {
		t.Errorf("file = %q", got)
	}
	if _, err := readText("", filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Error("missing file read")
	}

	r, w, _ := os.Pipe()
	_, _ = w.WriteString("from stdin")
	_ = w.Close()
	stdin := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = stdin }()
	if got, _ := readText("-", ""); got != "from stdin" {
		t.Errorf("stdin = %q", got)
	}
}

func TestRunErrors(t *testing.T) {
	testenv.New(t)
	stderr := os.Stderr
	os.Stderr, _ = os.Open(os.DevNull)
	defer func() { os.Stderr = stderr }()

	for _, args := range [][]string{
		{"bogus"},
		{"spawn"},
		{"spawn", "a", "b", "--here", "--brief", "x"},
		{"send", "only-session"},
		{"report"},
		{"chat-name", "x"},
		{"routine", "run"},
		{"routine", "run", "nope"},
		{"list", "--nope"},
	} {
		if err := run(args); err == nil {
			t.Errorf("run(%v) succeeded", args)
		}
	}
}

func TestRunBadConfig(t *testing.T) {
	testenv.New(t).WriteFile("config/orchard/config.toml", "root = [")
	if err := run([]string{"list"}); err == nil || !strings.Contains(err.Error(), "config.toml") {
		t.Fatalf("run = %v", err)
	}
	// Hooks never load the config, so a broken one can't break Claude.
	if err := run([]string{"hook", "working"}); err != nil {
		t.Fatalf("hook = %v", err)
	}
}
