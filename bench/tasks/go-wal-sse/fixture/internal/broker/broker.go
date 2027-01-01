package broker

import (
	"encoding/json"
	"net/http"

	"walsse/internal/wal"
)

// Broker serves HTTP and SSE endpoints backed by a WAL.
type Broker struct {
	log *wal.Log
	mux *http.ServeMux
}

// New creates a Broker backed by log.
func New(log *wal.Log) *Broker {
	b := &Broker{log: log, mux: http.NewServeMux()}
	b.mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	})
	return b
}

// ServeHTTP implements http.Handler.
func (b *Broker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mux.ServeHTTP(w, r)
}

// Close shuts down active SSE streams cleanly.
func (b *Broker) Close() error {
	return nil
}
