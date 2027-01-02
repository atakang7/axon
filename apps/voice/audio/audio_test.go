package audio

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakePlayer struct {
	mu      sync.Mutex
	buf     bytes.Buffer
	ended   bool
	stopped atomic.Bool
	doneCh  chan struct{}
}

func newFakePlayer() *fakePlayer {
	return &fakePlayer{doneCh: make(chan struct{})}
}

func (f *fakePlayer) Write(b []byte) {
	f.mu.Lock()
	f.buf.Write(b)
	f.mu.Unlock()
}

func (f *fakePlayer) End() {
	f.mu.Lock()
	if !f.ended {
		f.ended = true
		close(f.doneCh)
	}
	f.mu.Unlock()
}

func (f *fakePlayer) Pause()                {}
func (f *fakePlayer) Resume()               {}
func (f *fakePlayer) Level() float64        { return 0.5 }
func (f *fakePlayer) Done() <-chan struct{} { return f.doneCh }

func (f *fakePlayer) Stop() {
	f.stopped.Store(true)
	f.End()
}

func (f *fakePlayer) Bytes() []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]byte(nil), f.buf.Bytes()...)
}

func TestClauseSplitter_VocalTagsDomainsAndEagerFirstClause(t *testing.T) {
	sp := NewClauseSplitter()

	// Pure vocal tag at start must stay attached to first spoken sentence.
	if got := sp.Push("[softly] "); len(got) != 0 {
		t.Fatalf("unexpected early cut on pure tag: %v", got)
	}
	// Domain "render.com" and decimal "3.5" must NOT split mid-sentence.
	if got := sp.Push("Check render.com v3.5 right now. "); len(got) != 1 {
		t.Fatalf("expected 1 eager first clause, got %v", got)
	} else if got[0] != "[softly] Check render.com v3.5 right now." {
		t.Fatalf("clause[0] = %q", got[0])
	}

	// Second clause with ellipsis + vocal tags inside.
	got2 := sp.Push("[breath] I turned the volume up to sixty percent, and audio is playing cleanly... Next song is ready.")
	if len(got2) != 1 {
		t.Fatalf("expected 1 second clause, got %v", got2)
	}
	if !bytes.Contains([]byte(got2[0]), []byte("[breath]")) {
		t.Fatalf("lost vocal tag in clause[1]: %q", got2[0])
	}
	tail := sp.Flush()
	if tail != "Next song is ready." {
		t.Fatalf("Flush() = %q, want %q", tail, "Next song is ready.")
	}
}

func TestSentenceTTSPipeline_ParallelPrefetchStrictOrderAndBargeIn(t *testing.T) {
	var active atomic.Int32
	var maxConcurrent atomic.Int32
	var synthCalls atomic.Int32

	synth := func(ctx context.Context, clause string, onPCM func([]byte)) error {
		synthCalls.Add(1)
		cur := active.Add(1)
		for {
			prev := maxConcurrent.Load()
			if cur <= prev || maxConcurrent.CompareAndSwap(prev, cur) {
				break
			}
		}
		defer active.Add(-1)

		select {
		case <-time.After(35 * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
		// Encode clause marker as even-length bytes so we can assert strict FIFO order!
		payload := []byte(clause)
		if len(payload)%2 == 1 {
			payload = append(payload, ' ')
		}
		onPCM(payload)
		return nil
	}

	var players []*fakePlayer
	var pMu sync.Mutex
	pipe := NewSentenceTTSPipeline(PipelineConfig{
		SampleRate: 16000,
		PlayLead:   8,
		Prefetch:   2,
		CacheSalt:  "test-v1",
		Synth:      synth,
		NewPlayer: func(int) (PCMPlayer, error) {
			pl := newFakePlayer()
			pMu.Lock()
			players = append(players, pl)
			pMu.Unlock()
			return pl, nil
		},
	})

	var startedAt time.Time
	t0 := time.Now()
	sess := pipe.StartStream(context.Background(), func(PCMPlayer) {
		startedAt = time.Now()
	})

	sess.PushToken("First spoken clause is right here. ")
	sess.PushToken("Second longer spoken clause follows right behind it smoothly. ")
	sess.PushToken("Third spoken clause wraps up the thought cleanly.")
	pcm, err := sess.CloseInput()
	if err != nil {
		t.Fatalf("CloseInput: %v", err)
	}

	// Single gapless player across all 3 clauses.
	if len(players) != 1 {
		t.Fatalf("opened %d players, want 1 gapless player", len(players))
	}
	// Parallel prefetch must have run >1 synthesizer concurrently!
	if maxConcurrent.Load() < 2 {
		t.Fatalf("expected concurrent TTS prefetch >= 2, got %d", maxConcurrent.Load())
	}
	// First audio must start well before total completion.
	if startedAt.IsZero() || startedAt.Sub(t0) > 90*time.Millisecond {
		t.Fatalf("first audio took %v, expected fast first-clause start", startedAt.Sub(t0))
	}
	// Strict FIFO order across clauses.
	got := string(players[0].Bytes())
	i1 := bytes.Index(pcm, []byte("First spoken"))
	i2 := bytes.Index(pcm, []byte("Second longer"))
	i3 := bytes.Index(pcm, []byte("Third spoken"))
	if !(i1 == 0 && i2 > i1 && i3 > i2) || got != string(pcm) {
		t.Fatalf("out-of-order or mismatched PCM: %q", got)
	}

	// Repeating the exact line should hit the LRU clause cache (0 new Synth calls).
	before := synthCalls.Load()
	if _, err := pipe.SpeakText(context.Background(), "First spoken clause is right here.", nil); err != nil {
		t.Fatalf("cached SpeakText: %v", err)
	}
	if synthCalls.Load() != before {
		t.Fatalf("expected LRU cache hit (0 synth calls), got %d new", synthCalls.Load()-before)
	}

	// Instant <10ms barge-in Abort() cancels slow synthesis and stops player.
	slowPipe := NewSentenceTTSPipeline(PipelineConfig{
		PlayLead: 4,
		Synth: func(ctx context.Context, _ string, onPCM func([]byte)) error {
			onPCM([]byte("12345678"))
			<-ctx.Done()
			return ctx.Err()
		},
		NewPlayer: func(int) (PCMPlayer, error) { return newFakePlayer(), nil },
	})
	ready := make(chan PCMPlayer, 1)
	s2 := slowPipe.StartStream(context.Background(), func(pl PCMPlayer) { ready <- pl })
	s2.PushToken("Start speaking a long sentence right now. And another long sentence right after it that hangs.")
	pl2 := <-ready
	tAbort := time.Now()
	s2.Abort()
	_, _ = s2.CloseInput()
	if time.Since(tAbort) > 50*time.Millisecond {
		t.Fatalf("barge-in Abort took too long: %v", time.Since(tAbort))
	}
	if !pl2.(*fakePlayer).stopped.Load() {
		t.Fatal("player.Stop() was not called on Abort()")
	}
}

func TestWALSpool_ZeroLostVoiceAndCrashRecovery(t *testing.T) {
	dir := t.TempDir()
	spool := NewWALSpool(dir)

	wav := WAVBytes(make([]byte, 640), 16000)
	id := spool.Begin(wav)
	spool.SaveTranscript(id, "Two-minute detailed architecture explanation for my dad's music app.")

	// Simulate crash before Commit/Fail: a fresh WALSpool instance recovers both WAV and transcript!
	recovered := NewWALSpool(dir)
	turn, ok := recovered.LastFailed()
	if !ok || turn.Transcript == "" || len(turn.WAV) != len(wav) {
		t.Fatalf("crash recovery failed: ok=%v turn=%+v", ok, turn)
	}

	// Explicit Fail archives to failed/ and PopFailed pops once.
	spool.Fail(id, errors.New("simulated network drop"))
	popped, ok := spool.PopFailed()
	if !ok || popped.Transcript != turn.Transcript {
		t.Fatalf("PopFailed mismatch: %+v", popped)
	}
	if _, ok := spool.PopFailed(); ok {
		t.Fatal("expected PopFailed to clear lastFailed")
	}

	// Commit removes inflight files so subsequent startup sees clean slate.
	spool.Commit(id)
	clean := NewWALSpool(dir)
	if _, ok := clean.LastFailed(); ok {
		t.Fatal("expected no orphaned turn after Commit")
	}
}
