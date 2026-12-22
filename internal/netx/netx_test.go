package netx

import (
	"errors"
	"io"
	"net"
	"net/http"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestNewClientInjectsTransport(t *testing.T) {
	called := false
	c := NewClient(Options{
		Timeout: 5 * time.Second,
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			called = true
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader("ok")),
				Header:     make(http.Header),
			}, nil
		}),
	})
	if c.Timeout != 5*time.Second {
		t.Fatalf("Timeout = %v, want 5s", c.Timeout)
	}
	resp, err := c.Get("https://example.invalid/ping")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	resp.Body.Close()
	if !called {
		t.Fatal("custom transport was not called")
	}
}

func TestOfflineBlocksExternalRequests(t *testing.T) {
	c := NewClient(Options{
		Offline:       true,
		AllowLoopback: true,
	})
	_, err := c.Get("https://openrouter.ai/api/v1/models")
	if !errors.Is(err, ErrOffline) {
		t.Fatalf("err = %v, want ErrOffline", err)
	}
}

func TestOfflineAllowLoopback(t *testing.T) {
	okTransport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader("ok")),
			Header:     make(http.Header),
		}, nil
	})

	// Blocked when AllowLoopback is false.
	strict := NewClient(Options{Offline: true, AllowLoopback: false, Transport: okTransport})
	if _, err := strict.Get("http://127.0.0.1:19336/status"); !errors.Is(err, ErrOffline) {
		t.Fatalf("strict offline loopback err = %v, want ErrOffline", err)
	}

	// Allowed when AllowLoopback is true.
	local := NewClient(Options{Offline: true, AllowLoopback: true, Transport: okTransport})
	resp, err := local.Get("http://127.0.0.1:19336/status")
	if err != nil {
		t.Fatalf("allowLoopback Get: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
}

func TestIsLoopbackHost(t *testing.T) {
	cases := []struct {
		host string
		want bool
	}{
		{"localhost", true},
		{"LOCALHOST", true},
		{"127.0.0.1", true},
		{"::1", true},
		{"100.64.0.1", false},
		{"openrouter.ai", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := IsLoopbackHost(tc.host); got != tc.want {
			t.Errorf("IsLoopbackHost(%q) = %v, want %v", tc.host, got, tc.want)
		}
	}
}

// A program that is starting again is waited for, and what it is asked is done once.
func TestOneThatComesRightBackIsWaitedFor(t *testing.T) {
	was := backWithin
	backWithin = 2 * time.Second
	defer func() { backWithin = was }()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	ask := func() (time.Duration, error) {
		begin := time.Now()
		res, err := NewClient(Options{Transport: Machines}).Post("http://"+addr, "text/plain", strings.NewReader("do it"))
		if err == nil {
			res.Body.Close()
		}
		return time.Since(begin), err
	}
	if _, err := ask(); err == nil {
		t.Fatal("nobody is there")
	}
	ComesBack(addr)
	var asked atomic.Int32
	srv := &http.Server{Handler: http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked.Add(1) })}
	go func() {
		time.Sleep(300 * time.Millisecond)
		if ln, err := net.Listen("tcp", addr); err == nil {
			_ = srv.Serve(ln)
		}
	}()
	if _, err := ask(); err != nil || asked.Load() != 1 {
		t.Fatal(err, asked.Load())
	}
	Machines.(*http.Transport).CloseIdleConnections()
	srv.Close()
	if _, err := ask(); err == nil {
		t.Fatal("it is gone")
	}
	// It stays away: that is known now, and nobody waits again.
	time.Sleep(200 * time.Millisecond)
	if took, err := ask(); err == nil || took > time.Second && runtime.GOOS != "windows" {
		t.Fatal(took, err)
	}
}
