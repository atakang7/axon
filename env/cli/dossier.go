package cli

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/atakang7/axon/v2/voice/persona"
)

// dossierHandler serves /v1/dossier, what axon voice knows about the user.
func dossierHandler(dossier *persona.UserDossier) http.Handler {
	list := func(w http.ResponseWriter) {
		name, sections := dossier.List()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"user_name": name, "sections": sections})
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPut:
			var in struct{ Category, Key, Value string }
			if json.NewDecoder(r.Body).Decode(&in) != nil || strings.TrimSpace(in.Key) == "" || strings.TrimSpace(in.Value) == "" {
				http.Error(w, "need category, key and value", http.StatusBadRequest)
				return
			}
			dossier.Upsert(in.Category, in.Key, in.Value)
		case http.MethodDelete:
			if !dossier.Remove(r.URL.Query().Get("category"), r.URL.Query().Get("key")) {
				http.Error(w, "no such entry", http.StatusNotFound)
				return
			}
		}
		list(w)
	})
}
