package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/audio"
	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/desk"
	"github.com/atakang7/axon/v2/internal/fleet"
	"github.com/atakang7/axon/v2/internal/persona"
	"github.com/atakang7/axon/v2/internal/tool"
	"github.com/atakang7/axon/v2/internal/voice"
)

// pcmPlayerBridge adapts cmd/axon's unexported voicePlayer to audio.PCMPlayer.
type pcmPlayerBridge struct{ vp voicePlayer }

func (b pcmPlayerBridge) Write(pcm []byte)      { b.vp.write(pcm) }
func (b pcmPlayerBridge) End()                  { b.vp.end() }
func (b pcmPlayerBridge) Pause()                { b.vp.pause() }
func (b pcmPlayerBridge) Resume()               { b.vp.resume() }
func (b pcmPlayerBridge) Stop()                 { b.vp.stop() }
func (b pcmPlayerBridge) Level() float64        { return b.vp.level() }
func (b pcmPlayerBridge) Done() <-chan struct{} { return b.vp.done() }

// openRouterStreamToolModel implements voice.StreamModel against OpenRouter's
// streaming chat/completions endpoint with native tool-calling + provider speed
// routing + spend budget tracking.
type openRouterStreamToolModel struct {
	key string
}

func (m *openRouterStreamToolModel) StreamComplete(ctx context.Context, messages []voice.ChatMessage, tools []tool.Def, onTextDelta func(delta string)) (voice.ChatMessage, error) {
	order := board.order()
	provider := map[string]any{"sort": "latency"}
	if len(order) > 0 {
		provider["order"] = order
	}
	var outMsg voice.ChatMessage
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
	messages []voice.ChatMessage,
	tools []tool.Def,
	provider map[string]any,
	onTextDelta func(string),
) (voice.ChatMessage, streamStat, error) {
	var st streamStat
	if err := board.admit(ctx, false); err != nil {
		return voice.ChatMessage{}, st, err
	}

	wireMsgs := make([]map[string]any, 0, len(messages))
	for _, msg := range messages {
		wm := map[string]any{"role": msg.Role}
		if msg.Content != "" || (msg.Role != "assistant" || len(msg.ToolCalls) == 0) {
			wm["content"] = msg.Content
		}
		if len(msg.ToolCalls) > 0 {
			wm["tool_calls"] = msg.ToolCalls
		}
		if msg.ToolCallID != "" {
			wm["tool_call_id"] = msg.ToolCallID
		}
		wireMsgs = append(wireMsgs, wm)
	}

	req := map[string]any{
		"model":             voiceRouteModel,
		"stream":            true,
		"max_tokens":        maxOutTokens,
		"messages":          wireMsgs,
		"temperature":       0.92,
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

	data, _ := json.Marshal(req)
	start := time.Now()
	resp, err := openRouter(ctx, key, "chat/completions", "application/json", data)
	if err != nil {
		return voice.ChatMessage{}, st, err
	}
	defer resp.Body.Close()

	var content strings.Builder
	tcMap := map[int]*streamedToolAccum{}
	var first time.Time
	tokens := 0

	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line, ok := bytes.CutPrefix(sc.Bytes(), []byte("data: "))
		if !ok || bytes.Equal(line, []byte("[DONE]")) {
			continue
		}
		var ev struct {
			Provider string `json:"provider"`
			Choices  []struct {
				Delta struct {
					Content   string `json:"content"`
					ToolCalls []struct {
						Index    int    `json:"index"`
						ID       string `json:"id"`
						Type     string `json:"type"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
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
		if json.Unmarshal(line, &ev) != nil {
			continue
		}
		if ev.Error != nil {
			return voice.ChatMessage{}, st, errors.New(ev.Error.Message)
		}
		if ev.Provider != "" {
			st.provider = ev.Provider
		}
		if len(ev.Choices) > 0 {
			d := ev.Choices[0].Delta
			if d.Content != "" {
				if first.IsZero() {
					first = time.Now()
				}
				content.WriteString(d.Content)
				if onTextDelta != nil {
					onTextDelta(d.Content)
				}
			}
			for _, tc := range d.ToolCalls {
				if first.IsZero() {
					first = time.Now()
				}
				acc, exists := tcMap[tc.Index]
				if !exists {
					acc = &streamedToolAccum{Index: tc.Index}
					tcMap[tc.Index] = acc
				}
				if tc.ID != "" {
					acc.ID = tc.ID
				}
				if tc.Function.Name != "" {
					acc.Name += tc.Function.Name
				}
				if tc.Function.Arguments != "" {
					acc.Args.WriteString(tc.Function.Arguments)
				}
			}
		}
		if ev.Usage != nil {
			tokens, st.cost, st.prompt = ev.Usage.Completion, ev.Usage.Cost, ev.Usage.Prompt
		}
	}
	board.cost(st.cost)
	if err := sc.Err(); err != nil {
		return voice.ChatMessage{}, st, err
	}
	if first.IsZero() {
		return voice.ChatMessage{}, st, errors.New("empty response from " + voiceRouteModel)
	}
	st.ttft = first.Sub(start).Seconds()
	if gen := time.Since(first).Seconds(); tokens > 1 && gen > 0.01 {
		st.tps = float64(tokens-1) / gen
	} else {
		st.tps = 1000
	}

	out := voice.ChatMessage{
		Role:    "assistant",
		Content: content.String(),
	}
	if len(tcMap) > 0 {
		indices := make([]int, 0, len(tcMap))
		for idx := range tcMap {
			indices = append(indices, idx)
		}
		sort.Ints(indices)
		for _, idx := range indices {
			acc := tcMap[idx]
			id := acc.ID
			if id == "" {
				id = fmt.Sprintf("call_%d", idx)
			}
			var tc voice.ToolCall
			tc.ID = id
			tc.Type = "function"
			tc.Function.Name = acc.Name
			tc.Function.Arguments = acc.Args.String()
			out.ToolCalls = append(out.ToolCalls, tc)
		}
	}
	return out, st, nil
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
func (j *voiceHub) ensureBrain(newPl func(rate int) (voicePlayer, error)) (*voice.Brain, *audio.SentenceTTSPipeline, *audio.WALSpool) {
	j.mu.Lock()
	defer j.mu.Unlock()

	if j.spool == nil {
		j.spool = audio.NewWALSpool(voiceDir())
	}
	if j.personaEng == nil {
		j.personaEng = persona.Open(known(), voiceDir(), userName(), localProjects)
	}
	if j.mem == nil {
		j.mem = voice.LoadCompanionMemory(known(), voiceDir())
	}
	if j.deskTools == nil {
		j.deskTools = desk.NewDefaultToolset(openRouterVisionChecker(j.key))
		j.deskTools.Reach = j.reachFrom
		if j.ctl != nil && desk.HasDesktop() { // the voice at the computer
			j.deskTools.ConnectPhone = j.connectPhone
			j.deskTools.ConnectComputer = j.connectComputer
		}
	}
	if j.fleetCoord == nil {
		sessions := fleet.NewSessionBridge(voiceDir(), localProjects)
		sessions.Alive = pidAlive
		local := localControlClient()
		j.fleetCoord = &fleet.Coordinator{
			Local:    local,
			Feedback: localFeedback(),
			Resolve: func(machine string) (control.ControlPlane, string) {
				return machineNamed(local, machine)
			},
			Sessions: sessions,
		}
	}
	if j.brain == nil {
		j.brain = &voice.Brain{
			Model:   &openRouterStreamToolModel{key: j.key},
			Memory:  j.mem,
			Persona: j.personaEng,
			Desk:    j.deskTools,
			Fleet:   j.fleetCoord,
			StylePrompt: func(vp voice.VoicePrefs) string {
				return voicePersonaText(voicePrefs{NotificationsMuted: vp.NotificationsMuted, Style: vp.Style})
			},
			GetPrefs: func() voice.VoicePrefs {
				p := loadVoicePrefs()
				return voice.VoicePrefs{NotificationsMuted: p.NotificationsMuted, Style: p.Style}
			},
			SavePrefs: func(vp voice.VoicePrefs) {
				saveVoicePrefs(voicePrefs{NotificationsMuted: vp.NotificationsMuted, Style: vp.Style})
			},
			OnFoldReady: j.maybeFoldAsync,
			InFront:     j.inFront,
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
			fmt.Printf("voice tool -> %s\n", toolName)
			hudShow(hudWork, 0)
		}
	})
	if err != nil {
		sess.Abort()
		saveFailedTranscript(said, err)
		if len(res.ToolsUsed) > 0 {
			return nil, &halfDone{err}
		}
		return nil, err
	}
	fmt.Printf("heard %q -> tools=%v spoken_len=%d\n", clip(said), res.ToolsUsed, len(res.Spoken))
	pcm, ttsErr := sess.CloseInput()
	if ttsErr != nil {
		return pcm, &unspokenError{text: res.Spoken, err: ttsErr}
	}
	return pcm, nil
}

// unspokenError means the turn is done and only the voice failed: what was
// asked for must not be done again.
type unspokenError struct {
	text string
	err  error
}

func (e *unspokenError) Error() string { return "answer not spoken: " + e.err.Error() }
func (e *unspokenError) Unwrap() error { return e.err }
