package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// One wish from the phone, all the way: someone builds it, the user changes
// their mind halfway, someone else checks it and sends it back once, and the
// user hears one result, about everything they said.
func TestAWishChangedHalfwayComesBackOnceAndChecked(t *testing.T) { wish(t, false) }

// The same wish, and the power goes in the middle of it.
func TestAWishSurvivesAPowerCut(t *testing.T) { wish(t, true) }

func wish(t *testing.T, powerCut bool) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	e := newCLIEnv(t)
	t.Setenv("PATH", e.bin+string(os.PathListSeparator)+filepath.Dir(git))
	shop := filepath.Join(e.work, "shop")
	if err := os.MkdirAll(shop, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(shop, "shop.txt")
	made := func() string { b, _ := os.ReadFile(file); return string(b) }

	started, changed := make(chan struct{}), make(chan struct{})
	var once, release sync.Once
	free := func() { release.Do(func() { close(changed) }) }
	t.Cleanup(free)
	var mu sync.Mutex
	var verdicts []string
	e.llm.reply = func(_ int, body map[string]any) []string {
		say := func(s string) []string { return []string{textChunk(s), usageChunk(5, 5)} }
		raw, _ := json.Marshal(body["messages"])
		all := string(raw)
		msgs, _ := body["messages"].([]any)
		lastRaw, _ := json.Marshal(msgs[len(msgs)-1])
		last := string(lastRaw)
		switch {
		case body["model"] == voiceRouteModel && strings.Contains(last, `"role":"tool"`):
			return say("On it.")
		case body["model"] == voiceRouteModel && strings.Contains(last, "yes"):
			return say("Yes to what?")
		case body["model"] == voiceRouteModel && strings.Contains(last, "cart"):
			return []string{toolChunk("b2", "fleet_agents", `{"action":"steer","agent_id":"shop","prompt":"Add a cart too"}`), usageChunk(5, 5)}
		case body["model"] == voiceRouteModel:
			return []string{toolChunk("b1", "fleet_agents", `{"action":"spawn","name":"shop","project":"shop","prompt":"Build the shop page","checked_by":"axon"}`), usageChunk(5, 5)}
		case body["tools"] == nil:
			return say("Shop page")
		case strings.Contains(all, "[Cycle Verification"):
			v := "VERDICT: PASS"
			if made() != "cart and title" || !strings.Contains(all, "Add a cart too") {
				v = "VERDICT: REVISE\n- the title is missing"
			}
			mu.Lock()
			verdicts = append(verdicts, v)
			mu.Unlock()
			return say(v)
		}
		want := "plain"
		if strings.Contains(all, "Add a cart too") {
			want = "cart"
		}
		if strings.Contains(all, "the title is missing") {
			want = "cart and title"
		}
		if made() == want {
			return say("The shop page is ready with " + want + ".")
		}
		if want == "plain" {
			once.Do(func() { close(started) })
			<-changed
		}
		args, _ := json.Marshal(map[string]string{"path": file, "content": want})
		return []string{toolChunk("w-"+strings.ReplaceAll(want, " ", "-"), "write_file", string(args)), usageChunk(5, 5)}
	}
	tg := newChat(t)
	e.writeFile(t, filepath.Join(e.userDir, ".env"), "FAKE_KEY=k\nOPENROUTER_API_KEY=k\n")
	e.writeFile(t, filepath.Join(e.userDir, "env-state", "phone.json"), `{"token":"T","chat":7,"after":0}`)
	t.Setenv("AXON_ENVS", "off")
	t.Setenv("AXON_TELEGRAM_URL", tg.URL)
	t.Setenv("AXON_OPENROUTER_URL", e.llm.srv.URL)
	d := startAxonEnv(t, e.work)

	tg.say("I want a shop page, and have it checked", 0)
	tg.reads(t, "On it.")
	select {
	case <-started:
	case <-time.After(20 * time.Second):
		t.Fatal("nobody started building")
	}
	tg.say("oh, and a cart", 0)
	tg.reads(t, "On it.")
	if powerCut {
		d.killDaemon()
		free()
		time.Sleep(200 * time.Millisecond)
		d.wait(t)
		t.Logf("after the cut: %q", tg.reads(t, "cut off").Text)
		tg.say("yes", 0)
	}
	free()

	got := tg.reads(t, "shop page is ready")
	if !strings.Contains(got.Text, "with cart and title") {
		t.Errorf("told before it was right: %q", got.Text)
	}
	if !strings.Contains(got.Text, "It's checked.") {
		t.Errorf("it does not say that it was checked: %q", got.Text)
	}
	if made() != "cart and title" {
		t.Errorf("made %q", made())
	}
	mu.Lock()
	if n := len(verdicts); n < 2 || verdicts[n-1] != "VERDICT: PASS" {
		t.Errorf("verdicts %q", verdicts)
	}
	mu.Unlock()
	select {
	case l := <-tg.seen:
		t.Errorf("one wish, one result, but then came %q", l.Text)
	case <-time.After(2 * time.Second):
	}
	t.Logf("the phone shows: %q", got.Text)
}
