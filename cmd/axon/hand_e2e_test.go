//go:build linux

package main

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/feedback"
)

// The user left a file of the shop open on the computer and says from the
// phone "make that page blue". They never name the project: the work must
// still land in it, and in no other.
func TestThatPageIsTheOneLeftOpenOnTheComputer(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	e := newCLIEnv(t)
	t.Setenv("PATH", e.bin+string(os.PathListSeparator)+filepath.Dir(git))
	shop := filepath.Join(e.work, "shop")
	for _, dir := range []string{shop, filepath.Join(e.work, "blog")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// A desktop with two windows, the shop's in front.
	for name, script := range map[string]string{
		"wmctrl":  "#!/bin/sh\necho '0x00000001  0 1 host index.md - blog - Editor'\necho '0x00000002  0 1 host style.css - shop - Editor'\n",
		"xdotool": "#!/bin/sh\necho 2\n",
	} {
		if err := os.WriteFile(filepath.Join(e.bin, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("DISPLAY", ":99")
	e.llm.reply = makesThatBlue()
	tg := newChat(t)
	e.writeFile(t, filepath.Join(e.userDir, ".env"), "FAKE_KEY=k\nOPENROUTER_API_KEY=k\n")
	e.writeFile(t, filepath.Join(e.userDir, "env-state", "phone.json"), `{"token":"T","chat":7,"after":0}`)
	t.Setenv("AXON_ENVS", "off")
	t.Setenv("AXON_TELEGRAM_URL", tg.URL)
	t.Setenv("AXON_OPENROUTER_URL", e.llm.srv.URL)
	startAxonEnv(t, e.work)

	tg.say("make that page blue", 0)
	tg.reads(t, "The page is blue.")
	if b, _ := os.ReadFile(filepath.Join(shop, "style.css")); strings.TrimSpace(string(b)) != "blue" {
		t.Errorf("the shop's page is %q", b)
	}
	if _, err := os.Stat(filepath.Join(e.work, "blog", "style.css")); err == nil {
		t.Error("the blog was changed")
	}
}

// makesThatBlue is a brain that only goes by what it is told about the window
// in front, and a worker that writes where it was put.
func makesThatBlue() func(int, map[string]any) []string {
	onMachine := regexp.MustCompile(`Give that work machine=(\S+)\.`)
	there := regexp.MustCompile(`it belongs to the project (\S+) in (\S+): work`)
	return func(_ int, body map[string]any) []string {
		msgs, _ := body["messages"].([]any)
		last, _ := msgs[len(msgs)-1].(map[string]any)
		if body["model"] == voiceRouteModel {
			if last["role"] == "tool" {
				return []string{textChunk("On it."), usageChunk(5, 5)}
			}
			first, _ := msgs[0].(map[string]any)
			sys, _ := first["content"].(string)
			m := there.FindStringSubmatch(sys)
			at := onMachine.FindStringSubmatch(sys)
			if m == nil {
				return []string{textChunk("Which page do you mean?"), usageChunk(5, 5)}
			}
			spawn := map[string]string{"action": "spawn", "name": "blue", "project": m[1], "prompt": "Make style.css blue"}
			if at != nil {
				spawn["machine"] = at[1]
			}
			args, _ := json.Marshal(spawn)
			return []string{toolChunk("b1", "fleet_agents", string(args)), usageChunk(5, 5)}
		}
		if body["tools"] == nil {
			return []string{textChunk("Blue page"), usageChunk(5, 5)}
		}
		if raw, _ := json.Marshal(msgs); strings.Contains(string(raw), `"tool_call_id":"w1"`) {
			return []string{textChunk("The page is blue."), usageChunk(5, 5)}
		}
		// A path without a folder: it lands wherever the agent was put to work.
		return []string{toolChunk("w1", "write_file", `{"path":"style.css","content":"blue"}`), usageChunk(5, 5)}
	}
}

// The same with two machines: the chat is answered by the PC, but the user
// was last at the laptop, so its window is the one they mean.
func TestThatPageIsOnTheMachineTheyWereLastAt(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	e := newCLIEnv(t)
	t.Setenv("PATH", e.bin+string(os.PathListSeparator)+filepath.Dir(git))
	for name, script := range map[string]string{
		"wmctrl":     "#!/bin/sh\nread -r l < \"$XDG_CONFIG_HOME/title\"\necho \"0x00000002  0 1 host $l\"\n",
		"xdotool":    "#!/bin/sh\necho 2\n",
		"xprintidle": "#!/bin/sh\nread -r l < \"$XDG_CONFIG_HOME/idle\"\necho $l\n",
	} {
		if err := os.WriteFile(filepath.Join(e.bin, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	e.llm.reply = makesThatBlue()
	tg := newChat(t)
	pcAt, laptopAt := freeAddr(t), freeAddr(t)
	for k, v := range map[string]string{"DISPLAY": ":99", "AXON_ENVS": pcAt + "," + laptopAt, "AXON_ENV_NEIGHBOURS": "off", "AXON_OWN": "127.0.0.1",
		"AXON_TEST_FAST": "1", "AXON_TELEGRAM_URL": tg.URL, "AXON_OPENROUTER_URL": e.llm.srv.URL} {
		t.Setenv(k, v)
	}
	works := map[string]string{}
	for _, m := range []struct{ name, at, title, idle string }{
		{"laptop", laptopAt, "style.css - shop - Editor", "60000"},
		{"pc", pcAt, "index.md - blog - Editor", "7200000"},
	} {
		c := *e
		c.xdg = filepath.Join(e.root, m.name)
		c.userDir = filepath.Join(c.xdg, "axon")
		c.work = filepath.Join(c.xdg, "work")
		works[m.name] = c.work
		for _, p := range []string{"shop", "blog"} {
			if err := os.MkdirAll(filepath.Join(c.work, p), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("XDG_CONFIG_HOME", c.xdg)
		t.Setenv("AXON_DATA_DIR", filepath.Join(c.xdg, "data"))
		c.writeAxon(t, e.llm.srv.URL)
		c.writeAgent(t, "provider: fake\nmodel: m1\n")
		c.writeFile(t, filepath.Join(c.userDir, ".env"), "FAKE_KEY=k\nOPENROUTER_API_KEY=k\n")
		c.writeFile(t, filepath.Join(c.xdg, "title"), m.title+"\n")
		c.writeFile(t, filepath.Join(c.xdg, "idle"), m.idle+"\n")
		if m.name == "pc" {
			c.writeFile(t, filepath.Join(c.userDir, "env-state", "phone.json"), `{"token":"T","chat":7,"after":0}`)
		}
		startAxonEnvAt(t, m.name, c.work, m.at)
	}
	tg.say("make that page blue", 0)
	tg.reads(t, "The page is blue.")
	if b, _ := os.ReadFile(filepath.Join(works["laptop"], "shop", "style.css")); string(b) != "blue" {
		t.Errorf("the page on the laptop is %q", b)
	}
	if _, err := os.Stat(filepath.Join(works["pc"], "shop", "style.css")); err == nil {
		t.Error("the PC's copy was changed")
	}

	// They walk from the PC to the laptop: only its voice may speak now.
	e.writeFile(t, filepath.Join(e.root, "pc", "idle"), "90000\n")
	for _, at := range []string{pcAt, laptopAt} {
		go feedback.Client{BaseURL: "http://" + at}.Listen(t.Context(), func(feedback.News) {})
	}
	speaks := func(at string) bool {
		res, err := http.Get("http://" + at + "/v1/hand/here")
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode == http.StatusNoContent
	}
	for end := time.Now().Add(10 * time.Second); !speaks(laptopAt) || speaks(pcAt); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("laptop speaks: %v, pc speaks: %v", speaks(laptopAt), speaks(pcAt))
		}
	}
}
