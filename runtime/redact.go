package axon

import (
	"cmp"
	"math"
	"os"
	"regexp"
	"slices"
	"strings"
)

// scrubber takes secrets out of text that will be kept: the values it was told,
// and what has the shape of a key.
type scrubber struct{ known *strings.Replacer }

const scrubbed = "[secret]"

// shortestSecret is what a known value needs to be taken out wherever it
// appears; shorter ones are also ordinary words.
const shortestSecret = 8

func newScrubber(values []string) *scrubber {
	// The longest first, so a secret inside another doesn't leave its rest.
	slices.SortFunc(values, func(a, b string) int { return cmp.Or(cmp.Compare(len(b), len(a)), cmp.Compare(a, b)) })
	var pairs []string
	for _, v := range slices.Compact(values) {
		if len(v) >= shortestSecret {
			pairs = append(pairs, v, scrubbed)
		}
	}
	return &scrubber{known: strings.NewReplacer(pairs...)}
}

// Redactor takes secrets out of text a program writes about itself: those in the
// credentials file and the environment, and what has the shape of a key.
func Redactor() func(string) string {
	env := os.Environ()
	file, _ := readEnvFile(EnvPath()) // without one there is nothing to hide
	for name, value := range file {
		env = append(env, name+"="+value)
	}
	return newScrubber(namedSecrets(env)).text
}

// secretValues are the secrets this process holds.
func secretValues(s Settings, servers []MCPServer) []string {
	var values []string
	for _, p := range s.Providers {
		values = append(values, p.APIKey)
	}
	env := os.Environ()
	for _, srv := range servers {
		env = append(env, srv.Env...)
	}
	return append(values, namedSecrets(env)...)
}

// namedSecrets are the values of the NAME=value pairs whose name says secret.
func namedSecrets(env []string) []string {
	var values []string
	for _, kv := range env {
		if name, value, _ := strings.Cut(kv, "="); secretName.MatchString(name) {
			values = append(values, value)
		}
	}
	return values
}

var (
	secretName = regexp.MustCompile(`(?i)(key|token|secret|passw(or)?d|credential)s?$|(?i)(api_?key|access_?token)`)

	secretShapes = regexp.MustCompile(strings.Join([]string{
		`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?(?:-----END [A-Z ]*PRIVATE KEY-----|$)`,
		`\bsk-[A-Za-z0-9_-]{16,}`,
		`\bgh[pousr]_[A-Za-z0-9]{20,}`,
		`\bgithub_pat_[A-Za-z0-9_]{20,}`,
		`\b(?:AKIA|ASIA)[A-Z0-9]{16}\b`,
		`\bAIza[A-Za-z0-9_-]{30,}`,
		`\bxox[a-z]-[A-Za-z0-9-]{10,}`,
		`\btskey-[A-Za-z0-9-]{10,}`,
		`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`,
	}, "|"))

	bearer  = regexp.MustCompile(`(?i)\b(bearer|basic)(\s+)([A-Za-z0-9+/_.=-]{16,})`)
	userURL = regexp.MustCompile(`(://[^\s/:@"']+:)([^\s/@"']+)@`)

	// NAME=value, name: value, "name": "value", also inside escaped JSON.
	assigned = regexp.MustCompile(`(?i)([a-z0-9_.-]*(?:key|token|secret|passw(?:or)?d|credentials?)\\*["']?\s*[:=]\s*\\*["']?)([^\s"'\\,;]{8,})`)
)

func (s *scrubber) text(t string) string {
	t = s.known.Replace(t)
	t = secretShapes.ReplaceAllString(t, scrubbed)
	t = bearer.ReplaceAllString(t, "${1}${2}"+scrubbed)
	t = userURL.ReplaceAllString(t, "${1}"+scrubbed+"@")
	return assigned.ReplaceAllStringFunc(t, func(m string) string {
		p := assigned.FindStringSubmatch(m)
		if !looksRandom(p[2]) {
			return m
		}
		return p[1] + scrubbed
	})
}

// looksRandom tells a secret's value from the code that handles one:
// `token := parseToken(x)` must stay readable.
func looksRandom(v string) bool {
	if strings.ContainsAny(v, "(){}[]<>$") || !strings.ContainsAny(v, "0123456789") {
		return false
	}
	seen := map[rune]float64{}
	letters := false
	for _, r := range v {
		seen[r]++
		letters = letters || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'
	}
	bits := 0.0
	for _, n := range seen {
		p := n / float64(len(v))
		bits -= p * math.Log2(p)
	}
	return letters && bits >= 2.9
}

// value scrubs every text in v, which is made of what JSON is made of.
func (s *scrubber) value(v any) any {
	switch v := v.(type) {
	case string:
		return s.text(v)
	case []string:
		out := make([]string, len(v))
		for i := range v {
			out[i] = s.text(v[i])
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i := range v {
			out[i] = s.value(v[i])
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(v))
		for k := range v {
			out[k] = s.value(v[k])
		}
		return out
	}
	return v
}
