//go:build linux

package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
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
	there := regexp.MustCompile(`it belongs to the project (\S+) in (\S+): work`)
	e.llm.reply = func(_ int, body map[string]any) []string {
		msgs, _ := body["messages"].([]any)
		last, _ := msgs[len(msgs)-1].(map[string]any)
		if body["model"] == voiceRouteModel {
			if last["role"] == "tool" {
				return []string{textChunk("On it."), usageChunk(5, 5)}
			}
			first, _ := msgs[0].(map[string]any)
			sys, _ := first["content"].(string)
			m := there.FindStringSubmatch(sys)
			if m == nil {
				return []string{textChunk("Which page do you mean?"), usageChunk(5, 5)}
			}
			args, _ := json.Marshal(map[string]string{"action": "spawn", "name": "blue", "project": m[1], "prompt": "Make style.css blue"})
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
