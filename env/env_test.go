package env

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const house = `{"BackendState":"Running",
 "Self":{"HostName":"lab","UserID":7,"TailscaleIPs":["100.64.0.1","fd7a:115c:a1e0::1"]},
 "Peer":{
  "a":{"HostName":"pc","OS":"windows","UserID":7,"TailscaleIPs":["100.64.0.2"],"Online":true},
  "b":{"HostName":"friend","UserID":8,"TailscaleIPs":["100.64.0.3"],"Online":true},
  "c":{"HostName":"shared-in","UserID":7,"ShareeNode":true,"TailscaleIPs":["100.64.0.4"],"Online":true},
  "d":{"HostName":"server","UserID":7,"Tags":["tag:x"],"TailscaleIPs":["100.64.0.5"],"Online":true}}}`

func netOf(status string) *Tailnet {
	return &Tailnet{StatusJSON: func(context.Context) ([]byte, error) {
		if status == "" {
			return nil, errors.New("tailscale is not running")
		}
		return []byte(status), nil
	}}
}

func TestOnlyTheOwnerGetsIn(t *testing.T) {
	call := func(net *Tailnet, from, host string, header ...string) int {
		d := &Daemon{Name: "lab", Dir: t.TempDir(), Net: net}
		r := httptest.NewRequest("GET", "http://"+host+"/status", nil)
		r.RemoteAddr = from
		for i := 0; i+1 < len(header); i += 2 {
			r.Header.Set(header[i], header[i+1])
		}
		w := httptest.NewRecorder()
		d.Handler().ServeHTTP(w, r)
		return w.Code
	}
	tagged := strings.Replace(house, `"HostName":"lab",`, `"HostName":"lab","Tags":["tag:x"],`, 1)
	stopped := strings.Replace(house, "Running", "Stopped", 1)
	for _, c := range []struct {
		name, status, from, host string
		header                   []string
		ok                       bool
	}{
		{"own device", house, "100.64.0.2:5", "100.64.0.1:19337", nil, true},
		{"own device, v4 in v6", house, "[::ffff:100.64.0.2]:5", "100.64.0.1", nil, true},
		{"this machine by its tailnet address", house, "[fd7a:115c:a1e0::1]:5", "x", nil, true},
		{"this machine", house, "127.0.0.1:5", "localhost:19337", nil, true},
		{"this machine without Tailscale", "", "[::1]:5", "[::1]:19337", nil, true},
		{"someone else on the tailnet", house, "100.64.0.3:5", "100.64.0.1", nil, false},
		{"a device shared in", house, "100.64.0.4:5", "100.64.0.1", nil, false},
		{"a tagged device", house, "100.64.0.5:5", "100.64.0.1", nil, false},
		{"unknown tailnet address", house, "100.64.0.99:5", "100.64.0.1", nil, false},
		{"home network", house, "192.168.1.9:5", "192.168.1.2", nil, false},
		{"Tailscale does not answer", "", "100.64.0.2:5", "100.64.0.1", nil, false},
		{"Tailscale answers nonsense", "{", "100.64.0.2:5", "100.64.0.1", nil, false},
		{"Tailscale is stopped", stopped, "100.64.0.2:5", "100.64.0.1", nil, false},
		{"tagged machine has no owner", tagged, "100.64.0.2:5", "100.64.0.1", nil, false},
		{"web page on this machine", house, "127.0.0.1:5", "localhost", []string{"Origin", "http://evil.example"}, false},
		{"web page on own device", house, "100.64.0.2:5", "100.64.0.1", []string{"Sec-Fetch-Site", "cross-site"}, false},
		{"rebound name", house, "127.0.0.1:5", "evil.example:19337", nil, false},
		{"proxy on this machine", house, "127.0.0.1:5", "localhost", []string{"X-Forwarded-For", "8.8.8.8"}, false},
	} {
		want := http.StatusForbidden
		if c.ok {
			want = http.StatusOK
		}
		if got := call(netOf(c.status), c.from, c.host, c.header...); got != want {
			t.Errorf("%s: got %d, want %d", c.name, got, want)
		}
	}
}

func TestMachinesAreOnlyTheOwners(t *testing.T) {
	ms, err := netOf(house).Machines(context.Background())
	if err != nil || len(ms) != 1 || ms[0].Name != "pc" || ms[0].Addr != "100.64.0.2" {
		t.Fatalf("got %v, %v", ms, err)
	}
}

func keep(t *testing.T, id string) (dir, folder string) {
	t.Helper()
	dir, folder = t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(folder, markFile), []byte(id+"\n"), 0o644)
	if err := saveShare(dir, Share{ID: id, Name: "axon", User: "axon-share", Password: "secret", Folder: folder}); err != nil {
		t.Fatal(err)
	}
	return dir, folder
}

func TestPasswordGoesOnlyToTheOwnersOtherDevices(t *testing.T) {
	dir, folder := keep(t, "id1")
	d := &Daemon{Dir: dir, Net: netOf(house)}
	ask := func(from string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "http://localhost/share", nil)
		r.RemoteAddr = from
		w := httptest.NewRecorder()
		d.Handler().ServeHTTP(w, r)
		return w
	}
	for _, from := range []string{"100.64.0.3:1", "127.0.0.1:1"} {
		if w := ask(from); w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "secret") {
			t.Errorf("%s got %d %s", from, w.Code, w.Body)
		}
	}
	w := ask("100.64.0.2:1")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "secret") || strings.Contains(w.Body.String(), folder) {
		t.Errorf("own device got %d %s", w.Code, w.Body)
	}
	if st, _ := os.Stat(sharePath(dir)); runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Errorf("password file is %v", st.Mode())
	}
}

// Two daemons talk over a real connection: the PC finds the LAB's folder,
// loses it, and gets it back.
func TestTheOtherMachineFindsTheFolder(t *testing.T) {
	ctx := context.Background()
	dir, folder := keep(t, "id1")
	os.Mkdir(filepath.Join(folder, "shop"), 0o755)

	// Both run on this machine, so the LAB sees the PC as itself; lift that
	// one check by asking through a handler that says where the call is from.
	lab := &Daemon{Name: "lab", Dir: dir, Net: netOf(house)}
	up := true
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !up {
			http.Error(w, "off", http.StatusBadGateway)
			return
		}
		r.RemoteAddr = "100.64.0.2:1"
		lab.Handler().ServeHTTP(w, r)
	})}
	go srv.Serve(ln)
	defer srv.Close()

	pcNet := netOf(`{"BackendState":"Running","Self":{"HostName":"pc","UserID":7,"TailscaleIPs":["100.64.0.2"]},
	 "Peer":{"l":{"HostName":"lab","UserID":7,"TailscaleIPs":["127.0.0.1"],"Online":true}}}`)
	mount := filepath.Join(t.TempDir(), "mount")
	var log []string
	pc := &Daemon{Name: "pc", Dir: t.TempDir(), Net: pcNet, port: ln.Addr().(*net.TCPAddr).Port, Log: func(s string) { log = append(log, s) }}
	pc.opener = func(_ context.Context, addr string, s Share) (string, error) {
		if addr != "127.0.0.1" || s.Password != "secret" {
			t.Errorf("opened with %q %+v", addr, s)
		}
		if _, err := os.Lstat(mount); err != nil {
			if err := os.Symlink(folder, mount); err != nil {
				t.Skip("no links here")
			}
		}
		return mount, nil
	}

	if _, err := pc.Project("shop"); err == nil {
		t.Fatal("a project was given before the folder was open")
	}
	if err := pc.Open(ctx); err != nil {
		t.Fatal(err)
	}
	if p, err := pc.Project("shop"); err != nil || p != filepath.Join(mount, "shop") {
		t.Fatalf("shop is at %q, %v", p, err)
	}

	// The LAB's daemon restarts: the folder still answers and stays.
	up = false
	if err := pc.Open(ctx); err != nil {
		t.Fatalf("lost a working folder: %v", err)
	}
	// The LAB goes off, folder and all: refuse, and say who is missing.
	os.Remove(mount)
	os.MkdirAll(filepath.Join(mount, "shop"), 0o755) // an empty folder in its place
	if _, err := pc.Project("shop"); err == nil {
		t.Fatal("worked in a folder that is not the shared one")
	}
	if err := pc.Open(ctx); err == nil || !strings.Contains(err.Error(), "lab keeps it") {
		t.Fatalf("got %v", err)
	}
	if st := pc.Status(); st.Folder != "" || st.Problem == "" {
		t.Fatalf("status %+v", st)
	}
	pc.Open(ctx) // the same problem again is not news
	// It comes back.
	up = true
	os.RemoveAll(mount)
	if err := pc.Open(ctx); err != nil {
		t.Fatal(err)
	}
	if len(log) != 3 {
		t.Errorf("log %q", log)
	}
}

func TestNobodyOffersOrTwoDo(t *testing.T) {
	d := &Daemon{Dir: t.TempDir(), Net: netOf(`{"BackendState":"Running","Self":{"UserID":7}}`)}
	if err := d.Open(context.Background()); !errors.Is(err, ErrNoShare) {
		t.Fatalf("got %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(Share{ID: "i", Name: "axon", User: "u", Password: "p"})
	}))
	defer srv.Close()
	d.port = srv.Listener.Addr().(*net.TCPAddr).Port
	d.Net = netOf(`{"BackendState":"Running","Self":{"UserID":7},"Peer":{
	 "a":{"HostName":"a","UserID":7,"TailscaleIPs":["127.0.0.1"],"Online":true},
	 "b":{"HostName":"b","UserID":7,"TailscaleIPs":["127.0.0.1"],"Online":true}}}`)
	if err := d.Open(context.Background()); err == nil || !strings.Contains(err.Error(), "only one") {
		t.Fatalf("got %v", err)
	}
}

func TestProjectNames(t *testing.T) {
	root := t.TempDir()
	os.Mkdir(filepath.Join(root, "my shop"), 0o755)
	os.WriteFile(filepath.Join(root, "file"), nil, 0o644)
	if p, err := projectIn(root, "my shop"); err != nil || p != filepath.Join(root, "my shop") {
		t.Errorf("%q %v", p, err)
	}
	for _, bad := range []string{"", ".", "..", "../x", "a/b", `a\b`, "C:", ".git", "file", "missing", "/etc"} {
		if p, err := projectIn(root, bad); err == nil {
			t.Errorf("%q gave %q", bad, p)
		}
	}
}

func TestShareAnswerIsPlainWords(t *testing.T) {
	good := Share{ID: "a1", Name: "axon", User: "axon-share", Password: "ff00"}
	if !good.valid() {
		t.Error("a good share was refused")
	}
	for _, bad := range []string{"", "a b", "x\ny", "a,uid=0", "-o", "../x", "a\"b"} {
		s := good
		s.Name = bad
		if s.valid() {
			t.Errorf("%q was accepted", bad)
		}
	}
}

type calls []string

func (c *calls) runner(do func(name string, args []string) error) runner {
	return func(_ context.Context, _, name string, args ...string) (string, error) {
		*c = append(*c, name+" "+strings.Join(args, " "))
		return "", do(name, args)
	}
}

func TestOpeningOnEachSystem(t *testing.T) {
	s := Share{ID: "id1", Name: "axon", User: "axon-share", Password: "secret"}
	for _, system := range []string{"linux", "darwin"} {
		home := t.TempDir()
		at := filepath.Join(home, "axon-share")
		var got calls
		creds := ""
		r := got.runner(func(name string, args []string) error {
			if name != "mount" && name != "mount_smbfs" || len(args) == 0 {
				return nil
			}
			if _, after, ok := strings.Cut(args[len(args)-1], "credentials="); ok {
				b, _ := os.ReadFile(strings.Split(after, ",")[0])
				creds = string(b)
			}
			return os.WriteFile(filepath.Join(at, markFile), []byte("id1"), 0o644)
		})
		c := connector{os: system, dir: t.TempDir(), home: home, run: r, root: r}
		if p, err := c.connect(context.Background(), "100.64.0.1", s); err != nil || p != at {
			t.Fatalf("%s: %q %v", system, p, err)
		}
		last := got[len(got)-1]
		if system == "linux" {
			if strings.Contains(last, "secret") || creds != "username=axon-share\npassword=secret\n" {
				t.Errorf("password handling: %q, %q", last, creds)
			}
			if !strings.Contains(last, "//100.64.0.1/axon "+at) || !strings.Contains(last, "actimeo=0") {
				t.Errorf("linux: %q", last)
			}
			if left, _ := os.ReadDir(c.dir); len(left) != 0 {
				t.Error("password file was left behind")
			}
		} else if last != "mount_smbfs -o nobrowse //axon-share:secret@100.64.0.1/axon "+at {
			t.Errorf("mac: %q", last)
		}
		// Open already: nothing runs again.
		n := len(got)
		if _, err := c.connect(context.Background(), "100.64.0.1", s); err != nil || len(got) != n {
			t.Errorf("%s: connected twice", system)
		}
	}
}

func TestOwnFilesAreNotCovered(t *testing.T) {
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, "axon-share", "mine"), 0o755)
	var got calls
	r := got.runner(func(string, []string) error { return nil })
	c := connector{os: "linux", dir: t.TempDir(), home: home, run: r, root: r}
	if _, err := c.connect(context.Background(), "100.64.0.1", Share{ID: "x", Name: "axon"}); err == nil || !strings.Contains(err.Error(), "files of its own") {
		t.Fatalf("got %v after %q", err, got)
	}
}

func TestPlaceStaysInTheSharedFolder(t *testing.T) {
	dir, folder := keep(t, "one")
	if err := os.MkdirAll(filepath.Join(folder, "shop", "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	d := &Daemon{Dir: dir, Net: netOf(house)}
	if err := d.Open(context.Background()); err != nil {
		t.Fatal(err)
	}
	if p, err := d.Place("one", "shop/web"); err != nil || p != filepath.Join(folder, "shop", "web") {
		t.Fatal(p, err)
	}
	for _, bad := range [][2]string{{"two", "shop"}, {"one", "../x"}, {"one", "/etc"}, {"one", "none"}, {"one", ""}} {
		if p, err := d.Place(bad[0], bad[1]); err == nil {
			t.Errorf("%v gave %s", bad, p)
		}
	}
}
