package helper

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

const fakeEnv = "AXON_TEST_FAKE_HELPER"

func TestMain(m *testing.M) {
	if os.Getenv(fakeEnv) == "1" {
		fake()
		return
	}
	os.Exit(m.Run())
}

// fake is a pc-helper that does nothing real. "die" ends it, "meet" is answered
// only once two of them run.
func fake() {
	var met []json.RawMessage
	sc := bufio.NewScanner(os.Stdin)
	say := func(id json.RawMessage, text string) {
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{
			"content": []map[string]string{{"type": "text", "text": text}},
			"_meta":   map[string]any{"axon": map[string]string{"receipt": "did " + text}},
		}})
		fmt.Println(string(b))
	}
	for sc.Scan() {
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		if json.Unmarshal(sc.Bytes(), &m) != nil || m.Method != "tools/call" {
			continue
		}
		switch m.Params.Name {
		case "die":
			os.Exit(1)
		case "meet":
			if met = append(met, m.ID); len(met) == 2 {
				say(met[0], "met")
				say(met[1], "met")
				met = nil
			}
		default:
			say(m.ID, fmt.Sprint(os.Getpid()))
		}
	}
}

func fakeClient(t *testing.T) *Client {
	c := &Client{command: func() (*exec.Cmd, error) {
		exe, err := os.Executable()
		if err != nil {
			return nil, err
		}
		cmd := exec.Command(exe)
		cmd.Env = append(os.Environ(), fakeEnv+"=1")
		return cmd, nil
	}}
	t.Cleanup(c.Close)
	return c
}

func TestItRunsAtOnceAndStartsAgain(t *testing.T) {
	c := fakeClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	first, receipt := c.Do(ctx, "pid", "{}")
	if receipt != "did "+first {
		t.Fatalf("no receipt: %q %q", first, receipt)
	}

	var both sync.WaitGroup
	for range 2 {
		both.Go(func() {
			if got, _ := c.Do(ctx, "meet", "{}"); got != "met" {
				t.Errorf("two calls did not run at once: %q", got)
			}
		})
	}
	both.Wait()

	if got, _ := c.Do(ctx, "die", "{}"); !strings.Contains(got, "stopped") {
		t.Fatalf("a call in a dying helper: %q", got)
	}
	if again, _ := c.Do(ctx, "pid", "{}"); again == first || strings.Contains(again, " ") {
		t.Fatalf("not started again: %q after %q", again, first)
	}
}

func TestAHelperThatCannotStartIsStillAskedAbout(t *testing.T) {
	c := &Client{command: func() (*exec.Cmd, error) { return exec.Command("no-such-program-axon"), nil }}
	if what, looks := c.Plan("pc_audio", "{}"); what != "pc_audio" || looks {
		t.Fatalf("plan: %q %v", what, looks)
	}
	if got, _ := c.Do(context.Background(), "pc_audio", "{}"); !strings.Contains(got, "could not be started") {
		t.Fatalf("do: %q", got)
	}
}
