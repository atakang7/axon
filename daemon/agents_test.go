package daemon

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/atakang7/axon/v2/acp/home"
)

func TestEnvDaemonAgentsListAndCmd(t *testing.T) {
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} { // where this PC's other agents keep their doors
		t.Setenv(name, t.TempDir())
	}
	d := &Daemon{Name: "lab", Keys: keysOf(t, "lab")}
	h := d.Handler()

	// Seed a live local agent card.
	cardBytes, _ := json.Marshal(home.Card{
		PID:     777,
		Name:    "backend",
		Machine: "lab",
		State:   "idle",
		Topic:   "api refactor",
	})
	seed := httptest.NewRequest(http.MethodPost, "/agents/register", bytes.NewReader(cardBytes))
	seed.Host, seed.RemoteAddr = "127.0.0.1:19336", "127.0.0.1:12345"
	h.ServeHTTP(httptest.NewRecorder(), as(t, d.Keys, seed))

	// GET /agents from loopback succeeds.
	req := httptest.NewRequest(http.MethodGet, "/agents", nil)
	req.Host, req.RemoteAddr = "127.0.0.1:19336", "127.0.0.1:12345"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, as(t, d.Keys, req))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /agents = %d %s", rec.Code, rec.Body.String())
	}
	var cards []home.Card
	if err := json.Unmarshal(rec.Body.Bytes(), &cards); err != nil || len(cards) != 1 || cards[0].Name != "backend" {
		t.Fatalf("cards = (%+v, %v)", cards, err)
	}

	// POST /agents/register upserts full WHO/WHAT/HOW/WHY telemetry in memory.
	regBody, _ := json.Marshal(home.Card{
		PID:           888,
		Name:          "axon",
		Model:         "openai/gpt-4o",
		State:         "working",
		Busy:          true,
		CurrentStep:   "running go test",
		Turn:          3,
		Topic:         "telemetry refactor",
		LastUserInput: "implement telemetry",
	})
	req = httptest.NewRequest(http.MethodPost, "/agents/register", bytes.NewReader(regBody))
	req.Host, req.RemoteAddr = "127.0.0.1:19336", "127.0.0.1:12345"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, as(t, d.Keys, req))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /agents/register = %d %s", rec.Code, rec.Body.String())
	}

	// GET /agents now includes both agents.
	req = httptest.NewRequest(http.MethodGet, "/agents", nil)
	req.Host, req.RemoteAddr = "127.0.0.1:19336", "127.0.0.1:12345"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, as(t, d.Keys, req))
	var both []home.Card
	if err := json.Unmarshal(rec.Body.Bytes(), &both); err != nil || len(both) != 2 {
		t.Fatalf("GET /agents after register = (%+v, %v)", both, err)
	}

	// DELETE /agents/{id} deregisters cleanly.
	req = httptest.NewRequest(http.MethodDelete, "/agents/lab:888", nil)
	req.Host, req.RemoteAddr = "127.0.0.1:19336", "127.0.0.1:12345"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, as(t, d.Keys, req))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE /agents/lab:888 = %d", rec.Code)
	}
}
