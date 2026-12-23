package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// Axon's own agent is refused in the middle of its work, for its credit or for
// its key. The user is told what to do, and the work goes on once they did it,
// knowing what it had done, without a restart.
func TestAxonsAgentGoesOnOnceItIsPaidOrHasANewKey(t *testing.T) {
	for _, c := range []struct {
		status    int
		told, key string
	}{
		{http.StatusPaymentRequired, "The credit at fake has run out. Add some there. It goes on by itself once you have.", "k"},
		{http.StatusUnauthorized, "fake doesn't accept Axon's key any more. Put a new one in ", "k2"},
	} {
		t.Run(fmt.Sprint(c.status), func(t *testing.T) {
			e := newCLIEnv(t)
			var mu sync.Mutex
			begun, refused, good := false, false, "k"
			model := e.llm.srv.Config.Handler
			front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				no := refused || r.Header.Get("Authorization") != "Bearer "+good
				mu.Unlock()
				if no {
					http.Error(w, "no", c.status)
					return
				}
				model.ServeHTTP(w, r)
			}))
			t.Cleanup(front.Close)
			after := make(chan string, 99)
			e.llm.reply = func(_ int, body map[string]any) []string {
				msgs, _ := json.Marshal(body["messages"])
				mu.Lock()
				defer mu.Unlock()
				if body["tools"] == nil || !strings.Contains(string(msgs), "open the shop") { // naming the talk, or trying the key
					return []string{textChunk("ok"), usageChunk(5, 5)}
				}
				if !begun {
					begun, refused = true, true
					return []string{toolChunk("t1", "bash", `{"command":"echo the-door-is-open"}`), usageChunk(5, 5)}
				}
				after <- string(msgs)
				return []string{textChunk("The shop is open."), usageChunk(5, 5)}
			}
			at := freeAddr(t)
			t.Setenv("AXON_ENVS", at)
			t.Setenv("AXON_ENV_NEIGHBOURS", "off")
			t.Setenv("AXON_OWN", "127.0.0.1")
			t.Setenv("AXON_TEST_FAST", "1")
			t.Setenv("XDG_CONFIG_HOME", e.xdg)
			t.Setenv("AppData", e.xdg)
			t.Setenv("AXON_DATA_DIR", filepath.Join(e.xdg, "data"))
			e.writeAxon(t, front.URL)
			e.writeAgent(t, "provider: fake\nmodel: m1\n")
			startAxonEnvAt(t, "pc", e.work, at)
			cards := func() string {
				resp, err := http.Get("http://" + at + "/v1/cards")
				if err != nil {
					return err.Error()
				}
				defer resp.Body.Close()
				var all []struct{ Headline string }
				_ = json.NewDecoder(resp.Body).Decode(&all)
				return fmt.Sprint(all)
			}

			resp, err := http.Post("http://"+at+"/v1/agents/spawn", "application/json",
				strings.NewReader(`{"name":"a","runner":"axon","initial_prompt":"open the shop"}`))
			if err != nil {
				t.Fatal(err)
			}
			b, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode >= 300 {
				t.Fatalf("%s: %s", resp.Status, b)
			}
			for end := time.Now().Add(30 * time.Second); !strings.Contains(cards(), c.told); time.Sleep(50 * time.Millisecond) {
				if time.Now().After(end) {
					t.Fatalf("the user is told %s", cards())
				}
			}

			mu.Lock()
			refused, good = false, c.key
			mu.Unlock()
			e.writeFile(t, filepath.Join(e.userDir, ".env"), "FAKE_KEY="+c.key+"\n")
			select {
			case msgs := <-after:
				if !strings.Contains(msgs, "the-door-is-open") {
					t.Errorf("it forgot what it had done: %s", msgs)
				}
			case <-time.After(45 * time.Second):
				t.Fatalf("the work never went on; the user is told %s", cards())
			}
		})
	}
}
