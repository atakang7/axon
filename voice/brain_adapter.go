package voice

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/daemon/client"
	"github.com/atakang7/axon/v2/daemon/control"
	"github.com/atakang7/axon/v2/daemon/trust"
	"github.com/atakang7/axon/v2/internal/datadir"
	axon "github.com/atakang7/axon/v2/runtime"
	"github.com/atakang7/axon/v2/voice/audio"
	"github.com/atakang7/axon/v2/voice/brain"
	"github.com/atakang7/axon/v2/voice/desk"
	"github.com/atakang7/axon/v2/voice/persona"
	"github.com/atakang7/axon/v2/voice/tools"
)

// pcmPlayerBridge lends voicePlayer to audio.PCMPlayer.
type pcmPlayerBridge struct{ vp voicePlayer }

func (b pcmPlayerBridge) Write(pcm []byte)      { b.vp.write(pcm) }
func (b pcmPlayerBridge) End()                  { b.vp.end() }
func (b pcmPlayerBridge) Pause()                { b.vp.pause() }
func (b pcmPlayerBridge) Resume()               { b.vp.resume() }
func (b pcmPlayerBridge) Stop()                 { b.vp.stop() }
func (b pcmPlayerBridge) Level() float64        { return b.vp.level() }
func (b pcmPlayerBridge) Done() <-chan struct{} { return b.vp.done() }

// openRouterStreamToolModel implements brain.StreamModel against OpenRouter's
// streaming chat/completions endpoint with native tool-calling + provider speed
// routing + spend budget tracking.
type openRouterStreamToolModel struct {
	key string
}

func (m *openRouterStreamToolModel) StreamComplete(ctx context.Context, messages []brain.ChatMessage, tools []brain.ToolSpec, onTextDelta func(delta string)) (brain.ChatMessage, error) {
	board.measure(mindModel())
	order := board.order()
	provider := map[string]any{"sort": "latency"}
	if len(order) > 0 {
		provider["order"] = order
	}
	var outMsg brain.ChatMessage
	err := retryOnce(ctx, func() error {
		emittedAny := false
		msg, st, err := streamToolCallOnce(ctx, m.key, messages, tools, provider, func(d string) {
			emittedAny = true
			if onTextDelta != nil {
				onTextDelta(d)
			}
		})
		if errors.Is(err, errBudget) {
			return err
		}
		tag := ""
		for _, t := range order {
			if strings.EqualFold(strings.SplitN(t, "/", 2)[0], providerSlug(st.provider)) {
				tag = t
				break
			}
		}
		if tag != "" {
			board.record(tag, st.ttft, st.tps, err)
		}
		if err == nil && st.prompt > 0 {
			board.mu.Lock()
			board.Prompt += (float64(st.prompt) - board.Prompt) * 0.3
			board.mu.Unlock()
		}
		if err == nil {
			board.logLine(fmt.Sprintf("brain via %s: first token %.0f ms, %.0f tok/s, $%.6f", st.provider, st.ttft*1000, st.tps, st.cost))
			outMsg = msg
			return nil
		}
		// Never duplicate tokens into TTS if the stream broke mid-sentence.
		if emittedAny {
			outMsg = msg
			return nil
		}
		return err
	})
	return outMsg, err
}

type streamedToolAccum struct {
	Index int
	ID    string
	Name  string
	Args  strings.Builder
}

func streamToolCallOnce(
	ctx context.Context,
	key string,
	messages []brain.ChatMessage,
	tools []brain.ToolSpec,
	provider map[string]any,
	onTextDelta func(string),
) (brain.ChatMessage, streamStat, error) {
	if err := board.admit(ctx, false); err != nil {
		return brain.ChatMessage{}, streamStat{}, err
	}

	data, _ := json.Marshal(toolCallRequest(messages, tools, provider))
	start := time.Now()
	resp, err := openRouter(ctx, key, "chat/completions", "application/json", data)
	if err != nil {
		return brain.ChatMessage{}, streamStat{}, err
	}
	defer resp.Body.Close()

	s := toolCallStream{calls: map[int]*streamedToolAccum{}, onText: onTextDelta}
	if err := s.read(resp.Body); err != nil {
		return brain.ChatMessage{}, s.stat, err
	}
	if s.first.IsZero() {
		return brain.ChatMessage{}, s.stat, errors.New("empty response from " + mindModel())
	}
	s.stat.ttft = s.first.Sub(start).Seconds()
	if gen := time.Since(s.first).Seconds(); s.tokens > 1 && gen > 0.01 {
		s.stat.tps = float64(s.tokens-1) / gen
	} else {
		s.stat.tps = 1000
	}
	return s.message(), s.stat, nil
}

func toolCallRequest(messages []brain.ChatMessage, tools []brain.ToolSpec, provider map[string]any) map[string]any {
	mind := pickedAgent().Model
	maxTokens, temperature := maxOutTokens, 0.92
	if mind.MaxTokens > 0 {
		maxTokens = mind.MaxTokens
	}
	if mind.Temperature != nil {
		temperature = *mind.Temperature
	}
	req := map[string]any{
		"model":             mindModel(),
		"stream":            true,
		"max_tokens":        maxTokens,
		"messages":          wireMessages(messages),
		"temperature":       temperature,
		"presence_penalty":  0.35,
		"frequency_penalty": 0.25,
		"reasoning":         map[string]any{"enabled": false},
		"provider":          provider,
		"usage":             map[string]any{"include": true},
	}
	if len(tools) > 0 {
		req["tools"] = tools
		req["tool_choice"] = "auto"
	}
	return req
}

func wireMessages(messages []brain.ChatMessage) []map[string]any {
	wire := make([]map[string]any, 0, len(messages))
	for _, msg := range messages {
		wm := map[string]any{"role": msg.Role}
		if msg.Content != "" || msg.Role != "assistant" || len(msg.ToolCalls) == 0 {
			wm["content"] = msg.Content
		}
		if len(msg.ToolCalls) > 0 {
			wm["tool_calls"] = msg.ToolCalls
		}
		if msg.ToolCallID != "" {
			wm["tool_call_id"] = msg.ToolCallID
		}
		wire = append(wire, wm)
	}
	return wire
}

// toolCallEvent is one server-sent event of a streamed completion.
type toolCallEvent struct {
	Provider string `json:"provider"`
	Choices  []struct {
		Delta struct {
			Content   string          `json:"content"`
			ToolCalls []toolCallDelta `json:"tool_calls"`
		} `json:"delta"`
	} `json:"choices"`
	Usage *struct {
		Prompt     int     `json:"prompt_tokens"`
		Completion int     `json:"completion_tokens"`
		Cost       float64 `json:"cost"`
	} `json:"usage"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

type toolCallDelta struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// toolCallStream gathers the events of one completion into a message.
type toolCallStream struct {
	content strings.Builder
	calls   map[int]*streamedToolAccum
	first   time.Time // when the first text or tool call arrived
	tokens  int
	stat    streamStat
	onText  func(string)
}

func (s *toolCallStream) read(body io.Reader) error {
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line, ok := bytes.CutPrefix(sc.Bytes(), []byte("data: "))
		if !ok || bytes.Equal(line, []byte("[DONE]")) {
			continue
		}
		var ev toolCallEvent
		if json.Unmarshal(line, &ev) != nil {
			continue
		}
		if ev.Error != nil {
			return errors.New(ev.Error.Message)
		}
		s.add(ev)
	}
	board.cost(s.stat.cost)
	return sc.Err()
}

func (s *toolCallStream) add(ev toolCallEvent) {
	if ev.Provider != "" {
		s.stat.provider = ev.Provider
	}
	if ev.Usage != nil {
		s.tokens, s.stat.cost, s.stat.prompt = ev.Usage.Completion, ev.Usage.Cost, ev.Usage.Prompt
	}
	if len(ev.Choices) == 0 {
		return
	}
	d := ev.Choices[0].Delta
	if s.first.IsZero() && (d.Content != "" || len(d.ToolCalls) > 0) {
		s.first = time.Now()
	}
	if d.Content != "" {
		s.content.WriteString(d.Content)
		if s.onText != nil {
			s.onText(d.Content)
		}
	}
	for _, tc := range d.ToolCalls {
		acc, exists := s.calls[tc.Index]
		if !exists {
			acc = &streamedToolAccum{Index: tc.Index}
			s.calls[tc.Index] = acc
		}
		if tc.ID != "" {
			acc.ID = tc.ID
		}
		acc.Name += tc.Function.Name
		acc.Args.WriteString(tc.Function.Arguments)
	}
}

func (s *toolCallStream) message() brain.ChatMessage {
	out := brain.ChatMessage{Role: "assistant", Content: s.content.String()}
	for _, idx := range slices.Sorted(maps.Keys(s.calls)) {
		acc := s.calls[idx]
		tc := brain.ToolCall{ID: acc.ID, Type: "function"}
		if tc.ID == "" {
			tc.ID = fmt.Sprintf("call_%d", idx)
		}
		tc.Function.Name = acc.Name
		tc.Function.Arguments = acc.Args.String()
		out.ToolCalls = append(out.ToolCalls, tc)
	}
	return out
}

// openRouterVisionChecker lets Voice inspect captured desktop screenshots using
// live verified multimodal models on OpenRouter with automatic fallback.
func openRouterVisionChecker(key string) desk.VisionChecker {
	return func(ctx context.Context, pngPath, question string) (string, error) {
		imgBytes, err := os.ReadFile(pngPath)
		if err != nil {
			return "", err
		}
		dataURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(imgBytes)
		candidates := []string{
			"deepseek/deepseek-v4.1-flash-1214",
			"google/gemini-helium",
			"nvidia/nemotron-3.5-super-vl:free",
		}
		if custom := strings.TrimSpace(os.Getenv("AXON_VOICE_VISION_MODEL")); custom != "" {
			candidates = append([]string{custom}, candidates...)
		}
		var lastErr error
		for _, visionModel := range candidates {
			payload, _ := json.Marshal(map[string]any{
				"model":      visionModel,
				"max_tokens": 450,
				"messages": []map[string]any{
					{
						"role": "user",
						"content": []map[string]any{
							{"type": "text", "text": question},
							{"type": "image_url", "image_url": map[string]string{"url": dataURI}},
						},
					},
				},
			})
			vctx, cancel := context.WithTimeout(ctx, 12*time.Second)
			resp, err := openRouter(vctx, key, "chat/completions", "application/json", payload)
			if err != nil {
				cancel()
				lastErr = err
				continue
			}
			var out struct {
				Choices []struct {
					Message struct {
						Content string `json:"content"`
					} `json:"message"`
				} `json:"choices"`
			}
			derr := json.NewDecoder(resp.Body).Decode(&out)
			resp.Body.Close()
			cancel()
			if derr != nil || len(out.Choices) == 0 || strings.TrimSpace(out.Choices[0].Message.Content) == "" {
				lastErr = errors.New("empty vision response from " + visionModel)
				continue
			}
			return strings.TrimSpace(out.Choices[0].Message.Content), nil
		}
		return "", lastErr
	}
}

// ensureBrain lazily initializes the loosely coupled v2 Personal Assistant stack
// (Persona + Desk + Fleet + Streaming Brain + WAL Spool + SentenceTTSPipeline).
func (j *voiceHub) ensureBrain(newPl func(rate int) (voicePlayer, error)) (*brain.Brain, *audio.SentenceTTSPipeline, *audio.WALSpool) {
	j.mu.Lock()
	defer j.mu.Unlock()

	if j.spool == nil {
		j.spool = audio.NewWALSpool(datadir.Voice())
	}
	if j.personaEng == nil {
		j.personaEng = persona.Open(datadir.Voice(), userName())
	}
	if j.mem == nil {
		j.mem = brain.LoadCompanionMemory(datadir.Voice())
	}
	if j.deskTools == nil {
		j.deskTools = desk.NewDefaultToolset(&desk.RemoteHelper{
			BaseURL: trust.URL(client.LocalAddr()),
			HTTP:    helperRoad(),
			Later: func(receipt string) {
				if j.ctl != nil {
					j.ctl.post(vevent{kind: evSpeak, text: receipt})
				}
			},
		}, func(label string, d time.Duration) {
			if j.ctl != nil {
				j.ctl.post(vevent{
					kind: evSpeak,
					text: timerLine(label),
				})
			}
		}, openRouterVisionChecker(j.key))
		j.deskTools.Timers = &desk.RemoteTimers{
			BaseURL:  trust.URL(client.LocalAddr()),
			HTTP:     voiceRoad(),
			Fallback: j.deskTools.Timers,
		}
	}
	if j.fleetCoord == nil {
		j.fleetCoord = &tools.Coordinator{
			Local: localControlClient(),
			Resolve: func(machine string) (control.ControlPlane, string) {
				envs := liveEnvironments()
				return controlClientFor(envs, machine)
			},
			Sessions: tools.NewSessionBridge(trust.URL(client.LocalAddr()), voiceRoad(), datadir.Voice()),
		}
	}
	if j.brain == nil {
		j.brain = &brain.Brain{
			Model:   &openRouterStreamToolModel{key: j.key},
			Memory:  j.mem,
			Persona: j.personaEng,
			Desk:    j.deskTools,
			Fleet:   j.fleetCoord,
			Agent:   pickedAgent,
			GetPrefs: func() brain.VoicePrefs {
				p := loadVoicePrefs()
				return brain.VoicePrefs{NotificationsMuted: p.NotificationsMuted, Style: p.Style}
			},
			SavePrefs: func(vp brain.VoicePrefs) {
				p := loadVoicePrefs() // the picked agent stays
				p.NotificationsMuted, p.Style = vp.NotificationsMuted, vp.Style
				if err := saveVoicePrefs(p); err != nil {
					fmt.Printf("axon voice: your voice settings were not saved: %v\n", err)
				}
			},
			OnFoldReady: j.maybeFoldAsync,
			TraceSettings: func() axon.Settings {
				if s, err := axon.Load(); err == nil {
					return s
				}
				return axon.DefaultSettings()
			},
		}
	}
	if j.ttsPipe == nil && newPl != nil {
		j.ttsPipe = audio.NewSentenceTTSPipeline(audio.PipelineConfig{
			SampleRate: voiceSpeakRate,
			PlayLead:   playLead,
			Prefetch:   2,
			CacheSize:  64,
			CacheSalt:  voiceSpeakModel + ":" + voiceIDRef(),
			Synth: func(ctx context.Context, clause string, onPCM func([]byte)) error {
				return speakStream(ctx, j.key, clause, onPCM)
			},
			NewPlayer: func(rate int) (audio.PCMPlayer, error) {
				vp, err := newPl(rate)
				if err != nil {
					return nil, err
				}
				return pcmPlayerBridge{vp: vp}, nil
			},
		})
	}
	return j.brain, j.ttsPipe, j.spool
}

// runStreamingTurn executes one full user utterance through the v2 StreamingBrain
// directly into SentenceTTSPipeline so Clause 1 starts playing while Clause 2 is
// still streaming from the LLM.
func (j *voiceHub) runStreamingTurn(
	ctx context.Context,
	said string,
	newPl func(rate int) (voicePlayer, error),
	onPlayerStart func(voicePlayer),
) ([]byte, error) {
	brain, pipe, _ := j.ensureBrain(newPl)
	sess := pipe.StartStream(ctx, func(pl audio.PCMPlayer) {
		if b, ok := pl.(pcmPlayerBridge); ok && onPlayerStart != nil {
			onPlayerStart(b.vp)
		}
	})
	go func() {
		<-ctx.Done()
		sess.Abort()
	}()

	res, err := brain.HandleStream(ctx, said, sess.PushToken, func(toolName string) {
		if toolName != "" {
			log.Printf("axon voice: tool -> %s", toolName)
			hudShow(hudWork, 0)
		}
	})
	if err != nil {
		sess.Abort()
		saveFailedTranscript(said, err)
		return nil, err
	}
	log.Printf("axon voice: heard %q -> tools=%v spoken_len=%d", clip(said), res.ToolsUsed, len(res.Spoken))
	pcm, ttsErr := sess.CloseInput()
	if ttsErr != nil {
		return pcm, ttsErr
	}
	return pcm, nil
}
