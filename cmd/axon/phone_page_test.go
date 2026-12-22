package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/internal/node"
)

func TestAPhoneComesInThroughTheCode(t *testing.T) {
	var own node.Own
	var ownErr error
	p := &phonePage{own: func(context.Context) (node.Own, error) { return own, ownErr }}
	get := func(from, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "http://127.0.0.1:19336"+path, nil)
		r.RemoteAddr = from + ":5000"
		w := httptest.NewRecorder()
		p.ServeHTTP(w, r)
		return w
	}
	state := func() (s struct {
		Line, Page, Link, Code string
		Arrived                int
	}) {
		if err := json.Unmarshal(get("127.0.0.1", "/phone/state").Body.Bytes(), &s); err != nil {
			t.Fatal(err)
		}
		return s
	}

	own, ownErr = node.Own{Next: "sign in", Page: "http://in"}, errors.New("missing")
	if s := state(); s.Line != "sign in" || s.Page != "http://in" || s.Code != "" {
		t.Errorf("before the network: %+v", s)
	}
	own, ownErr = node.Own{Ready: true, Name: "Net", Get: "http://get", IPs: []string{"100.64.0.1"}, Devices: []node.Device{{Name: "laptop"}}}, nil
	if s := state(); s.Link != "http://get" || !strings.Contains(s.Line, "same account") || !strings.HasPrefix(s.Code, "<svg") {
		t.Errorf("before the phone: %+v", s)
	}
	own.Devices = append(own.Devices, node.Device{Name: "phone", Phone: true})
	if s := state(); s.Link != "http://100.64.0.1:19336/phone" || s.Code == "" || s.Arrived != 0 {
		t.Errorf("ready for the phone: %+v", s)
	}
	if w := get("127.0.0.1", "/phone"); w.Code != 200 || !strings.Contains(w.Body.String(), "/phone/state") {
		t.Errorf("the computer's page: %d", w.Code)
	}
	if w := get("100.64.0.7", "/phone"); w.Header().Get("Location") != "/board" {
		t.Errorf("the phone was sent to %q", w.Header().Get("Location"))
	}
	if s := state(); s.Arrived != 1 {
		t.Errorf("nobody noticed the phone: %+v", s)
	}
}
