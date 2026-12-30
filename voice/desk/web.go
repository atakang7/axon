package desk

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// SearchHit is one web search result returned by WebLookup.Search.
type SearchHit struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet,omitempty"`
}

// WebLookup provides zero-API-key fast web search and readable page extraction
// so Voice answers technical/world questions directly in ~2s instead of spawning
// a heavy coding agent.
type WebLookup struct {
	HTTP         *http.Client
	SearchOrigin string // defaults to https://html.duckduckgo.com/html/
}

func NewWebLookup() *WebLookup {
	return &WebLookup{
		HTTP:         &http.Client{Timeout: 10 * time.Second},
		SearchOrigin: "https://html.duckduckgo.com/html/",
	}
}

var (
	ddgResultLinkRe = regexp.MustCompile(`(?is)<a[^>]*class="[^"]*result__a[^"]*"[^>]*href="([^"]+)"[^>]*>(.*?)</a>`)
	ddgSnippetRe    = regexp.MustCompile(`(?is)<a[^>]*class="[^"]*result__snippet[^"]*"[^>]*>(.*?)</a>|<div[^>]*class="[^"]*result__snippet[^"]*"[^>]*>(.*?)</div>`)
	commentRe       = regexp.MustCompile(`(?s)<!--.*?-->`)
	blockTagRe      = regexp.MustCompile(`(?i)</?(p|div|br|li|tr|h[1-6]|section|article|header|footer|pre|blockquote)[^>]*>`)
	anyTagRe        = regexp.MustCompile(`(?s)<[^>]+>`)
	multiSpaceRe    = regexp.MustCompile(`[ \t\f\r]+`)
	multiNLRe       = regexp.MustCompile(`\n{3,}`)
)

// unreadRe matches the parts of a page that are not for reading, each up to its
// own closing tag.
var unreadRe = func() (out []*regexp.Regexp) {
	for _, tag := range []string{"script", "style", "noscript", "svg", "head"} {
		out = append(out, regexp.MustCompile(`(?is)<`+tag+`\b[^>]*>.*?</`+tag+`\s*>`))
	}
	return out
}()

// Search queries the web and returns up to limit clean hits.
func (w *WebLookup) Search(ctx context.Context, query string, limit int) ([]SearchHit, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, errors.New("search query is required")
	}
	if limit <= 0 || limit > 10 {
		limit = 5
	}
	origin := w.SearchOrigin
	if origin == "" {
		origin = "https://html.duckduckgo.com/html/"
	}
	form := url.Values{"q": {query}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/125.0.0.0 Safari/537.36")

	resp, err := w.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK { // 202 is how it asks whether we are a robot
		return nil, fmt.Errorf("the search engine refused (HTTP %d)", resp.StatusCode)
	}
	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		return nil, err
	}
	return parseDDGHTML(string(bodyBytes), limit), nil
}

// ReadURL fetches a web page and extracts clean readable plain text (bounded to maxChars).
func (w *WebLookup) ReadURL(ctx context.Context, targetURL string, maxChars int) (string, error) {
	targetURL = strings.TrimSpace(targetURL)
	if targetURL == "" {
		return "", errors.New("url is required")
	}
	if !strings.Contains(targetURL, "://") {
		targetURL = "https://" + targetURL
	}
	if maxChars <= 0 || maxChars > 16000 {
		maxChars = 6000
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/125.0.0.0 Safari/537.36")
	resp, err := w.client().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("HTTP %d reading %s", resp.StatusCode, targetURL)
	}
	if kind := resp.Header.Get("Content-Type"); !readable(kind) {
		return "", fmt.Errorf("%s is not a page that can be read (%s)", targetURL, kind)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 768*1024))
	if err != nil {
		return "", err
	}
	clean := StripHTML(string(raw))
	if r := []rune(clean); len(r) > maxChars {
		clean = string(r[:maxChars]) + "…"
	}
	return clean, nil
}

// readable reports whether a content type is some kind of text.
func readable(kind string) bool {
	kind = strings.ToLower(kind)
	for _, k := range []string{"text/", "json", "xml", "javascript", "yaml"} {
		if strings.Contains(kind, k) {
			return true
		}
	}
	return kind == ""
}

// StripHTML converts raw HTML into readable plain text.
func StripHTML(src string) string {
	s := commentRe.ReplaceAllString(src, " ")
	for _, re := range unreadRe {
		s = re.ReplaceAllString(s, " ")
	}
	s = blockTagRe.ReplaceAllString(s, "\n")
	s = anyTagRe.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	s = multiSpaceRe.ReplaceAllString(s, " ")
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = strings.TrimSpace(lines[i])
	}
	s = strings.Join(lines, "\n")
	return strings.TrimSpace(multiNLRe.ReplaceAllString(s, "\n\n"))
}

func parseDDGHTML(doc string, limit int) []SearchHit {
	links := ddgResultLinkRe.FindAllStringSubmatchIndex(doc, limit*2)
	var out []SearchHit
	for i, m := range links {
		if len(out) >= limit {
			break
		}
		href := unwrapDDGRedirect(html.UnescapeString(strings.TrimSpace(doc[m[2]:m[3]])))
		title := StripHTML(doc[m[4]:m[5]])
		if href == "" || title == "" || strings.Contains(href, "duckduckgo.com/y.js") {
			continue
		}
		end := len(doc) // its description comes before the next result
		if i+1 < len(links) {
			end = links[i+1][0]
		}
		snip := ""
		if s := ddgSnippetRe.FindStringSubmatch(doc[m[1]:end]); s != nil {
			snip = StripHTML(s[1] + s[2])
		}
		out = append(out, SearchHit{Title: title, URL: href, Snippet: snip})
	}
	return out
}

func unwrapDDGRedirect(href string) string {
	if strings.HasPrefix(href, "//") {
		href = "https:" + href
	}
	if u, err := url.Parse(href); err == nil {
		if uddg := u.Query().Get("uddg"); uddg != "" {
			return uddg
		}
	}
	return href
}

func (w *WebLookup) client() *http.Client {
	if w.HTTP != nil {
		return w.HTTP
	}
	return http.DefaultClient
}
