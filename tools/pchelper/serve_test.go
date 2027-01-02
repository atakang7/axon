package pchelper

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type stillAudio struct{ AudioController }

func (stillAudio) Status() (AudioStatus, error) { return AudioStatus{VolumePercent: 30}, nil }

func TestItServesOverMCP(t *testing.T) {
	asked := make(chan struct{})
	h := &Helper{Audio: stillAudio{}, Browser: &BrowserBridge{HubURL: "http://chrome.local", HTTP: &http.Client{
		// A Chrome that never answers, until the call is given up.
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			close(asked)
			<-r.Context().Done()
			return nil, r.Context().Err()
		}),
	}}}
	inR, in := io.Pipe()
	out, outW := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- serve(context.Background(), inR, outW, h) }()
	lines := bufio.NewScanner(out)
	send := func(line string) {
		if _, err := io.WriteString(in, line+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	answer := func() string {
		if !lines.Scan() {
			t.Fatal("no answer")
		}
		return lines.Text()
	}
	has := func(line string, want ...string) {
		if !json.Valid([]byte(line)) {
			t.Fatalf("not JSON: %s", line)
		}
		for _, w := range want {
			if !strings.Contains(line, w) {
				t.Fatalf("no %s in %s", w, line)
			}
		}
	}

	send(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	has(answer(), "pc_audio", "pc_apps", "browser_act", "inspect_visual", "pc_check", "readOnlyHint")
	send(`{"jsonrpc":"2.0","id":2,"method":"_axon/plan","params":{"name":"pc_audio","arguments":{"action":"status"}}}`)
	has(answer(), `"looks":true`, "look at status")
	send(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"browser_act","arguments":{"action":"list_tabs"}}}`)
	<-asked
	send(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"pc_audio","arguments":{"action":"status"}}}`)
	has(answer(), `"id":4`, `volume_percent\":30`, `"receipt":"pc_audio(status)`)
	send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":3}}`)
	has(answer(), `"id":3`, "context canceled")

	_ = in.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
