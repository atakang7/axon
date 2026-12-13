package axon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func gateAgent(msgs ...Msg) *Agent {
	return &Agent{tools: []Tool{{Name: "brother"}, {Name: "council"}, {Name: "write_file"}, {Name: "bash"}},
		session: &Session{Messages: msgs}}
}

func gcall(id, name, args string) Msg {
	var tc ToolCall
	tc.ID, tc.Function.Name, tc.Function.Arguments = id, name, args
	return Msg{Role: "assistant", ToolCalls: []ToolCall{tc}}
}

func gresult(id, out string) Msg { return Msg{Role: "tool", ToolCallID: id, Content: out} }

func TestTeamGate(t *testing.T) {
	write := json.RawMessage(`{"path":"a.html","mode":"save","content":"x"}`)
	user := Msg{Role: "user", Content: "make a game"}

	if gateAgent(user).teamBlock("write_file", write) == "" {
		t.Fatal("write before brother must be refused")
	}
	if gateAgent(user).teamBlock("bash", json.RawMessage(`{"command":"python - <<EOF\nopen('a.html','w').write('x')\nEOF"}`)) == "" {
		t.Fatal("bash write before brother must be refused")
	}
	if gateAgent(user).teamBlock("write_file", json.RawMessage(`{"path":"a.go","content":"x"}`)) != "" {
		t.Fatal("plain code must not wait for brother")
	}
	if gateAgent(user).teamBlock("bash", json.RawMessage(`{"command":"ls -a"}`)) != "" {
		t.Fatal("read-only bash must pass")
	}
	asked := []Msg{user, gcall("b", "brother", `{}`), gresult("b", "1/1 responded: plan")}
	if gateAgent(asked...).teamBlock("write_file", write) != "" {
		t.Fatal("write after brother must pass")
	}
	photo := append(append([]Msg{}, asked...), gcall("p", "view_image", `{"path":"photo.jpg"}`), gresult("p", "img"))
	if got := gateAgent(photo...).teamBlock("write_file", write); got != "" {
		t.Fatalf("looking at a downloaded photo is not self-review: %s", got)
	}
	shot := append(append([]Msg{}, asked...), gcall("w", "write_file", string(write)), gresult("w", "ok"), gcall("s", "view_image", `{}`), gresult("s", "img"))
	if gateAgent(shot...).teamBlock("write_file", write) == "" {
		t.Fatal("write right after a screenshot must be refused")
	}
	textOnlyCouncil := append(append([]Msg{}, shot...), gcall("c0", "council", `{"prompt":"looks ok?"}`), gresult("c0", "2/2 responded: PASS"))
	if gateAgent(textOnlyCouncil...).teamBlock("write_file", write) == "" {
		t.Fatal("council without screenshot artifacts must not clear no-self-review gate")
	}
	judged := append(append([]Msg{}, shot...), gcall("c", "council", `{"artifacts":["shot.png"]}`), gresult("c", "2/2 responded: FAIL"))
	if gateAgent(judged...).teamBlock("write_file", write) != "" {
		t.Fatal("write after council saw the shot must pass")
	}
	crashedShot := append(append([]Msg{}, asked...), gcall("s2", "screenshot", `{}`), gresult("s2", `{"results":[{"problems":["exception: TypeError: x is null"]}]}`))
	if gateAgent(crashedShot...).teamBlock("write_file", write) != "" {
		t.Fatal("fixing a JS runtime crash reported by screenshot must not be blocked as self-review")
	}
	if gateAgent(asked...).teamBlock("view_image", json.RawMessage(`{"path":"C:\\Users\\x\\AppData\\Local\\Temp\\axon-shots\\123\\desktop.png"}`)) == "" {
		t.Fatal("peeking at captured axon-shots via view_image must be blocked in mentor mode")
	}
}

func TestRouteCouncilAutoAttachesPendingShot(t *testing.T) {
	tmp := t.TempDir()
	png := filepath.Join(tmp, "desktop.png")
	if err := os.WriteFile(png, []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}
	user := Msg{Role: "user", Content: "build ui"}
	ag := gateAgent(
		user,
		gcall("b", "brother", `{}`), gresult("b", "plan"),
		gcall("s", "screenshot", `{}`), gresult("s", "[screenshot saved to "+png+"]\n{\"problems\":[]}"),
	)
	out := ag.routeCouncil("council", json.RawMessage(`{"prompt":"check autopilot"}`))
	if !strings.Contains(string(out), filepath.Base(png)) {
		t.Fatalf("expected pending screenshot to be auto-attached, got %s", string(out))
	}
	var args map[string]any
	if err := json.Unmarshal(out, &args); err != nil {
		t.Fatal(err)
	}
	if !sentImage(args) {
		t.Fatalf("expected sentImage(args) to be true after auto-attach: %s", string(out))
	}
	// Hallucinated/missing image path should be replaced with the real pending screenshot.
	out2 := ag.routeCouncil("council", json.RawMessage(`{"prompt":"check","artifacts":["C:\\does-not-exist\\fake.png"]}`))
	if strings.Contains(string(out2), "fake.png") || !strings.Contains(string(out2), filepath.Base(png)) {
		t.Fatalf("expected missing image path to be replaced with real pending shot, got %s", string(out2))
	}
}
