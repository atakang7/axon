package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
)

// One wish from the phone, all the way: someone builds it, the user changes
// their mind halfway, someone else checks it and sends it back once, and the
// user hears one result, about everything they said.
func TestAWishChangedHalfwayComesBackOnceAndChecked(t *testing.T) { wish(t, "") }

// The same wish, and the power goes in the middle of it.
func TestAWishSurvivesAPowerCut(t *testing.T) { wish(t, "power") }

// The same wish, and the worker who began it hits its limit in the middle.
func TestAWishOutlivesItsWorker(t *testing.T) { wish(t, "limit") }

// The same, but the user asked for that worker. So they are asked, once.
func TestAWishOutlivesTheWorkerTheUserChose(t *testing.T) { wish(t, "chosen") }

func wish(t *testing.T, trouble string) {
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
			by := ""
			if trouble == "chosen" {
				by = `"runner":"claude",`
			}
			return []string{toolChunk("b1", "fleet_agents", `{"action":"spawn","name":"shop","project":"shop",`+by+`"prompt":"Build the shop page","checked_by":"axon"}`), usageChunk(5, 5)}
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
	limited := trouble == "limit" || trouble == "chosen"
	if limited {
		if runtime.GOOS == "windows" {
			t.Skip("the worker that fails is a shell script")
		}
		// Claude did well at this before, so it is given the work.
		var jobs []control.Job
		right, wrong := true, false
		for range 4 {
			jobs = append(jobs, control.Job{Runner: "claude", Took: time.Minute, Right: &right, At: time.Now()},
				control.Job{Runner: "axon", Took: time.Minute, Right: &wrong, At: time.Now()})
		}
		b, _ := json.Marshal(jobs)
		e.writeFile(t, filepath.Join(e.userDir, "env-state", "record.json"), string(b))
		e.writeFile(t, filepath.Join(e.bin, "claude"), "#!/bin/sh\nprintf half > '"+file+"'\n"+
			`echo '{"type":"result","is_error":true,"result":"You have hit your usage limit"}'`+"\n")
		if err := os.Chmod(filepath.Join(e.bin, "claude"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	d := startAxonEnv(t, e.work)

	tg.say("I want a shop page, and have it checked", 0)
	tg.reads(t, "On it.")
	if trouble == "chosen" {
		if l := tg.reads(t, "usage limit"); !strings.Contains(l.Text, "Shall Axon carry on instead?") {
			t.Errorf("no way on is offered: %q", l.Text)
		}
		tg.say("yes", 0)
	}
	select {
	case <-started:
	case <-time.After(20 * time.Second):
		t.Fatal("nobody started building")
	}
	if limited && made() != "half" {
		t.Errorf("the first worker made %q, so it was never asked", made())
	}
	tg.say("oh, and a cart", 0)
	tg.reads(t, "On it.")
	if trouble == "power" {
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

// The worker the user chose hits its limit and says when that ends. The user
// does nothing, the computer even restarts, and the result comes.
func TestAWishWaitsOutALimitByItself(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the worker is a shell script")
	}
	e := newCLIEnv(t)
	t.Setenv("PATH", e.bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	e.llm.reply = func(_ int, body map[string]any) []string {
		msgs, _ := body["messages"].([]any)
		last, _ := json.Marshal(msgs[len(msgs)-1])
		switch {
		case body["model"] == voiceRouteModel && !strings.Contains(string(last), `"role":"tool"`):
			return []string{toolChunk("b1", "fleet_agents", `{"action":"spawn","name":"shop","runner":"claude","prompt":"Build the shop page"}`), usageChunk(5, 5)}
		case body["model"] == voiceRouteModel:
			return []string{textChunk("On it."), usageChunk(5, 5)}
		}
		return []string{textChunk("Shop page"), usageChunk(5, 5)}
	}
	tg := newChat(t)
	asked := filepath.Join(e.work, "asked")
	e.writeFile(t, filepath.Join(e.userDir, ".env"), "FAKE_KEY=k\nOPENROUTER_API_KEY=k\n")
	e.writeFile(t, filepath.Join(e.userDir, "env-state", "phone.json"), `{"token":"T","chat":7,"after":0}`)
	e.writeFile(t, filepath.Join(e.bin, "claude"), "#!/bin/sh\nif [ -e '"+asked+"' ]; then\n"+
		`echo '{"type":"result","result":"The shop page is ready."}'`+"\nelse\n: > '"+asked+"'\n"+
		`echo '{"type":"result","is_error":true,"result":"You have hit your limit, try again in 2 hours"}'`+"\nfi\n")
	if err := os.Chmod(filepath.Join(e.bin, "claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AXON_ENVS", "off")
	t.Setenv("AXON_TELEGRAM_URL", tg.URL)
	t.Setenv("AXON_OPENROUTER_URL", e.llm.srv.URL)
	d := startAxonEnv(t, e.work)

	tg.say("I want a shop page, by Claude", 0)
	tg.reads(t, "On it.")
	if l := tg.reads(t, "limit"); !strings.Contains(l.Text, "It goes on by itself ") {
		t.Errorf("the user is told %q", l.Text)
	}
	// Nobody waits two hours here, so the time is brought forward on disk.
	time.Sleep(200 * time.Millisecond)
	found := 0
	goesOn := regexp.MustCompile(`"goes_on":\s*"[^"]*"`)
	_ = filepath.WalkDir(filepath.Join(e.userDir, "env-state"), func(p string, f os.DirEntry, err error) error {
		if err != nil || f.IsDir() {
			return nil
		}
		if b, _ := os.ReadFile(p); goesOn.Match(b) {
			found++
			b = goesOn.ReplaceAll(b, []byte(`"goes_on":"`+time.Now().Add(time.Second).Format(time.RFC3339Nano)+`"`))
			_ = os.WriteFile(p, b, 0o600)
		}
		return nil
	})
	if found == 0 {
		t.Fatal("the wait is not kept")
	}
	d.killDaemon()
	d.wait(t)
	t.Logf("the phone shows: %q", tg.reads(t, "shop page is ready").Text)
}

// What the user added for later, and was told is heard, is not lost with the
// power: one yes goes on with the work and with what was to come after it.
func TestWordsForLaterSurviveAPowerCut(t *testing.T) {
	e := newCLIEnv(t)
	t.Setenv("PATH", e.bin)
	started, cut := make(chan struct{}), make(chan struct{})
	var once, release sync.Once
	free := func() { release.Do(func() { close(cut) }) }
	t.Cleanup(free)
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
			return []string{toolChunk("b2", "fleet_agents", `{"action":"queue","agent_id":"shop","prompt":"Add a cart too"}`), usageChunk(5, 5)}
		case body["model"] == voiceRouteModel:
			return []string{toolChunk("b1", "fleet_agents", `{"action":"spawn","name":"shop","prompt":"Build the shop page"}`), usageChunk(5, 5)}
		case body["tools"] == nil:
			return say("Shop page")
		case strings.Contains(all, "Build the shop page") && strings.Contains(all, "Add a cart too"):
			return say("The shop page is ready with a cart.")
		}
		once.Do(func() { close(started) })
		<-cut
		return say("The shop page is ready without a cart.")
	}
	tg := newChat(t)
	e.writeFile(t, filepath.Join(e.userDir, ".env"), "FAKE_KEY=k\nOPENROUTER_API_KEY=k\n")
	e.writeFile(t, filepath.Join(e.userDir, "env-state", "phone.json"), `{"token":"T","chat":7,"after":0}`)
	t.Setenv("AXON_ENVS", "off")
	t.Setenv("AXON_TELEGRAM_URL", tg.URL)
	t.Setenv("AXON_OPENROUTER_URL", e.llm.srv.URL)
	d := startAxonEnv(t, e.work)

	tg.say("I want a shop page", 0)
	tg.reads(t, "On it.")
	select {
	case <-started:
	case <-time.After(20 * time.Second):
		t.Fatal("nobody started building")
	}
	tg.say("and after that a cart", 0)
	tg.reads(t, "On it.")
	d.killDaemon() // at once: what was said is already kept
	free()
	time.Sleep(200 * time.Millisecond)
	d.wait(t)
	t.Logf("after the cut: %q", tg.reads(t, "cut off").Text)
	tg.say("yes", 0)
	if got := tg.reads(t, "shop page is ready"); !strings.Contains(got.Text, "with a cart") {
		t.Errorf("the phone shows %q", got.Text)
	}
	select {
	case l := <-tg.seen:
		t.Errorf("one result, but then came %q", l.Text)
	case <-time.After(2 * time.Second):
	}
}
