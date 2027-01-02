package netx

import (
	"errors"
	"io"
	"net/http"
	"strings"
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
