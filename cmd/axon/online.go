package main

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"time"

	axon "github.com/atakang7/axon/v2"
	"github.com/atakang7/axon/v2/internal/config"
	"github.com/atakang7/axon/v2/internal/netx"
)

// isOnline reports whether this computer reaches the outside: the place its
// models are at, or the one its updates come from. Axon's own worker with a
// model in the house needs neither.
func isOnline(ctx context.Context, runner string) bool {
	places := []string{releaseAPIURL()}
	if at := modelURL(); at != "" {
		if inTheHouse(at) {
			if runner == "" || runner == "axon" {
				return true
			}
		} else {
			places = append(places, at)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	got := make(chan bool, len(places))
	for _, at := range places {
		go func() { got <- answers(ctx, at) }()
	}
	for range places {
		if <-got {
			return true
		}
	}
	return false
}

func modelURL() string {
	cfg, err := config.Load("")
	if err != nil {
		return ""
	}
	settings, err := axon.Load()
	if err != nil {
		return ""
	}
	name := cfg.Provider
	if p := loadModelPrefs(); p.Model != "" && p.Provider != "" {
		name = p.Provider
	}
	return settings.Providers[name].BaseURL
}

func inTheHouse(at string) bool {
	u, err := url.Parse(at)
	if err != nil {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	return netx.IsLoopbackHost(u.Hostname()) || ip != nil && ip.IsPrivate()
}

// answers connects, through the proxy if there is one, and sends nothing.
func answers(ctx context.Context, at string) bool {
	req, err := http.NewRequest(http.MethodGet, at, nil)
	if err != nil {
		return false
	}
	u := req.URL
	if p, err := http.ProxyFromEnvironment(req); err == nil && p != nil {
		u = p
	}
	port := u.Port()
	if port == "" {
		port = "443"
		if u.Scheme == "http" {
			port = "80"
		}
	}
	c, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(u.Hostname(), port))
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}
