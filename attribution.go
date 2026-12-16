package axon

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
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

// setAttribution adds OpenRouter's app-attribution headers (HTTP-Referer + X-Title).
func setAttribution(h http.Header) {
	app := AppName()
	h.Set("HTTP-Referer", "https://lab.atakangul.com/"+app)
	h.Set("X-Title", "axon:"+app)
}
