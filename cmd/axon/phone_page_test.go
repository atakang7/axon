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
	own.TurnOn, own.On = "turn it on", "http://on"
	if w := get("127.0.0.1", "/phone/state"); !strings.Contains(w.Body.String(), "turn it on") || !strings.Contains(w.Body.String(), "http://on") {
		t.Errorf("nothing about being told with the page closed: %s", w.Body)
	}
	asked := 0
	p.secure = func(_ context.Context, port string) (string, error) {
		if asked++; port != "19336" {
			t.Errorf("port %s", port)
		}
		return "https://pc.net:1", nil
	}
	own.Host = "pc.net"
	for range 2 {
		if s := state(); s.Link != "https://pc.net:1/phone" || asked != 1 {
			t.Errorf("with https: %+v, asked %d times", s, asked)
		}
	}
	if w := get("127.0.0.1", "/phone"); w.Code != 200 || !strings.Contains(w.Body.String(), "/phone/state") {
		t.Errorf("the computer's page: %d", w.Code)
	}
	if w := get("100.64.0.7", "/phone"); w.Header().Get("Location") != "/board" {
		t.Errorf("the phone was sent to %q", w.Header().Get("Location"))
	}
	r := httptest.NewRequest("GET", "https://pc.net:1/phone", nil)
	r.RemoteAddr = "127.0.0.1:5000"
	r.Header.Set("X-Forwarded-For", "100.64.0.7")
	w := httptest.NewRecorder()
	if p.ServeHTTP(w, r); w.Header().Get("Location") != "/board" {
		t.Errorf("over https the phone was taken for the computer")
	}
	if s := state(); s.Arrived != 2 {
		t.Errorf("nobody noticed the phone: %+v", s)
	}
}

func TestTheMachineThatCallsSaysWhereItIs(t *testing.T) {
	ready := node.Own{Ready: true, IPs: []string{"100.64.0.7"}}
	for _, c := range []struct {
		own    node.Own
		err    error
		listen string
		want   string
	}{
		{ready, nil, "0.0.0.0:19336", "http://100.64.0.7:19336"},
		{ready, nil, ":19336", "http://100.64.0.7:19336"},
		{node.Own{Ready: true}, nil, ":19336", ""},
		{node.Own{IPs: ready.IPs}, nil, ":19336", ""},
		{ready, errors.New("missing"), ":19336", ""},
	} {
		if got := addressOnNetwork(t.Context(), func(context.Context) (node.Own, error) { return c.own, c.err }, c.listen); got != c.want {
			t.Errorf("%+v %s: %q", c.own, c.listen, got)
		}
	}
}
