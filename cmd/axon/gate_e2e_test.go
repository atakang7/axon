package main

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/acp/key"
	"github.com/atakang7/axon/v2/coder/host/hosttest"
	"github.com/atakang7/axon/v2/daemon/client"
	"github.com/atakang7/axon/v2/tools/pchelper"
)

// letIn says agents may use this machine without asking.
func (p *axonEnvProcess) letIn(t *testing.T) {
	t.Helper()
	if code, out := p.call(t, "POST", "/v1/rules", `{"door":"outside","rule":"free"}`); code != 200 {
		t.Fatalf("letting agents in: %d %s", code, out)
	}
}

// callAs makes a request with the key of one app or agent of this machine.
func (p *axonEnvProcess) callAs(t *testing.T, kind, name, job, path, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("POST", p.url+path, strings.NewReader(body))
	req.Header.Set(home.JobHeader, job)
	res, err := client.As(kind, name).Client(20 * time.Second).Do(req)
	if err != nil {
		t.Error(err)
		return 0, ""
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

// The normal door of the real program: an agent's command waits for your yes,
// the yes counts for that job only, always is remembered over a restart, no
// means no, Voice never runs anything, and a Hub never opens.
func TestTheDoorAsksYou(t *testing.T) {
	path := os.Getenv("PATH")
	hosttest.New(t)
	t.Setenv("PATH", path) // commands need this machine's shell
	t.Setenv("AXON_ENVS", "off")
	folder := t.TempDir()
	trace := filepath.Join(t.TempDir(), "decisions.jsonl")
	t.Setenv("AXON_POLICY_TRACE", trace)
	d := startAxonEnvAs(t, "pc", folder)

	type reply struct {
		code int
		out  string
	}
	run := func(job, word string) chan reply {
		got := make(chan reply, 1)
		go func() {
			code, out := d.callAs(t, key.Agent, "coder", job, "/exec", `{"command":"echo `+word+`"}`)
			got <- reply{code, out}
		}()
		return got
	}
	id := regexp.MustCompile(`"question_id":"(q-[a-z0-9]+)"`)
	question := func(has string) string {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			if _, out := d.call(t, "GET", "/v1/relay/questions", ""); id.MatchString(out) {
				if !strings.Contains(out, has) {
					t.Fatalf("the question says %s, want %q", out, has)
				}
				return id.FindStringSubmatch(out)[1]
			}
		}
		t.Fatal("nobody was asked")
		return ""
	}
	answer := func(q, option string) {
		t.Helper()
		if code, out := d.call(t, "POST", "/v1/relay/answer", `{"question_id":"`+q+`","option_id":"`+option+`"}`); code != 204 {
			t.Fatalf("answering: %d %s", code, out)
		}
	}
	want := func(got chan reply, code int, has string) {
		t.Helper()
		if r := <-got; r.code != code || !strings.Contains(r.out, has) {
			t.Fatalf("got %d %s, want %d with %q", r.code, r.out, code, has)
		}
	}

	first := run("job-1", "first")
	q := question("coder on pc wants to run `echo first` on pc")
	for _, who := range [][2]string{{key.Agent, "coder"}, {key.Agent, "reviewer"}, {key.App, "voice"}} {
		if code, _ := d.callAs(t, who[0], who[1], "", "/v1/relay/answer", `{"question_id":"`+q+`","option_id":"allow_once"}`); code != 403 {
			t.Fatalf("%s answered a question: %d", who[1], code)
		}
	}
	select {
	case r := <-first:
		t.Fatalf("ran without a yes: %+v", r)
	default:
	}
	answer(q, "allow_once")
	want(first, 200, "first")
	want(run("job-1", "again"), 200, "again") // the same job does not ask twice

	other := run("job-2", "other")
	answer(question("echo other"), "reject_once")
	want(other, 403, "you said no")

	always := run("job-3", "always")
	answer(question("echo always"), "allow_always")
	want(always, 200, "always")
	want(run("job-4", "later"), 200, "later")

	for _, try := range [][2]string{{"/exec", `{"command":"echo voice"}`}, {"/put?path=x.txt", "x"}, {"/fetch", `{"path":"x.txt"}`}, {"/mirror/in?ws=w", ""}, {"/mirror/manifest?ws=w", ""}, {"/v1/rules", `{"door":"outside","rule":"free"}`}} {
		if code, out := d.callAs(t, key.App, "voice", "", try[0], try[1]); code != 403 {
			t.Fatalf("voice did %s: %d %s", try[0], code, out)
		}
		if try[0] == "/v1/rules" {
			if code, _ := d.callAs(t, key.Agent, "coder", "", try[0], try[1]); code != 403 {
				t.Fatalf("an agent changed the rules: %d", code)
			}
		}
	}

	// Voice may ask pc-helper, and what pc-helper does outside waits for a yes.
	ask := func(job, word string) chan reply {
		got := make(chan reply, 1)
		go func() {
			code, out := d.callAs(t, key.App, "voice", job, "/v1/pc-helper", `{"tool":"pc_check","args":"{\"action\":\"quick_exec\",\"command\":\"echo `+word+`\"}"}`)
			got <- reply{code, out}
		}()
		return got
	}
	if pchelper.HasDesktop() {
		spoken := ask("talk-1", "spoken")
		answer(question("pc-helper on pc wants to run `echo spoken`, for voice"), "allow_once")
		want(spoken, 200, "spoken")
		want(ask("talk-1", "more"), 200, "more")
		refused := ask("talk-2", "refused")
		answer(question("echo refused"), "reject_once")
		want(refused, 403, "you said no")
	} else {
		want(ask("talk-1", "nobody"), 404, "pc-helper")
	}

	hub := startAxonEnvWithArgs(t, "hub-box", t.TempDir(), "-hub")
	if code, out := hub.callAs(t, key.Agent, "pc-helper", "j", "/exec", `{"command":"echo never"}`); code != 403 {
		t.Fatalf("the hub ran a command: %d %s", code, out)
	}
	b, err := os.ReadFile(trace)
	if err != nil || bytes.Count(b, []byte(`"allowed":true`)) < 4 || bytes.Count(b, []byte(`"allowed":false`)) < 3 {
		t.Fatalf("decisions are not all written down: %v\n%s", err, b)
	}
}
