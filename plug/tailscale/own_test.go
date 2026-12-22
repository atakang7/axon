package tailscale

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestOnlyDevicesOfTheSameUserAreOwn(t *testing.T) {
	status := `{"BackendState":"Running","Self":{"UserID":1},"Peer":{
		"lab":{"UserID":1,"TailscaleIPs":["100.64.0.2","fd7a:115c:a1e0::2"]},
		"colleague":{"UserID":2,"TailscaleIPs":["100.64.0.3"]},
		"server":{"UserID":1,"Tags":["tag:prod"],"TailscaleIPs":["100.64.0.4"]},
		"shared":{"UserID":1,"ShareeNode":true,"TailscaleIPs":["100.64.0.5"]}}}`
	n := Network{Discovery: Discovery{StatusJSON: func(context.Context) ([]byte, error) { return []byte(status), nil }}}
	own, err := n.Own(context.Background())
	if err != nil || len(own.Devices) != 1 || !reflect.DeepEqual(own.Devices[0].IPs, []string{"100.64.0.2", "fd7a:115c:a1e0::2"}) {
		t.Errorf("%+v %v", own, err)
	}
}

func TestItKnowsWhatTheUserDoesNext(t *testing.T) {
	for _, c := range []struct {
		status string
		err    error
		ready  bool
		next   string
		page   string
	}{
		{"", ErrMissing, false, "install Tailscale", "https://tailscale.com/download"},
		{"", errors.New("no answer"), false, "sign in", ""},
		{`{"BackendState":"NeedsLogin","AuthURL":"https://login/x"}`, nil, false, "sign in", "https://login/x"},
		{`{"BackendState":"Running","Self":{"UserID":1}}`, nil, true, "On the other one", ""},
	} {
		n := Network{Discovery: Discovery{StatusJSON: func(context.Context) ([]byte, error) { return []byte(c.status), c.err }}}
		own, err := n.Own(context.Background())
		if !errors.Is(err, c.err) || own.Ready != c.ready || own.Page != c.page || !strings.Contains(own.Next, c.next) {
			t.Errorf("%q: %+v %v", c.status, own, err)
		}
	}
}

func TestTheHTTPSNameIsKnownOnceItIsOn(t *testing.T) {
	for domains, want := range map[string]string{`null`: "", `["pc.tail1.ts.net"]`: "pc.tail1.ts.net"} {
		n := Network{Discovery: Discovery{StatusJSON: func(context.Context) ([]byte, error) {
			return []byte(`{"BackendState":"Running","Self":{"HostName":"pc"},"CertDomains":` + domains + `}`), nil
		}}}
		if own, err := n.Own(t.Context()); err != nil || own.Host != want || own.On == "" {
			t.Errorf("%s: %+v %v", domains, own, err)
		}
		if _, err := n.Secure(t.Context(), "1"); want == "" && err == nil {
			t.Error("served without a certificate")
		}
	}
}
