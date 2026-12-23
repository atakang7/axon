package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// Said on the phone while the model is out of reach, with a real daemon that
// is even restarted meanwhile: the answer comes by itself.
func TestThePhoneNeedNotAskTwice(t *testing.T) {
	e := newCLIEnv(t)
	var away atomic.Bool
	var key atomic.Value // the one OpenRouter knows
	key.Store("k")
	model := e.llm.srv.Config.Handler
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if away.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+key.Load().(string) {
			http.Error(w, "User not found.", http.StatusUnauthorized)
			return
		}
		model.ServeHTTP(w, r)
	}))
	t.Cleanup(front.Close)
	e.llm.reply = func(int, map[string]any) []string {
		return []string{textChunk("Paris it is."), usageChunk(5, 5)}
	}
	tg := newChat(t)
	at := freeAddr(t)
	t.Setenv("AXON_ENVS", at)
	t.Setenv("AXON_ENV_NEIGHBOURS", "off")
	t.Setenv("AXON_OWN", "127.0.0.1")
	t.Setenv("AXON_TEST_FAST", "1")
	t.Setenv("AXON_TELEGRAM_URL", tg.URL)
	t.Setenv("AXON_OPENROUTER_URL", front.URL)
	t.Setenv("XDG_CONFIG_HOME", e.xdg)
	t.Setenv("AppData", e.xdg)
	t.Setenv("AXON_DATA_DIR", filepath.Join(e.xdg, "data"))
	e.writeFile(t, filepath.Join(e.userDir, ".env"), "OPENROUTER_API_KEY=k\n")
	e.writeFile(t, filepath.Join(e.userDir, "env-state", "phone.json"), `{"token":"T","chat":7,"after":0}`)

	away.Store(true)
	d := startAxonEnvAt(t, "pc", e.work, at)
	tg.say("capital of France?", 0)
	tg.reads(t, holdingLine)
	d.off()
	away.Store(false)
	d = startAxonEnvAt(t, "pc", e.work, at)
	tg.reads(t, "Paris it is.")

	// The key is replaced while Axon runs on.
	key.Store("k2")
	e.llm.reply = func(int, map[string]any) []string {
		return []string{textChunk("Madrid it is."), usageChunk(5, 5)}
	}
	tg.say("and of Spain?", 0)
	tg.reads(t, keyLine)
	e.writeFile(t, filepath.Join(e.userDir, ".env"), "OPENROUTER_API_KEY=k2\n")
	tg.reads(t, "Madrid it is.")

	// The power goes while it is thinking.
	thinks, hold := make(chan struct{}, 9), make(chan struct{})
	var slow atomic.Bool
	slow.Store(true)
	e.llm.reply = func(int, map[string]any) []string {
		if slow.Swap(false) {
			thinks <- struct{}{}
			<-hold
		}
		return []string{textChunk("Rome it is."), usageChunk(5, 5)}
	}
	tg.say("and of Italy?", 0)
	<-thinks
	d.off()
	close(hold)
	startAxonEnvAt(t, "pc", e.work, at)
	tg.reads(t, "Rome it is.")
	eventually(t, func() bool {
		b, _ := os.ReadFile(filepath.Join(e.userDir, "env-state", "asked.json"))
		return !strings.Contains(string(b), "France") && !strings.Contains(string(b), "Italy") && !strings.Contains(string(b), "Rome")
	})
}
