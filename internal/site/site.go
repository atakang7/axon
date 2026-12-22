// Package site puts feedback on the changed page itself. It is the site plugin
// of internal/feedback.
//
// Every preview gets an address of its own here that shows the preview
// untouched, plus one small script: Alt+click (or a long press) on anything,
// say what you want, and the words go to whoever made the page. The address
// works from every device on the user's private network, also when the preview
// itself only listens on the machine that runs it.
package site

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/feedback"
)

//go:embed plugin.js
var script []byte

const (
	ours    = "/.axon/" // paths that are not the preview's
	tag     = `<script src="/.axon/plugin.js" defer></script>`
	maxPage = 16 << 20 // a larger page passes through without the script
	maxOpen = 32       // previews served at once; the oldest makes room
)

// Upstream is where a preview is reached: directly, or through the daemon of
// the machine that runs it.
type Upstream struct {
	URL   *url.URL // its path comes before the page's path
	Token string
}

type Sites struct {
	// Say delivers the user's words.
	Say func(context.Context, feedback.Words) (feedback.Receipt, error)
	// Find says how to reach a port on a machine.
	Find func(ctx context.Context, machine string, port int) (Upstream, error)
	// Allow decides who may see previews.
	Allow func(*http.Request) bool
	// Host is the address to listen on; empty means this machine only.
	Host string

	mu   sync.Mutex
	open []*site
}

type site struct {
	machine, live string
	port          int // of the preview
	srv           *http.Server
	addr          int // the port served here
}

// Open returns the address that shows the page at live, a URL as seen on the
// machine that runs it. A page that is not a local preview is returned as is.
func (s *Sites) Open(machine, live string) string {
	u, err := url.Parse(live)
	if err != nil || !local(u.Hostname()) || u.Scheme != "http" {
		return live
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		port = 80
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var it *site
	for _, o := range s.open {
		if o.port == port && strings.EqualFold(o.machine, machine) {
			it = o
		}
	}
	if it == nil {
		it = &site{machine: machine, live: live, port: port}
		if err := s.serve(it); err != nil {
			return live
		}
		if s.open = append(s.open, it); len(s.open) > maxOpen {
			s.open[0].srv.Close()
			s.open = append([]*site(nil), s.open[1:]...)
		}
	}
	u.Host = "127.0.0.1:" + strconv.Itoa(it.addr)
	return u.String()
}

// ServeHTTP sends the browser to the address of ?machine=&url=, for pages that
// link to previews.
func (s *Sites) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	live := r.URL.Query().Get("url")
	open := s.Open(r.URL.Query().Get("machine"), live)
	if open == live {
		http.Error(w, "that is not a preview", http.StatusBadRequest) // never a way out to other websites
		return
	}
	http.Redirect(w, r, At(open, hostOf(r.Host)), http.StatusFound)
}

// At is a preview's address as seen from a device that knows this machine as
// host. Any other address stays as it is.
func At(open, host string) string {
	u, err := url.Parse(open)
	if err != nil || host == "" || !local(u.Hostname()) {
		return open
	}
	u.Host = net.JoinHostPort(host, u.Port())
	return u.String()
}

// IsLocal reports whether an address only works on the machine itself.
func IsLocal(open string) bool {
	u, err := url.Parse(open)
	return err == nil && local(u.Hostname())
}

func hostOf(hostport string) string {
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		return h
	}
	return hostport
}

// Close stops serving every preview.
func (s *Sites) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, o := range s.open {
		o.srv.Close()
	}
	s.open = nil
}

func (s *Sites) serve(it *site) error {
	host := s.Host
	if host == "" {
		host = "127.0.0.1"
	}
	// The same preview keeps its address across restarts, so old links live on.
	h := fnv.New32a()
	fmt.Fprintf(h, "%s:%d", strings.ToLower(it.machine), it.port)
	ln, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(20000+int(h.Sum32()%10000))))
	if err != nil {
		if ln, err = net.Listen("tcp", net.JoinHostPort(host, "0")); err != nil {
			return err
		}
	}
	it.addr = ln.Addr().(*net.TCPAddr).Port
	it.srv = &http.Server{Handler: s.handler(it), ReadHeaderTimeout: 10 * time.Second}
	go it.srv.Serve(ln)
	return nil
}

func (s *Sites) handler(it *site) http.Handler {
	proxy := httputil.ReverseProxy{
		FlushInterval:  -1, // live reload streams
		ModifyResponse: inject,
		ErrorHandler:   func(w http.ResponseWriter, _ *http.Request, _ error) { gone(w) },
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.Allow != nil && !s.Allow(r) {
			http.Error(w, "only this machine and your private network can see previews", http.StatusForbidden)
			return
		}
		if strings.HasPrefix(r.URL.Path, ours) {
			s.serveOurs(w, r, it)
			return
		}
		up, err := s.Find(r.Context(), it.machine, it.port)
		if err != nil {
			gone(w)
			return
		}
		p := proxy
		p.Rewrite = func(pr *httputil.ProxyRequest) {
			pr.SetURL(up.URL)
			// Dev servers refuse strangers: to them this is the page they serve.
			self := "localhost:" + strconv.Itoa(it.port)
			pr.Out.Host = up.URL.Host
			if up.URL.Path == "" || up.URL.Path == "/" {
				pr.Out.Host = self
			}
			if pr.Out.Header.Get("Origin") != "" {
				pr.Out.Header.Set("Origin", "http://"+pr.Out.Host)
			}
			pr.Out.Header.Del("Accept-Encoding") // readable pages
			if up.Token != "" {
				pr.Out.Header.Set("Authorization", "Bearer "+up.Token)
			}
		}
		p.ServeHTTP(w, r)
	})
}

func (s *Sites) serveOurs(w http.ResponseWriter, r *http.Request, it *site) {
	switch r.Method + " " + r.URL.Path {
	case "GET " + ours + "plugin.js":
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Write(script)
	case "POST " + ours + "feedback":
		// Another website cannot send this type without being asked first.
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			http.Error(w, "JSON only", http.StatusUnsupportedMediaType)
			return
		}
		var in struct{ Text, About string }
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in) != nil {
			http.Error(w, "unreadable feedback", http.StatusBadRequest)
			return
		}
		got, err := s.Say(r.Context(), feedback.Words{Text: in.Text, About: in.About, Machine: it.machine, URL: it.live})
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"line": got.Line})
	default:
		http.NotFound(w, r)
	}
}

// inject adds the script to a page and leaves everything else as it is.
func inject(res *http.Response) error {
	if !strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") || res.Header.Get("Content-Encoding") != "" ||
		res.Request.Method == http.MethodHead || res.StatusCode == http.StatusNotModified {
		return nil
	}
	page, err := io.ReadAll(io.LimitReader(res.Body, maxPage+1))
	if err != nil {
		return err
	}
	if len(page) > maxPage {
		res.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(bytes.NewReader(page), res.Body), res.Body}
		return nil
	}
	res.Body.Close()
	at := len(page)
	if i := bytes.LastIndex(bytes.ToLower(page), []byte("</body>")); i >= 0 {
		at = i
	}
	page = append(page[:at:at], append([]byte(tag), page[at:]...)...)
	res.Body = io.NopCloser(bytes.NewReader(page))
	res.ContentLength = int64(len(page))
	res.Header.Set("Content-Length", strconv.Itoa(len(page)))
	res.Header.Del("Etag") // the page is no longer byte for byte the preview's
	return nil
}

func gone(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusBadGateway)
	io.WriteString(w, `<!doctype html><meta name=viewport content="width=device-width"><title>Not running</title><body style="font:17px system-ui;display:grid;place-items:center;min-height:90vh;color-scheme:light dark">This preview isn't running right now.`+tag)
}

func local(host string) bool {
	ip := net.ParseIP(host)
	return strings.EqualFold(host, "localhost") || (ip != nil && (ip.IsLoopback() || ip.IsUnspecified()))
}
