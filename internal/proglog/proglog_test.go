package proglog

import (
	"errors"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const secret = "sk-thisisnotarealkey1234567890"

// As a program of its own, this test does what PROGLOG_DO says.
func TestMain(m *testing.M) {
	do := os.Getenv("PROGLOG_DO")
	if do == "" {
		os.Exit(m.Run())
	}
	clean := func(s string) string { return strings.ReplaceAll(s, secret, "[secret]") }
	if do == "unclean" {
		clean = nil
	}
	_ = Run("daemon", clean, func() error { return play(do) })
}

func play(do string) error {
	switch do {
	case "crash":
		go func() {
			var m map[string]int
			m["x"] = 1
		}()
		select {} // the crash ends it
	case "leak":
		panic("no luck with " + secret)
	case "talk":
		for range 40_000 { // four times what fits
			log.Print(strings.Repeat("trouble ", 12))
		}
	case "last", "unclean":
		log.Print("the last words, key " + secret)
	case "fail":
		return errors.New("the port is taken")
	}
	return nil
}

func program(t *testing.T, cache, do string) error {
	t.Helper()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "PROGLOG_DO="+do, "LOCALAPPDATA="+cache, "XDG_CACHE_HOME="+cache, "HOME="+cache)
	return cmd.Run() // no stderr, like a program without a window
}

func read(t *testing.T, cache string) string {
	t.Helper()
	t.Setenv("LOCALAPPDATA", cache)
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("HOME", cache)
	path, err := Path("daemon")
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestACrashCanBeReadAfterTheNextStart(t *testing.T) {
	cache := t.TempDir()
	var died *exec.ExitError
	if err := program(t, cache, "crash"); !errors.As(err, &died) {
		t.Fatalf("it should have crashed: %v", err)
	}
	if err := program(t, cache, "last"); err != nil {
		t.Fatal(err)
	}
	got := read(t, cache)
	for _, want := range []string{"assignment to entry in nil map", "proglog_test.go", "the last words"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in the log:\n%s", want, got)
		}
	}
}

func TestTheErrorAProgramEndsWithIsKept(t *testing.T) {
	cache := t.TempDir()
	if err := program(t, cache, "fail"); err != nil {
		t.Fatal(err)
	}
	if got := read(t, cache); !strings.Contains(got, "stopped: the port is taken") {
		t.Errorf("the log:\n%s", got)
	}
}

func TestSecretsAreTakenOut(t *testing.T) {
	cache := t.TempDir()
	_ = program(t, cache, "leak")
	if err := program(t, cache, "last"); err != nil {
		t.Fatal(err)
	}
	got := read(t, cache)
	if strings.Contains(got, secret) || strings.Count(got, "[secret]") < 2 {
		t.Errorf("the log:\n%s", got)
	}
}

// A log that could hold secrets is worse than none.
func TestNothingIsWrittenWithoutACleaner(t *testing.T) {
	cache := t.TempDir()
	if err := program(t, cache, "unclean"); err != nil {
		t.Fatal(err)
	}
	if err := program(t, cache, "fail"); err != nil {
		t.Fatal(err)
	}
	if got := read(t, cache); strings.Contains(got, "the last words") {
		t.Errorf("the log:\n%s", got)
	}
}

func TestTheLogStaysSmall(t *testing.T) {
	cache := t.TempDir()
	for _, do := range []string{"talk", "last"} {
		if err := program(t, cache, do); err != nil {
			t.Fatal(err)
		}
	}
	got := read(t, cache)
	if len(got) > limit || len(got) < limit/4 {
		t.Errorf("the log has %d bytes, the limit is %d", len(got), limit)
	}
	if !strings.Contains(got, "the last words") {
		t.Error("the newest line is gone")
	}
	if first, _, _ := strings.Cut(got, "\n"); !strings.HasSuffix(first, "trouble ") {
		t.Errorf("it starts in the middle of a line: %q", first)
	}
}

func TestShowSaysWhereEachLogIs(t *testing.T) {
	cache := t.TempDir()
	if err := program(t, cache, "last"); err != nil {
		t.Fatal(err)
	}
	_ = read(t, cache) // and look there from here on
	var out strings.Builder
	if err := Show(&out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"the last words", filepath.Join("log", "daemon.log"), filepath.Join("log", "voice.log"), "nothing yet"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in:\n%s", want, out.String())
		}
	}
}
