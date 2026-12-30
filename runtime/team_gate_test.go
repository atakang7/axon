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
