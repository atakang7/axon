package axon

import (
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/atakang7/axon/v2/internal/control"
)

// What Control Center (/board) needs beyond agents, cards and cycles: the
// projects on this machine and what axon voice knows about the user.

// sameSite tells the user's own clients from a website open in their browser.
// This machine and the tailnet are trusted by address, and a browser shares
// that address with every page in it, so a page's requests are only taken from
// a page this daemon served.
func sameSite(r *http.Request) bool {
	if o := r.Header.Get("Origin"); o != "" {
		u, err := url.Parse(o)
		if err != nil || !strings.EqualFold(u.Host, r.Host) {
			return false
		}
	}
	// A website can also point its own name at 127.0.0.1. Its pages then share
	// this daemon's origin, but still carry that name.
	from, _, _ := net.SplitHostPort(r.RemoteAddr)
	if ip := net.ParseIP(from); ip == nil || !ip.IsLoopback() {
		return true
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.ToLower(strings.Trim(host, "[]"))
	return host == "localhost" || net.ParseIP(host) != nil ||
		!strings.Contains(host, ".") || strings.HasSuffix(host, ".ts.net")
}

type envProject = control.Project

// projects lists the folders an agent can be started in: those in
// <folder>/projects, or in the folder itself when it has no projects folder.
func (d *EnvDaemon) projects() []envProject {
	out := []envProject{}
	if d.Folder == "" {
		return out
	}
	root := d.projectRoot()
	entries, _ := os.ReadDir(root)
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") && !strings.HasPrefix(e.Name(), "_") {
			at := filepath.Join(root, e.Name())
			p := envProject{Name: e.Name(), Path: at, Updated: latestMtime(at)}
			if known := scanProject(at); known != nil {
				p.Branch, p.Stack = known.Branch, known.Stack
				p.Updated = known.Active
				// What was staged is newer than the last commit.
				if t := latestMtime(filepath.Join(resolveGitDir(at), "index")); known.Branch != "" && t.After(p.Updated) {
					p.Updated = t
				}
			}
			out = append(out, p)
		}
	}
	return out
}

func (d *EnvDaemon) handleProjects(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, d.projects())
}

func (d *EnvDaemon) projectRoot() string {
	root := filepath.Join(d.Folder, "projects")
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		return d.Folder
	}
	return root
}

// handleProjectNew makes the folder of a new project, so that its agent does
// not work in the folder all the others are in.
func (d *EnvDaemon) handleProjectNew(w http.ResponseWriter, r *http.Request) {
	var in struct{ Name string }
	if json.NewDecoder(r.Body).Decode(&in) != nil || !control.PlainName(in.Name) || d.Folder == "" {
		http.Error(w, "need a plain name", http.StatusBadRequest)
		return
	}
	p := envProject{Name: in.Name, Path: filepath.Join(d.projectRoot(), in.Name)}
	if err := os.MkdirAll(p.Path, 0o755); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, p)
}

func (d *EnvDaemon) handleDossier(w http.ResponseWriter, _ *http.Request) {
	name, sections := d.Dossier.List()
	writeJSON(w, map[string]any{"user_name": name, "sections": sections})
}

func (d *EnvDaemon) handleDossierPut(w http.ResponseWriter, r *http.Request) {
	var in struct{ Category, Key, Value string }
	if json.NewDecoder(r.Body).Decode(&in) != nil || strings.TrimSpace(in.Key) == "" || strings.TrimSpace(in.Value) == "" {
		http.Error(w, "need category, key and value", http.StatusBadRequest)
		return
	}
	if err := d.Dossier.Upsert(in.Category, in.Key, in.Value); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	d.handleDossier(w, r)
}

func (d *EnvDaemon) handleDossierDelete(w http.ResponseWriter, r *http.Request) {
	if err := d.Dossier.Remove(r.URL.Query().Get("category"), r.URL.Query().Get("key")); err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	d.handleDossier(w, r)
}
