package daemon

import (
	"cmp"
	"net/http"
	"os"
	"path/filepath"

	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/acp/key"
	"github.com/atakang7/axon/v2/daemon/hub"
	"github.com/atakang7/axon/v2/daemon/policy"
)

// hubDoors are for apps: who is in the Hub, and a way to ask to be let in.
func (d *Daemon) hubDoors(mux *http.ServeMux) {
	mux.HandleFunc("GET "+home.MembersPath, d.auth(func(w http.ResponseWriter, r *http.Request) {
		if !d.may(w, r, canRead, devices, "see who is in the Hub") {
			return
		}
		h, err := d.openHub()
		switch {
		case err != nil:
			http.Error(w, err.Error(), http.StatusInternalServerError)
		case h == nil:
			writeJSON(w, []hub.Manifest{})
		default:
			writeJSON(w, h.Members())
		}
	}))
	mux.HandleFunc("DELETE "+home.MembersPath+"/{key}", d.auth(func(w http.ResponseWriter, r *http.Request) {
		who := caller(r.Context())
		if !owner(who) && who.Kind != key.App {
			http.Error(w, "only you take somebody out of the Hub", http.StatusForbidden)
			return
		}
		if !d.may(w, r, canSettings, devices, "take "+r.PathValue("key")+" out of the Hub") {
			return
		}
		h, err := d.openHub()
		if err == nil && h == nil {
			err = hub.ErrMemberNotFound
		}
		if err == nil {
			err = h.Revoke(who.Kind+":"+who.Subject, r.PathValue("key"))
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	// An app the Hub does not know yet may ask this: it learns only about itself.
	mux.HandleFunc(home.JoinPath, d.auth(func(w http.ResponseWriter, r *http.Request) {
		who := caller(r.Context())
		if who.Kind != key.App || !who.Local {
			http.Error(w, "only an app of this machine joins here", http.StatusForbidden)
			return
		}
		h, err := d.openHub()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if h == nil {
			if r.Method == http.MethodPost {
				http.Error(w, "no Hub initialized on this machine", http.StatusNotFound)
				return
			}
			writeJSON(w, home.Joined{})
			return
		}
		m := policy.AppManifest(who.Subject)
		_, in := h.Get(m.Key())
		back := home.Joined{HasHub: true, Member: in}
		if r.Method == http.MethodPost && !in {
			req, err := h.RequestJoin(m)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			back.Pending, back.ReqID = true, req.ID
		}
		writeJSON(w, back)
	}))
}

// openHub is the Hub this machine keeps, or nil when it keeps none. Looking for
// it never makes one.
func (d *Daemon) openHub() (*hub.Hub, error) {
	dir := cmp.Or(d.HubDir, d.MembersDir)
	if dir == "" {
		return nil, nil
	}
	if _, err := os.Stat(filepath.Join(dir, "hub-state.json")); err != nil {
		return nil, nil
	}
	return hub.Open(dir, "hub")
}
