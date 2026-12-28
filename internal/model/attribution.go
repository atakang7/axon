package model

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/atakang7/axon/v2/plug/openrouter"
)

// AppName labels every LLM call so OpenRouter's dashboard shows which app made it.
// Order: AXON_APP env, the Kubernetes namespace, the executable name.
func AppName() string {
	if v := strings.TrimSpace(os.Getenv("AXON_APP")); v != "" {
		return v
	}
	if b, err := os.ReadFile("/var/run/secrets/kubernetes.io/serviceaccount/namespace"); err == nil && len(b) > 0 {
		return strings.TrimSpace(string(b))
	}
	if exe, err := os.Executable(); err == nil {
		// axon.exe, axon.exe.new.26220 (mid-update) and axon.old are all "axon".
		name, _, _ := strings.Cut(filepath.Base(exe), ".")
		return name
	}
	return "axon"
}

// DefaultReferer is the public project URL sent as HTTP-Referer when
// AXON_REFERER is not set.
const DefaultReferer = openrouter.DefaultReferer

// SetAttribution adds OpenRouter's app-attribution headers (HTTP-Referer + X-Title).
func SetAttribution(h http.Header) {
	openrouter.SetAttribution(h, AppName(), strings.TrimSpace(os.Getenv("AXON_REFERER")))
}
