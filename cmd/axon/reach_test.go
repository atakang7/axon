package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/internal/desk"
	"github.com/atakang7/axon/v2/internal/together"
	"github.com/atakang7/axon/v2/internal/voice"
)

type speaker struct {
	desk.AudioController
	keys []string
}

func (s *speaker) MediaKey(k string) error           { s.keys = append(s.keys, k); return nil }
func (s *speaker) Status() (desk.AudioStatus, error) { return desk.AudioStatus{}, nil }

// "Pause the music" from the phone, or from another computer, is about the
// computer the user is at, was at last, or names.
func TestAWishReachesTheComputerItIsAbout(t *testing.T) {
	ctx := context.Background()
	picture := filepath.Join(t.TempDir(), "cat.png")
	if err := os.WriteFile(picture, []byte("meow"), 0o600); err != nil {
		t.Fatal(err)
	}
	stranger := false
	labSound, pcSound := &speaker{}, &speaker{}
	tools := func(a *speaker) func() *desk.Toolset {
		return func() *desk.Toolset { return &desk.Toolset{Audio: a} }
	}
	lab := httptest.NewServer(reach{"lab", nil, tools(labSound)})
	defer lab.Close()
	old := httptest.NewServer(http.NotFoundHandler())
	defer old.Close()
	pc := reach{"pc", &together.Group{Others: func(context.Context) []together.Machine {
		return []together.Machine{{Name: "lab", BaseURL: lab.URL}, {Name: "old", BaseURL: old.URL}}
	}, Allow: func(*http.Request) bool { return !stranger }}, tools(pcSound)}
	service := httptest.NewServer(pc)
	defer service.Close()
	t.Setenv("AXON_ENV_LISTEN", strings.TrimPrefix(service.URL, "http://"))

	for name, x := range map[string]struct {
		do         func(context.Context, wanted) (did, error)
		left, args string
		lab, pc    int
		says       string
	}{
		"left at the lab":                 {do: pc.do, left: "lab", args: `{"action":"stop"}`, lab: 1, says: "at lab"},
		"left at this one":                {do: pc.do, args: `{"action":"stop"}`, pc: 1},
		"another one is named":            {do: pc.do, left: "lab", args: `{"action":"stop","machine":"PC"}`, pc: 1},
		"by voice, through its service":   {args: `{"action":"stop","machine":"lab"}`, lab: 1, says: "at lab"},
		"by voice, naming its own":        {args: `{"action":"stop","machine":"pc"}`, pc: 1},
		"off: nothing is done instead":    {args: `{"action":"stop","machine":"attic"}`, says: "attic is off"},
		"too old: nothing is done either": {do: pc.do, left: "old", args: `{"action":"stop"}`, says: "too old"},
	} {
		t.Run(name, func(t *testing.T) {
			labSound.keys, pcSound.keys = nil, nil
			j := &voiceHub{reach: x.do}
			j.see(voice.Front{Machine: x.left})
			j.deskTools = &desk.Toolset{Audio: pcSound, Reach: j.reachFrom}
			res, receipt := j.deskTools.Execute(ctx, "pc_audio", x.args)
			if len(labSound.keys) != x.lab || len(pcSound.keys) != x.pc || !strings.Contains(receipt, x.says) {
				t.Errorf("lab %v, pc %v: %s, %s", labSound.keys, pcSound.keys, res, receipt)
			}
		})
	}

	t.Run("a file from there", func(t *testing.T) {
		var name, data string
		j := &voiceHub{reach: pc.do}
		j.see(voice.Front{Machine: "lab"})
		j.deskTools = &desk.Toolset{Reach: j.reachFrom, Send: func(_ context.Context, p string) error {
			b, err := os.ReadFile(p)
			name, data = filepath.Base(p), string(b)
			return err
		}}
		if res, _ := j.deskTools.Execute(ctx, "send_to_phone", `{"path":"`+filepath.ToSlash(picture)+`"}`); name != "cat.png" || data != "meow" || strings.Contains(res, "error") {
			t.Errorf("got %q %q: %s", name, data, res)
		}
	})

	t.Run("a stranger", func(t *testing.T) {
		pcSound.keys, stranger = nil, true
		r := httptest.NewRequest("POST", reachPath, strings.NewReader(`{"tool":"pc_audio","args":"{\"action\":\"stop\"}"}`))
		r.RemoteAddr = "100.64.0.9:1"
		w := httptest.NewRecorder()
		pc.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden || len(pcSound.keys) != 0 {
			t.Errorf("got %d, %v", w.Code, pcSound.keys)
		}
	})
}
