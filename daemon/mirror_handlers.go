package daemon

import (
	"encoding/json"
	"net/http"
	"os"

	"github.com/atakang7/axon/v2/daemon/mirror"
)

// projectCopy is the question behind every step of working in a copied project.
const projectCopy = "copy its project there and run commands in it"

func (d *Daemon) handleMirrorManifest(w http.ResponseWriter, r *http.Request) {
	root, err := mirror.Root(r.URL.Query().Get("ws"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if !d.may(w, r, canExec, outside, projectCopy) {
		return
	}
	files, err := mirror.ScanTree(root)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// Older clients do not know held paths and would copy or delete them.
	if r.URL.Query().Get("held") == "" {
		mirror.Drop(files)
	}
	writeJSON(w, files)
}

func (d *Daemon) handleMirrorIn(w http.ResponseWriter, r *http.Request) {
	root, err := mirror.Root(r.URL.Query().Get("ws"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if !d.may(w, r, canExec, outside, projectCopy) {
		return
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	n, err := mirror.ReadTar(r.Body, root, nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]int{"files": n})
}

func (d *Daemon) handleMirrorOut(w http.ResponseWriter, r *http.Request) {
	var req struct {
		WS    string   `json:"ws"`
		Files []string `json:"files"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "need ws and files", http.StatusBadRequest)
		return
	}
	root, err := mirror.Root(req.WS)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if !d.may(w, r, canExec, outside, projectCopy) {
		return
	}
	w.Header().Set("Content-Type", "application/x-tar")
	mirror.WriteTar(w, root, req.Files, nil)
}
