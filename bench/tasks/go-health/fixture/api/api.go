// Package api is the HTTP surface of the inventory service.
//
// Conventions (see CONTRIBUTING.md): every route lives under /api/v1, is
// registered in Routes, answers JSON through writeJSON, and has a table test
// in api_test.go and an entry in API.md.
package api

import (
	"encoding/json"
	"net/http"
	"strconv"
)

// Item is a stock line.
type Item struct {
	SKU   string `json:"sku"`
	Count int    `json:"count"`
}

var items = []Item{{"A-1", 4}, {"B-2", 0}}

// Version is the build version, set at link time.
var Version = "dev"

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// Routes returns the service's handler.
func Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/items", listItems)
	mux.HandleFunc("GET /api/v1/items/{i}", getItem)
	return mux
}

func listItems(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func getItem(w http.ResponseWriter, r *http.Request) {
	i, err := strconv.Atoi(r.PathValue("i"))
	if err != nil || i < 0 || i >= len(items) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	writeJSON(w, http.StatusOK, items[i])
}
