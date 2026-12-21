package voice

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/netx"
	"github.com/atakang7/axon/v2/plug/openrouter"
)

var speakerTag = regexp.MustCompile(`<\|[^|]*\|>|\[[^\]]*\]`)

// Persona defines how axon voice speaks aloud.
const Persona = `How axon voice speaks (every "say"):
- Calm, dry-witted, quietly confident chief-of-staff who knows every agent's work. Never chatty, never servile, no "certainly" or "great question".
- Extremely short: 2 to 12 words. One beat.
- Same language as the user (Turkish or English).
- Lead with tone tags in square brackets that the voice engine performs and never reads, e.g. [calm], [amused], [dry], [softly], [satisfied], [concerned]. One or two tags where tone shifts.
- Only what matters: the outcome, or the one decision the user must make. No code, paths, or lists unless that single fact is the point.
- Silence is often right: return an empty say when a dispatch simply goes through.`

// Assistant is the brain of `axon voice`: STT -> Fleet Action Planner ->
// Action Executor -> Streaming TTS, wired to OpenRouter + netx + FleetRegistry.
type Assistant struct {
	Cfg      Config
	Registry *FleetRegistry
	Board    *SpeedBoard
	HTTP     *http.Client

	mu       sync.Mutex
	talk     []string
	talkInit bool
}

// NewAssistant constructs an Assistant with defaults and warm HTTP/2 transport.
func NewAssistant(cfg Config, reg *FleetRegistry) *Assistant {
	cfg = cfg.WithDefaults()
	hc := cfg.HTTP
	if hc == nil {
		hc = netx.NewClient(netx.Options{
			Transport: &http.Transport{
				MaxIdleConnsPerHost: 4,
				IdleConnTimeout:     90 * time.Second,
				ForceAttemptHTTP2:   true,
			},
		})
	}
	return &Assistant{
		Cfg:      cfg,
		Registry: reg,
		Board:    NewSpeedBoard(cfg.DataDir, cfg.DailyUSD, cfg.MaxPerMinute, cfg.MaxPerDay),
		HTTP:     hc,
	}
}

// WarmHTTP opens the TLS/HTTP2 connection to the provider early.
func (a *Assistant) WarmHTTP(ctx context.Context) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, strings.TrimRight(a.Cfg.BaseURL, "/")+"/models", nil)
	if err != nil {
		return
	}
	if resp, err := a.HTTP.Do(req); err == nil {
		resp.Body.Close()
	}
}

type httpStatusErr struct {
	code  int
	body  string
	after time.Duration
}

func (e *httpStatusErr) Error() string {
	if e.code == 429 {
		return fmt.Sprintf("openrouter quota: retry after %s", e.after)
	}
	return fmt.Sprintf("openrouter %d: %s", e.code, e.body)
}

func readStatusErr(resp *http.Response) error {
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	e := &httpStatusErr{code: resp.StatusCode, body: string(msg)}
	if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil {
		e.after = time.Duration(s) * time.Second
	}
	return e
}

func retryOnce(ctx context.Context, fn func() error) error {
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		err = fn()
		if err == nil || ctx.Err() != nil || attempt == 2 {
			return err
		}
		wait := time.Duration(250*(attempt+1)) * time.Millisecond
		var he *httpStatusErr
		if errors.As(err, &he) {
			switch {
			case he.code == 429 && he.after > 0:
				wait = he.after
			case he.code < 500 && he.code != 429:
				return err
			}
		}
		if dl, ok := ctx.Deadline(); ok && time.Until(dl) < wait+time.Second {
			return err
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return err
		}
	}
	return err
}

func (a *Assistant) post(ctx context.Context, path, contentType string, body []byte) (*http.Response, error) {
	url := strings.TrimRight(a.Cfg.BaseURL, "/") + "/" + strings.TrimLeft(path, "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if a.Cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+a.Cfg.APIKey)
	}
	req.Header.Set("Content-Type", contentType)
	openrouter.SetAttribution(req.Header, a.Cfg.AppName, a.Cfg.Referer)
	resp, err := a.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		return nil, readStatusErr(resp)
	}
	return resp, nil
}

func paidSibling(model string) (string, bool) {
	if base, ok := strings.CutSuffix(model, ":free"); ok && base != "" {
		return base, true
	}
	return "", false
}

// Transcribe converts WAV audio bytes into clean text via OpenRouter STT,
// falling back from a ":free" variant to its paid sibling on failure.
func (a *Assistant) Transcribe(ctx context.Context, wav []byte) (string, error) {
	run := func(model string) (string, error) {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		_ = mw.WriteField("model", model)
		fw, _ := mw.CreateFormFile("file", "clip.wav")
		_, _ = fw.Write(wav)
		_ = mw.Close()

		var text string
		err := retryOnce(ctx, func() error {
			resp, err := a.post(ctx, "audio/transcriptions", mw.FormDataContentType(), body.Bytes())
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			var out struct {
				Text string `json:"text"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
				return err
			}
			text = strings.TrimSpace(speakerTag.ReplaceAllString(out.Text, ""))
			return nil
		})
		return text, err
	}
	text, err := run(a.Cfg.STTModel)
	if err != nil && ctx.Err() == nil {
		if paid, ok := paidSibling(a.Cfg.STTModel); ok {
			return run(paid)
		}
	}
	return text, err
}

// SpeakStream synthesizes text into 16-bit mono PCM chunks via OpenRouter TTS.
// Retries once if a transient error occurs before the first audio byte arrives,
// and falls back from a ":free" variant to its paid sibling on failure.
func (a *Assistant) SpeakStream(ctx context.Context, text string, out func([]byte)) error {
	run := func(model string) error {
		payload, _ := json.Marshal(map[string]string{
			"model":           model,
			"voice":           a.Cfg.VoiceID,
			"input":           text,
			"response_format": "pcm",
		})
		got := false
		attempt := func() error {
			resp, err := a.post(ctx, "audio/speech", "application/json", payload)
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			buf := make([]byte, 8192)
			var odd []byte
			for {
				n, err := resp.Body.Read(buf)
				if n > 0 {
					chunk := append(odd, buf[:n]...)
					even := len(chunk) &^ 1
					odd = append([]byte(nil), chunk[even:]...)
					if even > 0 {
						got = true
						out(append([]byte(nil), chunk[:even]...))
					}
				}
				if err == io.EOF {
					return nil
				}
				if err != nil {
					return err
				}
			}
		}
		return retryOnce(ctx, func() error {
			if got {
				return errors.New("voice: stream interrupted mid-audio")
			}
			return attempt()
		})
	}
	err := run(a.Cfg.TTSModel)
	if err != nil && ctx.Err() == nil {
		if paid, ok := paidSibling(a.Cfg.TTSModel); ok {
			return run(paid)
		}
	}
	return err
}

func (a *Assistant) loadTalkLocked() {
	if a.talkInit {
		return
	}
	a.talkInit = true
	if a.Cfg.DataDir == "" {
		return
	}
	if data, err := os.ReadFile(filepath.Join(a.Cfg.DataDir, "conversation.json")); err == nil {
		_ = json.Unmarshal(data, &a.talk)
	}
}

// Remember appends one line to the rolling voice conversation history.
func (a *Assistant) Remember(line string) {
	line = strings.TrimSpace(line)
	if line == "" {
		return
	}
	if len(line) > DefaultMaxSaidChars {
		line = line[:DefaultMaxSaidChars]
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.loadTalkLocked()
	a.talk = append(a.talk, time.Now().Format("15:04 ")+line)
	if len(a.talk) > 40 {
		a.talk = a.talk[len(a.talk)-40:]
	}
	if a.Cfg.DataDir != "" {
		if data, err := json.Marshal(a.talk); err == nil {
			_ = WriteAtomic(filepath.Join(a.Cfg.DataDir, "conversation.json"), data)
		}
	}
}

func (a *Assistant) conversationBlock() string {
	a.mu.Lock()
	a.loadTalkLocked()
	lines := append([]string(nil), a.talk...)
	a.mu.Unlock()
	if len(lines) == 0 {
		return "Conversation so far: none yet.\n\n"
	}
	return "Conversation so far, oldest first:\n" + strings.Join(lines, "\n") + "\n\n"
}

func (a *Assistant) chat(ctx context.Context, prompt string) (string, error) {
	if a.Board != nil {
		if err := a.Board.Allow(time.Now()); err != nil {
			return "", err
		}
	}
	reqBody := map[string]any{
		"model":      a.Cfg.AssistantModel,
		"max_tokens": DefaultMaxOutTokens,
		"messages": []map[string]string{
			{"role": "user", "content": prompt},
		},
	}
	if a.Cfg.SpeedRanking && a.Board != nil {
		if top := a.Board.TopProviders(3); len(top) > 0 {
			reqBody["provider"] = map[string]any{"order": top, "allow_fallbacks": true}
		}
	}
	rawBody, _ := json.Marshal(reqBody)
	start := time.Now()
	var reply string
	err := retryOnce(ctx, func() error {
		resp, err := a.post(ctx, "chat/completions", "application/json", rawBody)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		var out struct {
			Provider string `json:"provider"`
			Choices  []struct {
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
			} `json:"choices"`
			Usage struct {
				CompletionTokens int     `json:"completion_tokens"`
				Cost             float64 `json:"cost"`
			} `json:"usage"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			return err
		}
		if len(out.Choices) == 0 {
			return errors.New("voice: empty assistant response")
		}
		reply = out.Choices[0].Message.Content
		if a.Board != nil {
			dur := time.Since(start).Seconds()
			tps := 0.0
			if dur > 0 && out.Usage.CompletionTokens > 0 {
				tps = float64(out.Usage.CompletionTokens) / dur
			}
			a.Board.Record(out.Provider, dur, tps, out.Usage.Cost, time.Now())
		}
		return nil
	})
	return reply, err
}

func extractJSONObject(s string) string {
	if i, j := strings.Index(s, "{"), strings.LastIndex(s, "}"); i >= 0 && j > i {
		return s[i : j+1]
	}
	return s
}

// HandleUtterance plans and executes management actions for one spoken user
// utterance, returning the concise line to speak aloud (if any) and the
// executed AssistantPlan.
func (a *Assistant) HandleUtterance(ctx context.Context, said string) (string, AssistantPlan, error) {
	said = strings.TrimSpace(said)
	if len(said) > DefaultMaxSaidChars {
		said = said[:DefaultMaxSaidChars]
	}
	var cards []AgentCard
	fleetText := "(no live agents)\n"
	if a.Registry != nil {
		cards = a.Registry.Snapshot(ctx)
		fleetText = a.Registry.FormatPrompt(cards)
	}

	prompt := "You are Axon Voice, the user's chief-of-staff managing their entire fleet of Axon coding agents across local and Tailscale machines.\n" +
		a.conversationBlock() +
		"The user said (Turkish or English): " + strconv.Quote(said) + "\n\n" +
		"Live Agent Fleet:\n" + fleetText + "\n" +
		"Decide which management actions to take. Reply with JSON ONLY:\n" +
		`{"actions":[{"type":"dispatch|broadcast|spawn|status|interrupt|stop|decide|focus|answer","target":"<agent id or name or filter>","request":"<instruction>","queue_mode":"wait|interrupt","machine":"<host>","project":"<repo>","role":"<specialty>","approve":true}],"focus":"<agent id to pin, optional>","say":"<short spoken line or empty>"}` +
		"\n\n" + Persona

	raw, err := a.chat(ctx, prompt)
	if err != nil {
		return "", AssistantPlan{}, err
	}
	var plan AssistantPlan
	if err := json.Unmarshal([]byte(extractJSONObject(raw)), &plan); err != nil {
		return "", AssistantPlan{}, fmt.Errorf("voice: unreadable plan: %s", raw)
	}
	// Support legacy single-target response shape seamlessly.
	if len(plan.Actions) == 0 && plan.Target != "" && plan.Target != "0" {
		plan.Actions = []Action{{Type: "dispatch", Target: plan.Target, Request: plan.Request}}
	}

	a.Remember("User: " + said)
	if err := a.executePlan(ctx, cards, &plan); err != nil {
		return "", plan, err
	}
	if plan.Say != "" {
		a.Remember("Axon: " + plan.Say)
	}
	return plan.Say, plan, nil
}

func (a *Assistant) executePlan(ctx context.Context, cards []AgentCard, plan *AssistantPlan) error {
	if a.Registry == nil {
		return nil
	}
	if plan.Focus != "" {
		if card, ok := a.Registry.Resolve(cards, plan.Focus); ok {
			a.Registry.SetFocus(card.ID)
		}
	}
	for _, act := range plan.Actions {
		switch strings.ToLower(act.Type) {
		case "dispatch":
			card, ok := a.Registry.Resolve(cards, act.Target)
			if !ok && a.Registry.Focus() != "" {
				card, ok = a.Registry.Resolve(cards, a.Registry.Focus())
			}
			if !ok {
				return fmt.Errorf("%w: %q", ErrAgentNotFound, act.Target)
			}
			a.Registry.SetFocus(card.ID)
			_, err := a.Registry.Send(ctx, card, VoiceCommand{
				Type:      CmdDispatch,
				Text:      act.Request,
				QueueMode: act.QueueMode,
			})
			if err != nil {
				return err
			}
		case "broadcast":
			filter := strings.ToLower(strings.TrimSpace(act.Target))
			for _, card := range cards {
				if filter == "" || filter == "all" || strings.EqualFold(card.Machine, filter) || strings.EqualFold(card.Project, filter) {
					_, _ = a.Registry.Send(ctx, card, VoiceCommand{
						Type:      CmdDispatch,
						Text:      act.Request,
						QueueMode: act.QueueMode,
					})
				}
			}
		case "interrupt":
			if card, ok := a.Registry.Resolve(cards, act.Target); ok {
				_, err := a.Registry.Send(ctx, card, VoiceCommand{Type: CmdInterrupt})
				if err != nil {
					return err
				}
			}
		case "stop":
			if card, ok := a.Registry.Resolve(cards, act.Target); ok {
				_, err := a.Registry.Send(ctx, card, VoiceCommand{Type: CmdStop})
				if err != nil {
					return err
				}
			}
		case "decide":
			card, ok := a.Registry.Resolve(cards, act.Target)
			if !ok && a.Registry.Focus() != "" {
				card, ok = a.Registry.Resolve(cards, a.Registry.Focus())
			}
			if !ok {
				return fmt.Errorf("%w: %q", ErrAgentNotFound, act.Target)
			}
			_, err := a.Registry.Send(ctx, card, VoiceCommand{
				Type:    CmdDecide,
				Approve: act.Approve,
				Text:    act.Note,
			})
			if err != nil {
				return err
			}
		case "spawn":
			card, err := a.Registry.Spawn(ctx, SpawnRequest{
				Machine: act.Machine,
				Project: act.Project,
				Role:    act.Role,
				Model:   act.Model,
				Prompt:  act.Request,
			})
			if err != nil {
				return err
			}
			if card.ID != "" {
				a.Registry.SetFocus(card.ID)
			}
		case "focus":
			if card, ok := a.Registry.Resolve(cards, act.Target); ok {
				a.Registry.SetFocus(card.ID)
			}
		case "status", "answer", "":
			// Answered directly via plan.Say.
		}
	}
	return nil
}
