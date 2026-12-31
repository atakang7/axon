package tailscale

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"time"
)

// Tailscale's range is shared address space any network may use, so an address
// in it proves nothing by itself: only this machine's own Tailscale knows which
// of them are peers.

const (
	knownFor   = 5 * time.Minute  // how long a peer Tailscale confirmed is not asked about again
	unknownFor = 10 * time.Second // and one it did not know
	whoIsWait  = 5 * time.Second
)

type answer struct {
	subject string
	err     error
	until   time.Time
}

// lookup remembers answers: asking costs a process each time.
type lookup struct {
	ask func(ctx context.Context, ip string) ([]byte, error)

	mu    sync.Mutex
	known map[string]answer
}

var local = lookup{ask: askCLI}

// WhoIs asks this machine's Tailscale who is at remoteAddr (host:port). It
// fails when the address is not a peer or Tailscale cannot be asked.
func WhoIs(ctx context.Context, remoteAddr string) (string, error) {
	return local.whoIs(ctx, remoteAddr)
}

// IsPeer reports whether addr (host:port) is a peer this machine's Tailscale
// vouches for.
func IsPeer(ctx context.Context, addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil || !IsTailnetIP(net.ParseIP(host)) {
		return false
	}
	_, err = WhoIs(ctx, addr)
	return err == nil
}

func (l *lookup) whoIs(ctx context.Context, remoteAddr string) (string, error) {
	ip, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return "", err
	}
	l.mu.Lock()
	got, ok := l.known[ip]
	l.mu.Unlock()
	if ok && time.Now().Before(got.until) {
		return got.subject, got.err
	}

	wait, cancel := context.WithTimeout(ctx, whoIsWait)
	defer cancel()
	raw, err := l.ask(wait, ip)
	if ctx.Err() != nil {
		return "", ctx.Err() // the caller left; that says nothing about the peer
	}
	got = answer{until: time.Now().Add(knownFor)}
	if err == nil {
		got.subject, err = subject(raw)
	}
	if err != nil {
		got = answer{err: fmt.Errorf("tailscale whois %s: %w", ip, err), until: time.Now().Add(unknownFor)}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for k, a := range l.known {
		if time.Now().After(a.until) {
			delete(l.known, k)
		}
	}
	if l.known == nil {
		l.known = map[string]answer{}
	}
	l.known[ip] = got
	return got.subject, got.err
}

func subject(raw []byte) (string, error) {
	var who struct {
		Node        struct{ Name string }
		UserProfile struct{ LoginName string }
	}
	if err := json.Unmarshal(raw, &who); err != nil {
		return "", err
	}
	if who.UserProfile.LoginName != "" {
		return who.UserProfile.LoginName, nil
	}
	if who.Node.Name != "" {
		return who.Node.Name, nil
	}
	return "", errors.New("no such peer")
}

func askCLI(ctx context.Context, ip string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, cli(), "whois", "--json", ip)
	hideWindow(cmd)
	return cmd.Output()
}

// cli finds the tailscale command. A login service often runs with a bare
// PATH, and the Mac app never puts its command there.
func cli() string {
	if p, err := exec.LookPath("tailscale"); err == nil {
		return p
	}
	var usual []string
	switch runtime.GOOS {
	case "windows":
		usual = []string{os.Getenv("ProgramFiles") + `\Tailscale\tailscale.exe`}
	case "darwin":
		usual = []string{"/Applications/Tailscale.app/Contents/MacOS/Tailscale", "/usr/local/bin/tailscale", "/opt/homebrew/bin/tailscale"}
	default:
		usual = []string{"/usr/bin/tailscale", "/usr/local/bin/tailscale", "/usr/sbin/tailscale"}
	}
	for _, p := range usual {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return "tailscale"
}
