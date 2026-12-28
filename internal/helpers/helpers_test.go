package helpers

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/tool"
)

// TestHelperMCPServer acts as a real stdio MCP JSON-RPC subprocess when invoked
// with GO_WANT_MCP_HELPER=1 by TestMCPIntegration.
func TestHelperMCPServer(t *testing.T) {
	if os.Getenv("GO_WANT_MCP_HELPER") != "1" {
		return
	}
	if note := os.Getenv("MCP_NOTE"); note != "" { // tells the test who runs
		_ = os.WriteFile(note, fmt.Append(nil, os.Getpid()), 0o600)
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(os.Stdout)

	var asker string
	for sc.Scan() {
		var req message
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
			continue
		}
		if req.Method == "notifications/cancelled" {
			_ = os.WriteFile(os.Getenv("MCP_NOTE"), []byte("cancelled"), 0o600)
		}
		if req.Method == "" && string(req.ID) == `"q"` { // Axon's answer to our question
			_ = enc.Encode(message{ID: json.RawMessage(asker), Result: json.RawMessage(
				fmt.Sprintf(`{"content":[{"type":"text","text":"pong %s"}]}`, req.Result))})
		}
		if req.ID == nil || req.Method == "" {
			continue
		}
		switch req.Method {
		case "initialize":
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"protocolVersion": "2024-11-05"},
			})
		case "tools/list": // in two pages
			names, next := []string{"echo_parts", "env_check", "slow_tool", "die_tool", "big_tool", "fail_tool"}, `,"nextCursor":"more"`
			if raw, _ := json.Marshal(req.Params); strings.Contains(string(raw), "more") {
				names, next = []string{"ask_tool", "number_tool", "deaf_tool", "child_tool"}, ""
			}
			var tools []string
			for _, n := range names {
				tools = append(tools, fmt.Sprintf(`{"name":%q}`, n))
			}
			_ = enc.Encode(message{ID: req.ID, Result: json.RawMessage(`{"tools":[` + strings.Join(tools, ",") + `]` + next + `}`)})
		case "tools/call":
			var p struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			}
			raw, _ := json.Marshal(req.Params)
			_ = json.Unmarshal(raw, &p)

			switch p.Name {
			case "echo_parts":
				img := base64.StdEncoding.EncodeToString([]byte("fake-png-bytes"))
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"content": []map[string]any{
							{"type": "text", "text": "part1"},
							{"type": "text", "text": "part2"},
							{"type": "image", "mimeType": "image/png", "data": img},
							{"type": "image", "mimeType": "image/png", "data": img},
						},
					},
				})
			case "env_check":
				txt := fmt.Sprintf("secret=%s custom=%s", os.Getenv("AXON_TEST_SECRET"), os.Getenv("MCP_CUSTOM_VAL"))
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]any{"content": []map[string]any{{"type": "text", "text": txt}}},
				})
			case "fail_tool":
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"isError": true,
						"content": []map[string]any{{"type": "text", "text": "boom"}},
					},
				})
			case "big_tool":
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]any{"content": []map[string]any{{"type": "text", "text": strings.Repeat("x", 12<<20)}}},
				})
			case "die_tool":
				os.Exit(3)
			case "ask_tool": // asks back before it answers, once with the number of the call itself
				asker = string(req.ID)
				_ = enc.Encode(message{ID: req.ID, Method: "roots/list"})
				_ = enc.Encode(message{ID: json.RawMessage(`"q"`), Method: "ping"})
			case "number_tool":
				_ = enc.Encode(message{ID: req.ID, Result: json.RawMessage(
					fmt.Sprintf(`{"content":[{"type":"text","text":"%v"}]}`, p.Arguments["n"]))})
			case "deaf_tool":
				fmt.Fprintln(os.Stderr, "deaf now")
				time.Sleep(time.Hour)
			case "child_tool": // leaves something behind that holds the output open
				child := exec.Command("sleep", "60")
				child.Stdout, child.Stderr = os.Stdout, os.Stderr
				leave(child)
				_ = child.Start()
				os.Exit(3)
			case "slow_tool":
				time.Sleep(10 * time.Second)
			}
		}
	}
	os.Exit(0)
}

func TestMCPIntegration(t *testing.T) {
	t.Setenv("AXON_TEST_SECRET", "top-secret-value")

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	client, tools, err := Start(Server{
		Command:    exe,
		Args:       []string{"-test.run=^TestHelperMCPServer$"},
		Env:        []string{"GO_WANT_MCP_HELPER=1", "MCP_CUSTOM_VAL=hello"},
		IsolateEnv: true,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer client.Close()

	byName := map[string]Tool{}
	for _, tl := range tools {
		byName[tl.Name] = tl
	}

	// 1. Nil inputSchema was defaulted so Agent.New accepts the tool
	echoTool, ok := byName["echo_parts"]
	if !ok || echoTool.Parameters == nil {
		t.Fatalf("echo_parts missing or nil schema: %+v", echoTool)
	}

	// 2. Multi-part text joined with newline + 2 distinct temp image files (and empty/null args default to {})
	if _, err := echoTool.Call(context.Background(), nil); err != nil {
		t.Fatalf("echo_parts with nil args: %v", err)
	}
	if _, err := echoTool.Call(context.Background(), json.RawMessage(`null`)); err != nil {
		t.Fatalf("echo_parts with null args: %v", err)
	}
	out, err := echoTool.Call(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("echo_parts: %v", err)
	}
	if !strings.Contains(out, "part1\npart2") {
		t.Fatalf("expected newline-separated text parts, got %q", out)
	}
	// Extract both saved screenshot paths and verify they are distinct & exist
	var savedPaths []string
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, tool.PictureSaved) && strings.HasSuffix(line, "]") {
			p := strings.TrimSuffix(strings.TrimPrefix(line, tool.PictureSaved), "]")
			savedPaths = append(savedPaths, p)
			defer os.Remove(p)
		}
	}
	if len(savedPaths) != 2 || savedPaths[0] == savedPaths[1] {
		t.Fatalf("expected 2 unique image files, got %v", savedPaths)
	}

	// 3. IsolateEnv strips parent secret while keeping explicit Env
	envOut, err := byName["env_check"].Call(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("env_check: %v", err)
	}
	if envOut != "secret= custom=hello" {
		t.Fatalf("IsolateEnv check = %q, want %q", envOut, "secret= custom=hello")
	}

	// 4. isError: true surfaces as Go error
	if _, err := byName["fail_tool"].Call(context.Background(), json.RawMessage(`{}`)); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("expected mcp tool error containing boom, got %v", err)
	}

	// 5. Context cancellation returns promptly on slow tool
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if _, err := byName["slow_tool"].Call(ctx, json.RawMessage(`{}`)); err == nil {
		t.Fatalf("expected cancellation error for slow_tool")
	}

	// 6. Close is idempotent and reaps subprocess cleanly
	if err := client.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

// A helper that dies in the middle of the work is there again for the next
// call; what it died over is not done twice behind the user's back.
func TestAHelperThatDiesIsStartedAgain(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	h, tools, err := Start(Server{Command: exe, Args: []string{"-test.run=^TestHelperMCPServer$"},
		Env: []string{"GO_WANT_MCP_HELPER=1", "MCP_CUSTOM_VAL=kept"}})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	ctx := context.Background()
	call := func(name string) (string, error) {
		for _, tool := range tools {
			if tool.Name == name {
				return tool.Call(ctx, nil)
			}
		}
		t.Fatalf("no tool %s", name)
		return "", nil
	}
	for range 2 { // not only once
		if _, err := call("die_tool"); err == nil || !strings.Contains(err.Error(), "may or may not have been done") {
			t.Fatalf("a call the helper died over should say so: %v", err)
		}
		out, err := call("env_check")
		if err != nil || !strings.Contains(out, "custom=kept") || !strings.Contains(out, "was started again") {
			t.Fatalf("the helper should be back and say it is new: %q, %v", out, err)
		}
		if out, err = call("env_check"); err != nil || strings.Contains(out, "started again") {
			t.Fatalf("it should be said once: %q, %v", out, err)
		}
	}

	// A big answer, such as a picture of a large page, arrives whole.
	if out, err := call("big_tool"); err != nil || len(out) != 12<<20 {
		t.Fatalf("of a big answer came %d bytes, %v", len(out), err)
	}

	// Its pipe is gone, but nobody has noticed the death yet.
	h.client.writing.Lock()
	h.client.stdin.Close()
	h.client.writing.Unlock()
	if out, err := call("env_check"); err != nil || !strings.Contains(out, "custom=kept") {
		t.Fatalf("a request that never arrived should be asked again: %q, %v", out, err)
	}

	// Many at once start it once.
	_, _ = call("die_tool")
	var wg sync.WaitGroup
	var starts atomic.Int32
	for range 8 {
		wg.Go(func() {
			out, err := call("env_check")
			if err != nil {
				t.Error(err)
			}
			if strings.Contains(out, "started again") {
				starts.Add(1)
			}
		})
	}
	wg.Wait()
	if starts.Load() != 1 {
		t.Errorf("started %d times", starts.Load())
	}

	h.Close()
	if _, err := call("env_check"); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Errorf("a closed helper must stay closed: %v", err)
	}
}

// begin starts the test's helper; use calls one of its tools.
func begin(t *testing.T, env ...string) (h *Helper, use func(ctx context.Context, name, args string) (string, error)) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	h, tools, err := Start(Server{Command: exe, Args: []string{"-test.run=^TestHelperMCPServer$"},
		Env: append(env, "GO_WANT_MCP_HELPER=1")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h, func(ctx context.Context, name, args string) (string, error) {
		for _, tool := range tools {
			if tool.Name == name {
				return tool.Call(ctx, json.RawMessage(args))
			}
		}
		return "", fmt.Errorf("no tool %s", name)
	}
}

// soon fails the test when f takes longer than anybody would wait.
func soon(t *testing.T, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal(what + " never ended")
	}
}

// What a server asks Axon is not taken for the answer to what Axon asked,
// though both count from one, and a ping is answered.
func TestAServersQuestionIsNotAnAnswer(t *testing.T) {
	_, use := begin(t)
	soon(t, "the call", func() {
		if out, err := use(t.Context(), "ask_tool", ""); err != nil || out != "pong {}" {
			t.Errorf("%q, %v", out, err)
		}
	})
}

// "Stop" stops, also when the helper has stopped reading, and so does closing.
func TestAHelperThatStoppedReadingHoldsNothingUp(t *testing.T) {
	h, use := begin(t)
	ctx, cancel := context.WithCancel(t.Context())
	go func() { _, _ = use(ctx, "deaf_tool", "") }()
	time.Sleep(200 * time.Millisecond)
	big := `{"n":"` + strings.Repeat("x", 4<<20) + `"}` // more than a pipe holds
	soon(t, "the call", func() {
		short, end := context.WithTimeout(ctx, 200*time.Millisecond)
		defer end()
		if _, err := use(short, "number_tool", big); !errors.Is(err, context.DeadlineExceeded) {
			t.Error(err)
		}
	})
	cancel()
	soon(t, "closing", func() { _ = h.Close() })
}

// A helper hears that a call was given up, so it does not go on alone.
func TestAHelperHearsOfStop(t *testing.T) {
	note := filepath.Join(t.TempDir(), "note")
	_, use := begin(t, "MCP_NOTE="+note)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := use(ctx, "ask_nobody", ""); err == nil {
		t.Fatal("there is no such tool")
	}
	if _, err := use(ctx, "slow_tool", ""); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	for range 150 { // the test's helper reads again after ten seconds
		if b, _ := os.ReadFile(note); string(b) == "cancelled" {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Error("the helper was not told")
}

// Many calls at once each get their own answer.
func TestManyCallsAtOnceGetTheirOwnAnswers(t *testing.T) {
	_, use := begin(t)
	var wg sync.WaitGroup
	for i := range 200 {
		wg.Go(func() {
			if out, err := use(t.Context(), "number_tool", fmt.Sprintf(`{"n":%d}`, i)); err != nil || out != fmt.Sprint(i) {
				t.Errorf("call %d got %q, %v", i, out, err)
			}
		})
	}
	soon(t, "the calls", wg.Wait)
}

// Fifty helpers killed in the middle of a call: each call says so, and each
// next call finds its helper started again.
func TestFiftyHelpersKilledInTheMiddle(t *testing.T) {
	var wg sync.WaitGroup
	room := make(chan struct{}, 8) // starting them all at once only measures the computer
	for range 50 {
		wg.Go(func() {
			room <- struct{}{}
			defer func() { <-room }()
			h, use := begin(t)
			first := h.client
			go func() { // not before the call is there, or the next helper gets it
				for !strings.Contains(first.stderr.String(), "deaf now") {
					time.Sleep(5 * time.Millisecond)
				}
				_ = first.group.Terminate(true)
			}()
			if _, err := use(t.Context(), "deaf_tool", ""); err == nil || !strings.Contains(err.Error(), "may or may not have been done") {
				t.Errorf("the cut call said %v", err)
			}
			if out, err := use(t.Context(), "number_tool", `{"n":7}`); err != nil || !strings.HasSuffix(out, "started again: whatever it had open is gone]\n7") {
				t.Errorf("the next call got %q, %v", out, err)
			}
		})
	}
	wg.Wait()
}

// Calls racing with a close end, one way or the other.
func TestClosingWhileCallsRun(t *testing.T) {
	for range 5 {
		h, use := begin(t)
		var wg sync.WaitGroup
		for range 20 {
			wg.Go(func() { _, _ = use(t.Context(), "slow_tool", "") })
		}
		time.Sleep(20 * time.Millisecond)
		soon(t, "closing", func() { _ = h.Close(); _ = h.Close() })
		soon(t, "the calls", wg.Wait)
	}
}

// Everything in an answer reaches the agent, or it hears what did not.
func TestNothingInAnAnswerIsDroppedInSilence(t *testing.T) {
	for raw, want := range map[string]string{
		`{"content":[{"type":"resource","resource":{"uri":"file:///a","text":"inside"}}]}`: "inside",
		`{"content":[{"type":"resource_link","uri":"file:///a"}]}`:                         "file:///a",
		`{"content":[{"type":"audio","data":"AA=="}]}`:                                     "[audio left out: it cannot be read here]",
		`{"content":[],"structuredContent":{"sum":3}}`:                                     `{"sum":3}`,
		`{"content":[{"type":"image","data":"%%"}]}`:                                       "[a picture came but cannot be read",
		`{"content":[{"type":"image"}]}`:                                                   "[a picture came but cannot be read",
	} {
		if said, failed, err := read(json.RawMessage(raw)); err != nil || failed || !strings.HasPrefix(said, want) {
			t.Errorf("%s: %q, %v, %v", raw, said, failed, err)
		}
	}
}

// Whatever a program writes, Axon reads on and answers only what was asked.
func FuzzWhateverAHelperWrites(f *testing.F) {
	for _, s := range []string{"", "hello\n", `{"id":1,"result":{}}` + "\n", `{"id":"a","method":"ping"}` + "\n",
		`{"id":1,"result":{"content":[{"type":"text","text":"x"}]}}` + "\n" + `{"id":1}`, "[1]\nnull\n\x00"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		answer := make(chan message, 1)
		c := &client{stdin: nowhere{}, done: make(chan struct{}), waiting: map[int64]chan message{1: answer}}
		c.close.Do(func() {}) // there is no program to end
		c.listen(strings.NewReader(s))
		select {
		case m := <-answer:
			if m.Method != "" {
				t.Fatalf("a question was taken for an answer: %q", s)
			}
			if !strings.Contains(s, "image") { // would be saved
				_, _, _ = read(m.Result)
			}
		default:
		}
	})
}

type nowhere struct{}

func (nowhere) Write(b []byte) (int, error) { return len(b), nil }
func (nowhere) Close() error                { return nil }
