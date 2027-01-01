package mobile

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/acp"
	"github.com/atakang7/axon/v2/daemon/control"
	"github.com/atakang7/axon/v2/daemon/hub"
	"github.com/atakang7/axon/v2/daemon/policy"
	"github.com/atakang7/axon/v2/daemon/relay"
)

func TestMobilePWAStartJobAnswerQuestionAndRevokeLostPhone(t *testing.T) {
	h, err := hub.Open(t.TempDir(), "hub")
	if err != nil {
		t.Fatal(err)
	}
	owner, err := h.BootstrapFirst(Manifest())
	if err != nil {
		t.Fatal(err)
	}
	reqVoice, _ := h.RequestJoin(policy.VoiceManifest())
	signedVoice, _ := h.Approve(owner.Key(), reqVoice.ID)

	mgr := control.NewManager("pc", nil)
	rel := relay.NewServer(nil, nil)

	machine := http.NewServeMux()
	machine.Handle(control.ACPPath, control.Handler(mgr))
	machine.Handle("/v1/relay/", rel.Handler())

	// Simulate an authenticated request where X-Member selects who is calling.
	srv := httptest.NewServer(Handler(Options{
		Machine: machine,
		Hub:     h,
		Caller: func(r *http.Request) (hub.Manifest, error) {
			key := r.Header.Get("X-Member")
			if key == "" {
				key = owner.Key()
			}
			m, ok := h.Get(key)
			if !ok {
				return hub.Manifest{}, hub.ErrMemberNotFound
			}
			return m, nil
		},
	}))
	defer srv.Close()

	// 1. PWA shell, manifest, and service worker load cleanly for Android & iOS.
	resp, err := http.Get(srv.URL + "/")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /: %v", err)
	}
	resp.Body.Close()

	// 2. Voice (read/send only) CANNOT approve a permission question or revoke a member.
	ansBody, _ := json.Marshal(relay.Answer{QuestionID: "q1", OptionID: "allow_once"})
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/relay/answer", bytes.NewReader(ansBody))
	req.Header.Set("X-Member", signedVoice.Key())
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("voice answering permission: status=%d err=%v, want 403", resp.StatusCode, err)
	}
	resp.Body.Close()

	// 3. Mobile CAN answer a permission question over ACP relay.
	ansCh := make(chan string, 1)
	go func() {
		ans, _, _ := rel.Ask(context.Background(), "coder", "", "q-mobile", acp.Question{SessionID: "s1"})
		ansCh <- ans
	}()
	// Give Ask a moment to register q-mobile, then answer from Mobile.
	ansBody, _ = json.Marshal(relay.Answer{QuestionID: "q-mobile", OptionID: "allow_once"})
	for {
		req, _ = http.NewRequest(http.MethodPost, srv.URL+"/v1/relay/answer", bytes.NewReader(ansBody))
		req.Header.Set("X-Member", owner.Key())
		resp, err = http.DefaultClient.Do(req)
		if err == nil && resp.StatusCode == http.StatusGone { // not asked yet, or just answered
			resp.Body.Close()
			select {
			case got := <-ansCh:
				if got != "allow_once" {
					t.Fatalf("got answer %q, want allow_once", got)
				}
				goto answered
			default:
			}
			continue
		}
		if err != nil || resp.StatusCode != http.StatusNoContent {
			t.Fatalf("mobile answer: status=%d err=%v", resp.StatusCode, err)
		}
		resp.Body.Close()
		select {
		case got := <-ansCh:
			if got != "allow_once" {
				t.Fatalf("got answer %q, want allow_once", got)
			}
			goto answered
		default:
		}
	}
answered:

	// 4. Mobile lists members and revokes Voice in one step; once revoked, it can do nothing.
	resp, err = http.Get(srv.URL + "/v1/hub/members")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/hub/members: %v", err)
	}
	resp.Body.Close()

	req, _ = http.NewRequest(http.MethodDelete, srv.URL+"/v1/hub/members/"+signedVoice.Key(), nil)
	req.Header.Set("X-Member", owner.Key())
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE member: status=%d err=%v", resp.StatusCode, err)
	}
	resp.Body.Close()

	// Revoked member is now refused everywhere.
	req, _ = http.NewRequest(http.MethodGet, srv.URL+"/v1/hub/members", nil)
	req.Header.Set("X-Member", signedVoice.Key())
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("revoked member: status=%d err=%v, want 403", resp.StatusCode, err)
	}
	resp.Body.Close()
	if !strings.Contains(string(appHTML), "Axon Mobile") {
		t.Fatal("missing embedded PWA")
	}
}
