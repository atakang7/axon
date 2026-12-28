package tools

import (
	"strings"
	"testing"
)

func TestRejectSuspiciousSaveShrinkExemptsContract(t *testing.T) {
	long := strings.Repeat("line\n", 40)
	short := "short contract\n"
	if err := rejectSuspiciousSaveShrink("/tmp/repo/CONTRACT.md", long, short); err != nil {
		t.Fatalf("expected CONTRACT.md shrink to be allowed, got: %v", err)
	}
	if err := rejectSuspiciousSaveShrink("/tmp/repo/main.go", long, short); err == nil {
		t.Fatalf("expected non-contract code file shrink to be rejected")
	}
}

func TestLooksLikeShellFilePatch(t *testing.T) {
	cases := []struct {
		cmd  string
		want bool
	}{
		{"sed -i 's/foo/bar/g' main.py", true},
		{"cat > blender/dbg.py <<'EOF'\nprint(1)\nEOF", true},
		{"python - <<'EOF'\nopen('a.py','w').write('x')\nEOF", true},
		{"python3 - <<EOF\nprint(1)\nEOF", true},
		{"go test ./...", false},
		{"python -m unittest discover -s tests", false},
	}
	for _, tc := range cases {
		if got := looksLikeShellFilePatch(tc.cmd); got != tc.want {
			t.Errorf("looksLikeShellFilePatch(%q) = %v, want %v", tc.cmd, got, tc.want)
		}
	}
}

func TestBashOutputNextSilentHangBreaker(t *testing.T) {
	sh := &bgShell{ID: "bash_3"}
	if got := sh.recordPoll(false); got != 1 {
		t.Fatalf("first empty poll = %d, want 1", got)
	}
	if got := sh.recordPoll(false); got != 2 {
		t.Fatalf("second empty poll = %d, want 2", got)
	}
	msg := bashOutputNext(sh, "running", "", 30, false, "", 2)
	if !strings.Contains(msg, "kill_shell(bash_3)") || !strings.Contains(msg, "2 consecutive polls") {
		t.Fatalf("expected silent-hang breaker note, got: %q", msg)
	}
	if got := sh.recordPoll(true); got != 0 {
		t.Fatalf("poll with output should reset counter, got %d", got)
	}
}
