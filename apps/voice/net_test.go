package voice

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// speechServer stands in for OpenRouter; answer gets the model asked for.
func speechServer(t *testing.T, answer func(w http.ResponseWriter, path, model string)) *[]string {
	t.Helper()
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		model := "paid"
		if strings.Contains(string(body), ":free") {
			model = "free"
		}
		asked = append(asked, model)
		answer(w, r.URL.Path, model)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("AXON_OPENROUTER_URL", srv.URL)
	reset := func() { sttFreeCooldownUntil.Store(0); ttsFreeCooldownUntil.Store(0) }
	reset()
	t.Cleanup(reset)
	return &asked
}

func speechCtx(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestSpeechFallsBackBeforeAnythingIsHeard(t *testing.T) {
	asked := speechServer(t, func(w http.ResponseWriter, _, model string) {
		if model == "free" {
			http.Error(w, "gone", http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte("abcd"))
	})
	for range 2 {
		var heard []byte
		if err := speakStream(speechCtx(t), "k", "hello", func(b []byte) { heard = append(heard, b...) }); err != nil || string(heard) != "abcd" {
			t.Fatalf("heard %q, %v", heard, err)
		}
	}
	if got := strings.Join(*asked, " "); got != "free paid paid" { // the second time it knows
		t.Fatalf("asked %s", got)
	}
}

// Half a sentence must not be followed by the whole sentence.
func TestABrokenSentenceDoesNotStartOver(t *testing.T) {
	speechServer(t, func(w http.ResponseWriter, _, model string) {
		if model == "free" {
			w.Header().Set("Content-Length", "100")
			_, _ = w.Write([]byte("abcd"))
			return // cut off
		}
		_, _ = w.Write([]byte("abcdefgh"))
	})
	var heard []byte
	err := speakStream(speechCtx(t), "k", "hello", func(b []byte) { heard = append(heard, b...) })
	if err == nil || string(heard) != "abcd" {
		t.Fatalf("heard %q, %v", heard, err)
	}
}

// An error can come with a 200. It is neither silence nor sound.
func TestAnErrorIsNotSilenceOrSound(t *testing.T) {
	speechServer(t, func(w http.ResponseWriter, _, model string) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"error":{"code":502,"message":"provider is down"}}`))
	})
	if text, err := transcribe(speechCtx(t), "k", []byte("RIFF")); err == nil {
		t.Errorf("the recording was taken for silence: %q", text)
	}
	if err := speakStream(speechCtx(t), "k", "hello", func(b []byte) { t.Errorf("played %q", b) }); err == nil {
		t.Error("nothing was spoken and nobody said so")
	}
}

func TestWhatWasHeardIsPlainText(t *testing.T) {
	speechServer(t, func(w http.ResponseWriter, path, _ string) {
		if path != "/audio/transcriptions" {
			t.Errorf("asked %s", path)
		}
		_, _ = w.Write([]byte(`{"text":"<|speaker:0|>[noise] make it blue "}`))
	})
	if text, err := transcribe(speechCtx(t), "k", []byte("RIFF")); err != nil || text != "make it blue" {
		t.Fatalf("%q, %v", text, err)
	}
}
