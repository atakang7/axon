package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/agents/coder/host/hosttest"
)

// A daemon nobody watches crashes and comes back; `axon log` says why it
// stopped, and nothing of what its agents were told.
func TestTheLogSaysWhyTheDaemonCrashed(t *testing.T) {
	e := hosttest.New(t)
	key := "made-up-" + strings.Repeat("k", 12)
	t.Setenv("AXON_ENVS", "off")
	t.Setenv("AXON_OPENROUTER_URL", e.LLM.Srv.URL)
	t.Setenv("OPENROUTER_API_KEY", key)
	e.WriteFile(t, filepath.Join(e.UserDir, ".env"), "FAKE_KEY=k\nOPENROUTER_API_KEY="+key+"\n")
	shop := filepath.Join(e.Work, "shop")
	if err := os.MkdirAll(shop, 0o755); err != nil {
		t.Fatal(err)
	}
	e.LLM.Script(scriptedAgent(shop))
	axonEnv := startAxonEnv(t, e.Work)
	user := axonEnv.user(t)
	user.asks(t, "shop", "Build the shop page")
	user.hears(t, "The shop page is ready.")

	e.WriteFile(t, filepath.Join(axonEnv.pids, "crash"), "")
	var log string
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		log = readLog(t)
		if _, after, crashed := strings.Cut(log, "restarting"); crashed && strings.Contains(after, `axon env "here"`) {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("no crash and new start in the log:\n%s", log)
		}
	}
	axonEnv.wait(t)
	for _, want := range []string{"assignment to entry in nil map", "crashWhenAsked", "daemon stopped (exit status 2)"} {
		if !strings.Contains(log, want) {
			t.Errorf("no %q in the log:\n%s", want, log)
		}
	}
	for _, private := range []string{"Build the shop page", "The shop page is ready", key} {
		if strings.Contains(log, private) {
			t.Errorf("%q is in the log:\n%s", private, log)
		}
	}
}

// Started at login, Voice has nobody to tell why it can't run.
func TestTheLogSaysWhyVoiceDidNotStart(t *testing.T) {
	e := hosttest.New(t)
	t.Setenv("OPENROUTER_API_KEY", "")
	e.WriteFile(t, filepath.Join(e.UserDir, ".env"), "FAKE_KEY=k\n")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self, "voice", "-fg")
	cmd.Env = append(os.Environ(), "AXON_TEST_PIDS="+t.TempDir())
	if err := cmd.Run(); err == nil {
		t.Fatal("Voice started without a key")
	}
	if log := readLog(t); !strings.Contains(log, "stopped: OPENROUTER_API_KEY is not set") {
		t.Errorf("the log:\n%s", log)
	}
}

func readLog(t *testing.T) string {
	t.Helper()
	out, _, err := runArgs(t, "log")
	if err != nil {
		t.Fatal(err)
	}
	return out
}
