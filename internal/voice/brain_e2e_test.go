package voice

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/audio"
	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/desk"
	"github.com/atakang7/axon/v2/internal/feedback"
	"github.com/atakang7/axon/v2/internal/fleet"
	"github.com/atakang7/axon/v2/internal/persona"
	"github.com/atakang7/axon/v2/internal/timers"

	"github.com/atakang7/axon/v2/internal/tool"
)

type fakeAudioCtrl struct {
	mu      sync.Mutex
	vol     int
	muted   bool
	playing bool
}

func (f *fakeAudioCtrl) Status() (desk.AudioStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	peak := 0.0
	if f.playing && !f.muted && f.vol > 0 {
		peak = 0.24
	}
	return desk.AudioStatus{
		VolumePercent:  f.vol,
		Muted:          f.muted,
		PeakLevel:      peak,
		IsPlayingAudio: peak > 0.003,
	}, nil
}

func (f *fakeAudioCtrl) SetVolume(v int) error {
	f.mu.Lock()
	f.vol = v
	f.muted = false
	f.mu.Unlock()
	return nil
}

func (f *fakeAudioCtrl) SetMuted(m bool) error {
	f.mu.Lock()
	f.muted = m
	f.mu.Unlock()
	return nil
}

func (f *fakeAudioCtrl) MediaKey(act string) error {
	f.mu.Lock()
	if act == "play_pause" {
		f.playing = !f.playing
	}
	f.mu.Unlock()
	return nil
}

type scriptedStreamModel struct {
	fn func(msgs []ChatMessage, onDelta func(string)) ChatMessage
}

func (m *scriptedStreamModel) StreamComplete(_ context.Context, msgs []ChatMessage, _ []tool.Def, onDelta func(string)) (ChatMessage, error) {
	return m.fn(msgs, onDelta), nil
}

type memPCMPlayer struct {
	mu     sync.Mutex
	buf    bytes.Buffer
	doneCh chan struct{}
}

func newMemPCMPlayer() *memPCMPlayer          { return &memPCMPlayer{doneCh: make(chan struct{})} }
func (p *memPCMPlayer) Write(b []byte)        { p.mu.Lock(); p.buf.Write(b); p.mu.Unlock() }
func (p *memPCMPlayer) End()                  { close(p.doneCh) }
func (p *memPCMPlayer) Pause()                {}
func (p *memPCMPlayer) Resume()               {}
func (p *memPCMPlayer) Stop()                 {}
func (p *memPCMPlayer) Level() float64        { return 0.3 }
func (p *memPCMPlayer) Done() <-chan struct{} { return p.doneCh }

// TestE2E_DistilledBrainAllDomainsAndStreamingAudio exercises all 4 decoupled
// modules working together through Brain.HandleStream -> SentenceTTSPipeline:
//  1. Pure emotional chat (0 tools) -> tokens stream straight into clause TTS
//  2. Direct music + WASAPI speaker peak verification + 10m chill timer (no worker spawned!)
//  3. Evergreen personal dossier update + episodic journal recall
//  4. Heavy coding build delegated to fleet_agents + /board WorkCard voice reply
func TestE2E_DistilledBrainAllDomainsAndStreamingAudio(t *testing.T) {
	voiceDir := t.TempDir()
	projRoot := t.TempDir()
	_ = os.MkdirAll(filepath.Join(projRoot, "vlog", ".git"), 0o755)
	_ = os.WriteFile(filepath.Join(projRoot, "vlog", ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644)

	aud := &fakeAudioCtrl{vol: 30, playing: false}
	timerFired := make(chan string, 1)
	kept, err := timers.Open(filepath.Join(t.TempDir(), "timers.json"))
	if err != nil {
		t.Fatal(err)
	}
	ringing, stopRinging := context.WithCancel(context.Background())
	defer stopRinging()
	go kept.Run(ringing, func(x timers.Timer, _ string, _ func()) { timerFired <- x.Label })

	// Fake Chrome Hub that turns speaker audio ON when browser_act("play") runs!
	chromeMux := http.NewServeMux()
	chromeMux.HandleFunc("POST /call", func(w http.ResponseWriter, _ *http.Request) {
		aud.mu.Lock()
		aud.playing = true
		aud.mu.Unlock()
		_, _ = w.Write([]byte(`{"ok":true,"result":{"found":true,"paused":false,"title":"Your Supermix - YouTube Music"}}`))
	})

	deskTools := &desk.Toolset{
		Audio: aud,
		Browser: &desk.BrowserBridge{
			HubURL: "http://chrome.local",
			HTTP: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
				rec := httptest.NewRecorder()
				chromeMux.ServeHTTP(rec, r)
				return rec.Result(), nil
			})},
		},
	}

	var workerPrompts []string
	var wMu sync.Mutex
	cpMgr := control.NewManager("zperson", func(_ context.Context, _ control.SpawnSpec, _ string) (control.WorkerHandle, error) {
		return &fakeBrainWorker{onStep: func(p string) {
			wMu.Lock()
			workerPrompts = append(workerPrompts, p)
			wMu.Unlock()
		}}, nil
	})
	defer cpMgr.Stop(context.Background(), "all")

	known := func() []control.Project {
		return []control.Project{{Name: "vlog", Path: filepath.Join(projRoot, "vlog"), Branch: "main", Updated: time.Now()}}
	}
	fleetCoord := &fleet.Coordinator{
		Local:    cpMgr,
		Timers:   kept,
		Feedback: feedback.New(feedback.Mesh{Manager: cpMgr}),
		Sessions: fleet.NewSessionBridge(voiceDir, known),
	}

	pEng := persona.Open(voiceDir, "Atakan", known)
	_ = pEng.Journal.Append(persona.JournalEntry{
		At:      time.Now().Add(-24 * time.Hour),
		Summary: "Researched Google TV fastboot unlock and custom LineageOS ROMs.",
	})

	mem := LoadCompanionMemory(voiceDir)

	model := &scriptedStreamModel{
		fn: func(msgs []ChatMessage, onDelta func(string)) ChatMessage {
			last := msgs[len(msgs)-1]
			// Find latest user utterance.
			userText := ""
			for i := len(msgs) - 1; i >= 0; i-- {
				if msgs[i].Role == "user" {
					userText = msgs[i].Content
					break
				}
			}

			switch {
			// Turn 1: Pure emotional conversation (0 tools -> streaming token-by-token!)
			case strings.Contains(userText, "feeling anxious"):
				chunks := []string{"[softly] Yeah... ", "I'm right here with you. ", "[breath] Feel where it sits in your chest first."}
				var full strings.Builder
				for _, c := range chunks {
					onDelta(c)
					full.WriteString(c)
				}
				return ChatMessage{Role: "assistant", Content: full.String()}

			// Turn 2: Direct PC + Browser + Timer ("open music at 45% and set a chill timer")
			case strings.Contains(userText, "open up some music") && last.Role == "user":
				var tc1, tc2, tc3 ToolCall
				tc1.ID, tc1.Type = "c1", "function"
				tc1.Function.Name, tc1.Function.Arguments = "browser_act", `{"action":"play","volume_percent":45}`
				tc2.ID, tc2.Type = "c2", "function"
				tc2.Function.Name, tc2.Function.Arguments = "pc_audio", `{"action":"set_volume","volume_percent":45}`
				tc3.ID, tc3.Type = "c3", "function"
				tc3.Function.Name, tc3.Function.Arguments = "fleet_agents", `{"action":"remind","seconds":1,"name":"chill-break"}`
				return ChatMessage{Role: "assistant", ToolCalls: []ToolCall{tc1, tc2, tc3}}

			case strings.Contains(userText, "open up some music") && last.Role == "tool":
				// Model verifies is_playing_audio:true in tool output!
				if !strings.Contains(last.Content, "chill-break") {
					t.Fatalf("expected timer result in last tool output, got %s", last.Content)
				}
				line := "[softly] Got your Supermix actually playing at forty-five percent, and set your break timer."
				onDelta(line)
				return ChatMessage{Role: "assistant", Content: line}

			// Turn 3: Personal dossier update + recall
			case strings.Contains(userText, "exam is Friday") && last.Role == "user":
				var tc1, tc2 ToolCall
				tc1.ID, tc1.Type = "d1", "function"
				tc1.Function.Name, tc1.Function.Arguments = "update_dossier", `{"category":"active_arcs","key":"final_exam","value":"300-slide final exam on Friday morning"}`
				tc2.ID, tc2.Type = "d2", "function"
				tc2.Function.Name, tc2.Function.Arguments = "recall_memory", `{"query":"Google TV LineageOS"}`
				return ChatMessage{Role: "assistant", ToolCalls: []ToolCall{tc1, tc2}}

			case strings.Contains(userText, "exam is Friday") && last.Role == "tool":
				line := "Locked Friday's exam into my core notes, and pulled up our Google TV LineageOS thread too."
				onDelta(line)
				return ChatMessage{Role: "assistant", Content: line}

			// Turn 4: Spawn fleet worker + reply to /board WorkCard
			case strings.Contains(userText, "build vlog") && last.Role == "user":
				var tc ToolCall
				tc.ID, tc.Type = "f1", "function"
				tc.Function.Name, tc.Function.Arguments = "fleet_agents", `{"action":"spawn","name":"vlog","project":"vlog","prompt":"Build Render-style multi-page blog"}`
				return ChatMessage{Role: "assistant", ToolCalls: []ToolCall{tc}}

			case strings.Contains(userText, "build vlog") && last.Role == "tool":
				line := "Spun up the vlog worker on zperson — it's building the multi-page site now."
				onDelta(line)
				return ChatMessage{Role: "assistant", Content: line}

			case strings.Contains(userText, "approve the card") && last.Role == "user":
				var tc ToolCall
				tc.ID, tc.Type = "b1", "function"
				tc.Function.Name, tc.Function.Arguments = "board_cards", `{"action":"reply","reply_action":"approve","reply_text":"Ship it to main"}`
				return ChatMessage{Role: "assistant", ToolCalls: []ToolCall{tc}}

			case strings.Contains(userText, "approve the card") && last.Role == "tool":
				line := "Approved the card and told vlog to ship it to main."
				onDelta(line)
				return ChatMessage{Role: "assistant", Content: line}
			}
			return ChatMessage{Role: "assistant", Content: "ok"}
		},
	}

	brain := &Brain{
		Model:   model,
		Memory:  mem,
		Persona: pEng,
		Desk:    deskTools,
		Fleet:   fleetCoord,
	}

	ttsPipe := audio.NewSentenceTTSPipeline(audio.PipelineConfig{
		SampleRate: 16000,
		PlayLead:   4,
		Synth: func(_ context.Context, clause string, onPCM func([]byte)) error {
			b := []byte(clause)
			if len(b)%2 == 1 {
				b = append(b, ' ')
			}
			onPCM(b)
			return nil
		},
		NewPlayer: func(int) (audio.PCMPlayer, error) { return newMemPCMPlayer(), nil },
	})

	runTurnWithAudio := func(utterance string) TurnResult {
		sess := ttsPipe.StartStream(context.Background(), nil)
		res, err := brain.HandleStream(context.Background(), utterance, sess.PushToken, nil)
		if err != nil {
			t.Fatalf("HandleStream(%q): %v", utterance, err)
		}
		pcm, err := sess.CloseInput()
		if err != nil {
			t.Fatalf("TTS CloseInput(%q): %v", utterance, err)
		}
		if len(pcm) == 0 {
			t.Fatalf("expected non-empty synthesized PCM for %q", utterance)
		}
		return res
	}

	// Execute all 5 scenarios end-to-end!
	r1 := runTurnWithAudio("Hey, I'm feeling anxious again.")
	if len(r1.ToolsUsed) != 0 || !strings.Contains(r1.Spoken, "right here with you") {
		t.Fatalf("Turn 1 pure chat unexpected: %+v", r1)
	}

	r2 := runTurnWithAudio("Let's chill — open up some music at 45%.")
	if len(r2.ToolsUsed) != 3 {
		t.Fatalf("Turn 2 expected 3 direct desk tools, got %+v", r2)
	}
	st, _ := aud.Status()
	if !st.IsPlayingAudio || st.VolumePercent != 45 {
		t.Fatalf("speaker audio not verified playing at 45%%: %+v", st)
	}
	select {
	case lbl := <-timerFired:
		if lbl != "chill-break" {
			t.Fatalf("timer label = %q", lbl)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("chill-break timer did not fire")
	}

	r3 := runTurnWithAudio("Remember my exam is Friday, and check our Google TV notes.")
	if !strings.Contains(pEng.Dossier.FormatPrompt(), "Friday morning") || len(r3.ToolsUsed) != 2 {
		t.Fatalf("Turn 3 dossier/recall unexpected: %+v", r3)
	}

	r4 := runTurnWithAudio("Please build vlog as a multi-page site.")
	if len(r4.ToolsUsed) != 1 || r4.ToolsUsed[0] != "fleet_agents" {
		t.Fatalf("Turn 4 fleet spawn unexpected: %+v", r4)
	}

	_, err = cpMgr.PublishCard(context.Background(), control.WorkCard{
		AgentID:  "vlog",
		Kind:     control.CardReview,
		Headline: "vlog preview ready",
	})
	if err != nil {
		t.Fatal(err)
	}
	r5 := runTurnWithAudio("Awesome, approve the card and tell it to ship.")
	if len(r5.ToolsUsed) != 1 || r5.ToolsUsed[0] != "board_cards" {
		t.Fatalf("Turn 5 board_cards reply unexpected: %+v", r5)
	}

	// Confirm the fleet worker received both initial build + card approval!
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		wMu.Lock()
		n := len(workerPrompts)
		wMu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	wMu.Lock()
	defer wMu.Unlock()
	if len(workerPrompts) < 2 || !strings.Contains(workerPrompts[1], "Ship it to main") {
		t.Fatalf("worker prompts = %+v", workerPrompts)
	}
}

type fakeBrainWorker struct{ onStep func(string) }

func (w *fakeBrainWorker) PID() int { return 8800 }
func (w *fakeBrainWorker) Step(_ context.Context, p string, _ func(string)) (string, error) {
	if w.onStep != nil {
		w.onStep(p)
	}
	return "completed: " + p, nil
}
func (w *fakeBrainWorker) Interrupt() bool                     { return true }
func (w *fakeBrainWorker) Configure(control.ConfigPatch) error { return nil }
func (w *fakeBrainWorker) Close() error                        { return nil }

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
