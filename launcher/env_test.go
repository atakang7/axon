package launcher

import (
	"fmt"
	"io"
	"os"
	"sync"
	"testing"
)

// TestMain lets the test binary be the program of a downloaded release.
func TestMain(m *testing.M) {
	if mode := os.Getenv("AXON_TEST_FAKE_CANDIDATE"); mode != "" {
		os.Exit(fakeCandidate(mode, os.Args[1:]))
	}
	os.Exit(m.Run())
}

// newHome gives a test a folder of its own, where this user's files are too.
func newHome(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, k := range []string{"HOME", "USERPROFILE", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME", "LOCALAPPDATA"} {
		t.Setenv(k, root)
	}
	t.Setenv("AXON_ENV", "")
	return root
}

// printed is what f writes to the screen.
func printed(t *testing.T, f func()) string {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	var out []byte
	var wg sync.WaitGroup
	wg.Go(func() { out, _ = io.ReadAll(r) })
	defer func() { os.Stdout = old }()
	f()
	_ = w.Close()
	wg.Wait()
	return string(out)
}

// fakeCandidate plays a downloaded release binary for the update smoke test.
// mode picks how it misbehaves: ok, badversion, failversion, failmodel, empty.
func fakeCandidate(mode string, args []string) int {
	if len(args) > 0 && args[0] == "-version" {
		switch mode {
		case "failversion":
			fmt.Println("crash")
			return 1
		case "badversion":
			fmt.Println("hello")
			return 0
		}
		fmt.Println("axon v9.9.9")
		return 0
	}
	switch mode {
	case "failmodel":
		fmt.Println("no model")
		return 1
	case "empty":
		return 0
	}
	fmt.Println("OK")
	return 0
}
