package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestVoiceCtl_StreamTurnAndInstantTranscriptRetry(t *testing.T) {
	origErrHold := errHold
	errHold = 50 * time.Millisecond
	defer func() { errHold = origErrHold }()

	var sttCalls atomic.Int32
	var turnCalls atomic.Int32

	c := newVoiceCtl(voicePorts{
		startRec: func() (voiceRec, error) { return &testRec{pcm: loudPCM(250)}, nil },
		stt: func(_ context.Context, _ []byte) (string, error) {
			sttCalls.Add(1)
			return "Open YouTube Music at 45 percent", nil
		},
		streamTurn: func(_ context.Context, said string, onPlayer func(voicePlayer)) ([]byte, error) {
			n := turnCalls.Add(1)
			if n == 1 {
				return nil, errors.New("transient provider drop")
			}
			if !strings.Contains(said, "YouTube Music") {
				t.Errorf("unexpected transcript on retry: %q", said)
			}
			pl := newFakeVoicePlayer()
			pl.write([]byte{1, 2, 3, 4})
			onPlayer(pl)
			pl.end()
			return []byte{1, 2, 3, 4}, nil
		},
		newPlayer:  func(int) (voicePlayer, error) { return newFakeVoicePlayer(), nil },
		sound:      func(int) {},
		show:       func(vstate) {},
		sent:       func() {},
		saveFailed: func([]byte) {},
	})
	go c.run()
	defer c.post(vevent{kind: evQuit})

	// 1. Record -> release -> STT succeeds -> first streamTurn fails -> enters vError.
	c.post(vevent{kind: evKeyDown})
	waitState(t, c, vRecording)
	c.post(vevent{kind: evKeyUp})
	waitState(t, c, vError)

	if sttCalls.Load() != 1 || turnCalls.Load() != 1 {
		t.Fatalf("after first attempt: stt=%d turn=%d", sttCalls.Load(), turnCalls.Load())
	}

	// 2. evRetry MUST skip re-uploading WAV to STT (sttCalls stays 1!) and succeed!
	c.post(vevent{kind: evRetry})
	waitState(t, c, vIdle)

	if sttCalls.Load() != 1 {
		t.Fatalf("expected 0 redundant STT calls on transcript retry, got sttCalls=%d", sttCalls.Load())
	}
	if turnCalls.Load() != 2 {
		t.Fatalf("expected 2 streamTurn calls total, got %d", turnCalls.Load())
	}
}

type testRec struct{ pcm []byte }

func (r *testRec) finish() []byte { return r.pcm }
func (r *testRec) stalled() bool  { return false }

type fakeVoicePlayer struct {
	doneCh chan struct{}
}

func newFakeVoicePlayer() *fakeVoicePlayer { return &fakeVoicePlayer{doneCh: make(chan struct{})} }
func (p *fakeVoicePlayer) write([]byte)    {}
func (p *fakeVoicePlayer) end() {
	select {
	case <-p.doneCh:
	default:
		close(p.doneCh)
	}
}
func (p *fakeVoicePlayer) pause()                {}
func (p *fakeVoicePlayer) resume()               {}
func (p *fakeVoicePlayer) stop()                 { p.end() }
func (p *fakeVoicePlayer) level() float64        { return 0.4 }
func (p *fakeVoicePlayer) done() <-chan struct{} { return p.doneCh }

func loudPCM(ms int) []byte {
	samples := voiceCaptureRate * ms / 1000
	pcm := make([]byte, samples*2)
	for i := 0; i+1 < len(pcm); i += 2 {
		v := int16(12000)
		pcm[i], pcm[i+1] = byte(v), byte(uint16(v)>>8)
	}
	return pcm
}

func waitState(t *testing.T, c *voiceCtl, want vstate) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if c.get() == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for state %v (current=%v)", want, c.get())
}

func TestOpenRouterSSEToolCallParsing(t *testing.T) {
	sseBody := strings.Join([]string{
		`data: {"provider":"Cloudflare","choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_99","type":"function","function":{"name":"pc_","arguments":""}}]}}]}`,
		`data: {"provider":"Cloudflare","choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"audio","arguments":"{\"action\":"}}]}}]}`,
		`data: {"provider":"Cloudflare","choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"status\"}"}}]}}],"usage":{"prompt_tokens":120,"completion_tokens":14,"cost":0.00001}}`,
		`data: [DONE]`,
		"",
	}, "\n")

	origHTTP := voiceHTTP
	defer func() { voiceHTTP = origHTTP }()
	voiceHTTP = &http.Client{Transport: testRTFunc(func(_ *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		rec.Header().Set("Content-Type", "text/event-stream")
		_, _ = rec.WriteString(sseBody)
		return rec.Result(), nil
	})}

	msg, st, err := streamToolCallOnce(context.Background(), "test-key", nil, nil, map[string]any{}, nil)
	if err != nil {
		t.Fatalf("streamToolCallOnce: %v", err)
	}
	if st.provider != "Cloudflare" || len(msg.ToolCalls) != 1 {
		t.Fatalf("unexpected msg/stat: msg=%+v st=%+v", msg, st)
	}
	tc := msg.ToolCalls[0]
	if tc.ID != "call_99" || tc.Function.Name != "pc_audio" || tc.Function.Arguments != `{"action":"status"}` {
		t.Fatalf("reassembled ToolCall mismatch: %+v", tc)
	}
}

type testRTFunc func(*http.Request) (*http.Response, error)

func (f testRTFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
