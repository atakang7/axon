package axon

import (
	"encoding/json"
	"testing"
)

func TestIsShellFileRead(t *testing.T) {
	for cmd, want := range map[string]bool{
		`cd repo && git status --short && grep -rn "GetUsr" . --include="*"`: true,
		`grep -n foo a.go`:          true,
		`find . -name "*.go"`:       true,
		`cat cron.py`:               true,
		`go test ./... | grep FAIL`: false,
		`python -m pytest -q`:       false,
		`git diff | cat`:            false,
	} {
		in, _ := json.Marshal(map[string]string{"command": cmd})
		if got := isShellFileRead(in); got != want {
			t.Errorf("%q = %v, want %v", cmd, got, want)
		}
	}
}
