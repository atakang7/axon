package mobile

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/acp/home"
)

// The phone's key opens what Mobile shows and nothing else, and never travels
// on to the daemon.
func TestThePhoneReachesOnlyWhatMobileShows(t *testing.T) {
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get(home.MachineHeader) != "" {
			http.Error(w, "the phone's own headers came along", http.StatusTeapot)
			return
		}
		_, _ = io.WriteString(w, "daemon "+r.Method+" "+r.URL.Path)
	}))
	defer daemon.Close()
	srv := httptest.NewServer(Handler(&home.Home{URL: daemon.URL, HTTP: daemon.Client()}, "", "right"))
	defer srv.Close()

	call := func(method, path, token string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(method, srv.URL+path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set(home.MachineHeader, "other")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}
	for _, c := range [][2]string{
		{"POST", home.ACPPath}, {"GET", home.QuestionsPath}, {"POST", home.AnswerPath}, {"GET", home.EventsPath},
		{"POST", home.RulesPath}, {"GET", home.MembersPath}, {"DELETE", home.MembersPath + "/app:voice"},
	} {
		if code, body := call(c[0], c[1], "right"); code != 200 || body != "daemon "+c[0]+" "+c[1] {
			t.Errorf("%s %s: %d %s", c[0], c[1], code, body)
		}
		for _, wrong := range []string{"", "wrong"} {
			if code, _ := call(c[0], c[1], wrong); code != http.StatusForbidden {
				t.Errorf("%s %s with key %q: %d", c[0], c[1], wrong, code)
			}
		}
	}
	for _, path := range []string{"/exec", "/put", "/clickhouse/", "/v1/relay/send", home.LinePath} {
		if code, body := call("POST", path, "right"); code == 200 || strings.HasPrefix(body, "daemon") {
			t.Errorf("the phone reached %s", path)
		}
	}
	if code, page := call("GET", "/", ""); code != 200 || !strings.Contains(page, "Axon Mobile") {
		t.Errorf("the page: %d", code)
	}
}
