//go:build !windows

package sandbox

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// A tricked agent with the internet on still cannot knock on anything at home.
func TestTheInternetDoorDoesNotLeadHome(t *testing.T) {
	home := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("HOME-SERVER"))
	}))
	defer home.Close()
	room, err := Open(Config{Internet: true, Folders: []FolderGrant{{Path: t.TempDir(), Write: true}}})
	if err != nil {
		t.Fatal(err)
	}
	defer room.Close()
	run := func(command string) string {
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "/bin/sh", "-c", command)
		if err := room.Enclose(cmd); err != nil {
			t.Fatal(err)
		}
		out, _ := cmd.CombinedOutput()
		return string(out)
	}
	if out := run("echo alive; exit 3"); !strings.Contains(out, "alive") {
		t.Fatalf("the room does not work: %q", out)
	}
	_, port, _ := net.SplitHostPort(home.Listener.Addr().String())
	for _, attempt := range []string{
		"curl -s --max-time 5 " + home.URL,                              // the proxy is not asked for localhost
		"curl -s --max-time 5 --noproxy '' " + home.URL,                 // it is
		"curl -s --max-time 5 --noproxy '' -p http://127.0.0.1:" + port, // through a tunnel
		"curl -s --max-time 5 --noproxy '' http://localtest.me:" + port, // a public name that points home
		"curl -s --max-time 5 --noproxy '*' http://[::ffff:127.0.0.1]:" + port,
	} {
		if out := run(attempt); strings.Contains(out, "HOME-SERVER") {
			t.Errorf("%s reached it: %q", attempt, out)
		}
	}
	if out := run("curl -s --max-time 5 --noproxy '' " + home.URL); !strings.Contains(out, "only the internet") {
		t.Errorf("the refusal does not say why: %q", out)
	}
	for _, addr := range []string{"127.0.0.1:1", "[::1]:1", "10.1.2.3:1", "192.168.1.1:1", "100.100.1.1:1", "169.254.169.254:80", "[fd00:ec2::254]:80", "0.0.0.0:1", "[::ffff:10.0.0.1]:1", "224.0.0.1:1"} {
		if onInternet("tcp", addr, nil) == nil {
			t.Errorf("%s counts as the internet", addr)
		}
	}
	if err := onInternet("tcp", "1.1.1.1:443", nil); err != nil {
		t.Error(err)
	}
	if _, err := net.DialTimeout("tcp", "1.1.1.1:443", 2*time.Second); err != nil {
		t.Skip("no internet here")
	}
	if out := run("curl -sI --max-time 10 https://example.com"); !strings.Contains(out, "200") {
		t.Errorf("the internet is not open: %q", out)
	}
}
