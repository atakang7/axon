package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	axon "github.com/atakang7/axon/v2"
	"github.com/atakang7/axon/v2/internal/audio"
	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/desk"
	"github.com/atakang7/axon/v2/internal/fleet"
	"github.com/atakang7/axon/v2/internal/persona"
	"github.com/atakang7/axon/v2/internal/voice"
	"github.com/atakang7/axon/v2/plug/openrouter"
)

// axon voice: a voice front for the axons running on this machine. Hold
// Right Ctrl to talk; the clip is transcribed, a small model picks the axon it
// is for, the request goes into that axon's inbox (voice_inbox.go) and its
// answer comes back spoken.

const (
	voiceHearModel   = "fish-audio/transcribe-2-pro:free"
	voiceRouteModel  = "deepseek/deepseek-v4.1-flash-1214"
	voiceSpeakModel  = "fish-audio/s3-pro:free"
	voiceSpeakRate   = 44100
	voiceDefaultID   = "933563129e564b19a115bedd57b7406a" // Fish library "Sarah", a soft female voice; AXON_VOICE_ID overrides
	voiceCaptureRate = 16000
)

func openRouterKey() string {
	if f, err := os.Open(axon.EnvPath()); err == nil {
		defer f.Close()
		s := bufio.NewScanner(f)
		for s.Scan() {
			k, v, ok := strings.Cut(strings.TrimSpace(s.Text()), "=")
			if ok && strings.TrimSpace(k) == "OPENROUTER_API_KEY" {
				return strings.Trim(strings.TrimSpace(v), `"'`)
			}
		}
	}
	return axon.String("OPENROUTER_API_KEY")
}

func localControlClient() *control.HTTPClient {
	return &control.HTTPClient{BaseURL: fmt.Sprintf("http://127.0.0.1:%d", axon.EnvPort)}
}

func controlClientFor(envs []voiceEnv, machine string) (*control.HTTPClient, string) {
	for _, e := range envs {
		if machine != "" && strings.EqualFold(e.Name, machine) {
			return &control.HTTPClient{BaseURL: "http://" + e.Addr}, e.Name
		}
	}
	if len(envs) > 0 && machine == "" {
		return &control.HTTPClient{BaseURL: "http://" + envs[0].Addr}, envs[0].Name
	}
	return localControlClient(), "local"
}

// liveAxons fetches live WHO/WHAT/HOW/WHY agent telemetry from the native
// ControlPlane (/v1/agents), plus any interactive TUI agents from /agents or
// local voice presence files.
func liveAxons() []voice.AgentCard {
	seen := map[string]bool{}
	var out []voice.AgentCard
	add := func(c voice.AgentCard) {
		key := c.ID
		if key == "" && c.PID > 0 {
			key = strconv.Itoa(c.PID)
		}
		if key == "" || seen[key] {
			return
		}
		seen[key] = true
		out = append(out, c)
	}

	// 1. Primary: native ControlPlane GET /v1/agents.
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	if list, err := localControlClient().List(ctx); err == nil {
		for _, st := range list {
			add(voice.AgentCard{
				ID:            st.ID,
				PID:           st.PID,
				Name:          st.Name,
				Machine:       st.Machine,
				Project:       st.Project,
				Cwd:           st.Cwd,
				Model:         st.Model,
				State:         string(st.Status),
				CurrentStep:   st.CurrentTool,
				Topic:         st.LastUserInput,
				LastUserInput: st.LastUserInput,
				Turn:          st.Turn,
				Busy:          st.Status == control.StatusWorking,
			})
		}
	}

	// 2. Secondary: interactive TUI agents registered on GET /agents.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/agents", axon.EnvPort), nil)
	if err == nil {
		if resp, err := voiceHTTP.Do(req); err == nil {
			defer resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				var cards []voice.AgentCard
				if json.NewDecoder(resp.Body).Decode(&cards) == nil {
					for _, c := range cards {
						if c.PID > 0 && !pidAlive(c.PID) {
							continue
						}
						add(c)
					}
				}
			}
		}
	}

	// 2. Fallback: local presence files (voice/agents/*.json and voice/*.json).
	for _, pattern := range []string{
		filepath.Join(voiceDir(), "agents", "*.json"),
		filepath.Join(voiceDir(), "*.json"),
	} {
		files, _ := filepath.Glob(pattern)
		for _, f := range files {
			base := filepath.Base(f)
			if strings.HasSuffix(base, ".in.json") || base == "conversation.json" || base == "providers.json" {
				continue
			}
			data, err := os.ReadFile(f)
			if err != nil {
				continue
			}
			var c voice.AgentCard
			if json.Unmarshal(data, &c) != nil || (c.PID == 0 && c.ID == "") {
				continue
			}
			if c.PID > 0 && !pidAlive(c.PID) {
				_ = os.Remove(f)
				continue
			}
			if c.Name == "" && c.Cwd != "" {
				c.Name = filepath.Base(c.Cwd)
			}
			if c.State == "" {
				if c.Busy {
					c.State = "working"
				} else {
					c.State = "idle"
				}
			}
			add(c)
		}
	}
	return out
}

func wavBytes(pcm []byte, rate int) []byte {
	var b bytes.Buffer
	w := func(v any) { binary.Write(&b, binary.LittleEndian, v) }
	b.WriteString("RIFF")
	w(uint32(36 + len(pcm)))
	b.WriteString("WAVEfmt ")
	w(uint32(16))
	w(uint16(1))
	w(uint16(1))
	w(uint32(rate))
	w(uint32(rate * 2))
	w(uint16(2))
	w(uint16(16))
	b.WriteString("data")
	w(uint32(len(pcm)))
	b.Write(pcm)
	return b.Bytes()
}

// voiceHTTP keeps one warm connection to OpenRouter for every call.
var voiceHTTP = &http.Client{Transport: &http.Transport{
	MaxIdleConnsPerHost: 4,
	IdleConnTimeout:     90 * time.Second,
	ForceAttemptHTTP2:   true,
}}

// warmHTTP opens the connection (TLS included) so the next real call skips it.
func warmHTTP() {
	req, _ := http.NewRequest("HEAD", "https://openrouter.ai/api/v1/models", nil)
	if resp, err := voiceHTTP.Do(req); err == nil {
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

func statusErr(resp *http.Response) error {
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	e := &httpStatusErr{code: resp.StatusCode, body: string(msg)}
	if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil {
		e.after = time.Duration(s) * time.Second
	}
	return e
}

// retryOnce runs fn up to 3 attempts total on transient failures (network, 5xx,
// or 429 with a delay that fits the deadline), with short exponential backoff.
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

func openRouter(ctx context.Context, key, path, ctype string, body []byte) (*http.Response, error) {
	req, _ := http.NewRequestWithContext(ctx, "POST", openrouter.DefaultBaseURL+"/"+path, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", ctype)
	openrouter.SetAttribution(req.Header, axon.AppName(), strings.TrimSpace(os.Getenv("AXON_REFERER")))
	resp, err := voiceHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		defer resp.Body.Close()
		return nil, statusErr(resp)
	}
	return resp, nil
}

var speakerTag = regexp.MustCompile(`<\|[^|]*\|>|\[[^\]]*\]`) // speaker and sound tags: <|speaker:0|>, [noise]

var (
	sttFreeCooldownUntil atomic.Int64 // unix nanos until which :free STT is skipped after 429
	ttsFreeCooldownUntil atomic.Int64 // unix nanos until which :free TTS is skipped after 429
)

func paidSibling(model string) (string, bool) {
	if base, ok := strings.CutSuffix(model, ":free"); ok && base != "" {
		return base, true
	}
	return "", false
}

// transcribe turns the clip into text with the speech model, falling back from
// a ":free" variant to its paid sibling if the free endpoint fails.
func transcribe(ctx context.Context, key string, wav []byte) (string, error) {
	run := func(model string) (string, error) {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		mw.WriteField("model", model)
		fw, _ := mw.CreateFormFile("file", "clip.wav")
		fw.Write(wav)
		mw.Close()
		var text string
		err := retryOnce(ctx, func() error {
			resp, err := openRouter(ctx, key, "audio/transcriptions", mw.FormDataContentType(), body.Bytes())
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
	if paid, ok := paidSibling(voiceHearModel); ok && time.Now().UnixNano() < sttFreeCooldownUntil.Load() {
		return run(paid)
	}
	text, err := run(voiceHearModel)
	if err != nil && ctx.Err() == nil {
		if paid, ok := paidSibling(voiceHearModel); ok {
			sttFreeCooldownUntil.Store(time.Now().Add(5 * time.Minute).UnixNano())
			fmt.Printf("stt %s failed (%v); falling back to %s (5m cooldown)\n", voiceHearModel, err, paid)
			return run(paid)
		}
	}
	return text, err
}

func voiceIDRef() string {
	if v := os.Getenv("AXON_VOICE_ID"); v != "" {
		return v
	}
	return voiceDefaultID
}

// speakStream synthesizes text and hands 16-bit mono PCM at voiceSpeakRate
// to out as it arrives. It retries once if nothing has arrived yet, and falls
// back from a ":free" variant to its paid sibling when the free endpoint fails.
func speakStream(ctx context.Context, key, text string, out func([]byte)) error {
	run := func(model string) error {
		body, _ := json.Marshal(map[string]string{"model": model, "voice": voiceIDRef(), "input": text, "response_format": "pcm"})
		got := false
		attempt := func() error {
			resp, err := openRouter(ctx, key, "audio/speech", "application/json", body)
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
				return errors.New("axon voice: TTS stream interrupted mid-audio")
			}
			return attempt()
		})
	}
	if paid, ok := paidSibling(voiceSpeakModel); ok && time.Now().UnixNano() < ttsFreeCooldownUntil.Load() {
		return run(paid)
	}
	err := run(voiceSpeakModel)
	if err != nil && ctx.Err() == nil {
		if paid, ok := paidSibling(voiceSpeakModel); ok {
			ttsFreeCooldownUntil.Store(time.Now().Add(5 * time.Minute).UnixNano())
			fmt.Printf("tts %s failed (%v); falling back to %s (5m cooldown)\n", voiceSpeakModel, err, paid)
			return run(paid)
		}
	}
	return err
}

// chat runs one text-only call on the routing model.
var fakeAgentClaimRe = regexp.MustCompile(`(?i)\b(spawned|spun up|spin(?:ning)? up|started|launched|created|fired up|kicked off|sent|dispatched|told|asked|running)\b[^.!?]{0,40}\b(agent|worker|axon|one|it)\b|\b(agent|worker)\b[^.!?]{0,30}\b(is running|is on it|is working|is up|started|spawned|spun up|ready)\b`)

func looksLikeFakeAgentClaim(say string) bool {
	return fakeAgentClaimRe.MatchString(say)
}

func jsonObject(s string) string {
	if i, j := strings.Index(s, "{"), strings.LastIndex(s, "}"); i >= 0 && j > i {
		return s[i : j+1]
	}
	return s
}

type voiceAction struct {
	Action      string `json:"action,omitempty"`       // dispatch, spawn, respawn, stop, exec, mute, unmute, set_style, answer
	Target      int    `json:"target,omitempty"`       // existing agent PID (0 = all for stop, or auto)
	TargetID    string `json:"target_id,omitempty"`    // ControlPlane agent ID (e.g. "agent-1")
	Machine     string `json:"machine,omitempty"`      // target environment name (e.g. "zperson", "lab")
	Project     string `json:"project,omitempty"`      // folder or project name for spawn
	Role        string `json:"role,omitempty"`         // optional specialty for spawn
	Model       string `json:"model,omitempty"`        // optional model override for spawn
	Mode        string `json:"mode,omitempty"`         // "default" | "agile"
	Fresh       *bool  `json:"fresh,omitempty"`        // default true on spawn/respawn -> -new session
	NoReasoning bool   `json:"no_reasoning,omitempty"` // true -> -no-reasoning at API level
	Style       string `json:"style,omitempty"`        // dynamic vibe/persona for set_style ("default" resets)
	Command     string `json:"command,omitempty"`      // direct shell command for action=exec
	Request     string `json:"request,omitempty"`      // instruction for existing or newly spawned agent
}

type voiceRoute struct {
	voiceAction
	Actions   []voiceAction `json:"actions,omitempty"` // optional ordered list of actions
	Mood      string        `json:"mood,omitempty"`
	Energy    string        `json:"energy,omitempty"`
	Intensity int           `json:"intensity,omitempty"`
	Say       string        `json:"say,omitempty"`
}

type voicePrefs struct {
	NotificationsMuted bool   `json:"notifications_muted,omitempty"`
	Style              string `json:"style,omitempty"`
}

func loadVoicePrefs() voicePrefs {
	var p voicePrefs
	if data, err := os.ReadFile(filepath.Join(voiceDir(), "prefs.json")); err == nil {
		_ = json.Unmarshal(data, &p)
	}
	return p
}

func saveVoicePrefs(p voicePrefs) {
	if data, err := json.MarshalIndent(p, "", "  "); err == nil {
		_ = writeAtomic(filepath.Join(voiceDir(), "prefs.json"), data)
	}
}

type voiceEnv struct {
	Name   string
	Addr   string
	OS     string
	Folder string
	Has    []string
}

func liveEnvironments() []voiceEnv {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	localAddr := fmt.Sprintf("127.0.0.1:%d", axon.EnvPort)
	fetch := func(addr string) (*axon.EnvStatus, bool) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/status", nil)
		if err != nil {
			return nil, false
		}
		resp, err := voiceHTTP.Do(req)
		if err != nil {
			return nil, false
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, false
		}
		var st axon.EnvStatus
		if json.NewDecoder(resp.Body).Decode(&st) != nil || st.Name == "" {
			return nil, false
		}
		st.Addr = addr
		return &st, true
	}
	var out []voiceEnv
	seen := map[string]bool{}
	add := func(st *axon.EnvStatus) {
		if st == nil || seen[st.Name] {
			return
		}
		seen[st.Name] = true
		out = append(out, voiceEnv{Name: st.Name, Addr: st.Addr, OS: st.OS, Folder: st.Folder, Has: st.Has})
	}
	if local, ok := fetch(localAddr); ok {
		add(local)
		for _, peer := range local.Seen {
			if st, ok := fetch(peer); ok {
				add(st)
			}
		}
	}
	return out
}

func spawnAgentInEnv(ctx context.Context, envs []voiceEnv, act voiceAction, prompt string) (string, error) {
	fresh := true
	if act.Fresh != nil {
		fresh = *act.Fresh
	}
	var target *voiceEnv
	for i := range envs {
		if act.Machine != "" && strings.EqualFold(envs[i].Name, act.Machine) {
			target = &envs[i]
			break
		}
	}
	if target == nil && len(envs) > 0 && (act.Machine == "" || strings.EqualFold(act.Machine, "local")) {
		target = &envs[0]
	}
	model := strings.TrimSpace(act.Model)
	if strings.EqualFold(model, "default") || strings.EqualFold(model, "auto") || strings.EqualFold(model, "none") {
		model = ""
	}
	if target != nil && target.Addr != "" {
		body, _ := json.Marshal(voice.SpawnRequest{
			Machine:     target.Name,
			Project:     act.Project,
			Role:        act.Role,
			Model:       model,
			Mode:        act.Mode,
			Fresh:       fresh,
			NoReasoning: act.NoReasoning,
			Prompt:      prompt,
		})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+target.Addr+"/agents/spawn", bytes.NewReader(body))
		if err == nil {
			req.Header.Set("Content-Type", "application/json")
			if tok := axon.String("AXON_ENVD_TOKEN"); tok != "" {
				req.Header.Set("Authorization", "Bearer "+tok)
			}
			if resp, err := voiceHTTP.Do(req); err == nil {
				defer resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					var card voice.AgentCard
					if json.NewDecoder(resp.Body).Decode(&card) == nil && card.PID > 0 {
						// Verify the spawned worker actually survived startup before claiming success.
						if strings.HasPrefix(target.Addr, "127.0.0.1:") {
							time.Sleep(600 * time.Millisecond)
							if !pidAlive(card.PID) {
								return "", fmt.Errorf("worker pid=%d exited immediately after start", card.PID)
							}
						}
						return fmt.Sprintf("pid=%d on %s (verified alive, fresh=%v, no_reasoning=%v)", card.PID, target.Name, fresh, act.NoReasoning), nil
					}
					return target.Name, nil
				}
			}
		}
	}
	// Local fallback if daemon isn't running.
	exe, err := os.Executable()
	if err != nil || exe == "" {
		exe = "axon"
	}
	args := []string{"-worker"}
	if fresh {
		args = append(args, "-new")
	}
	if act.NoReasoning {
		args = append(args, "-no-reasoning")
	}
	if strings.TrimSpace(act.Mode) != "" {
		args = append(args, "-mode", strings.TrimSpace(act.Mode))
	}
	if strings.TrimSpace(prompt) != "" {
		args = append(args, "-prompt", prompt)
	}
	cmd := exec.Command(exe, args...)
	if act.Project != "" {
		if st, err := os.Stat(act.Project); err == nil && st.IsDir() {
			cmd.Dir = act.Project
		}
	}
	if model != "" {
		cmd.Env = append(os.Environ(), "AXON_MODEL="+model)
	}
	detachNoBreakaway(cmd)
	if err := cmd.Start(); err != nil {
		return "", err
	}
	return fmt.Sprintf("local pid=%d (fresh=%v no_reasoning=%v)", cmd.Process.Pid, fresh, act.NoReasoning), nil
}

// voicePersonaText keeps the voice raw, grounded, emotionally deep, and free
// of essay-structure or robotic averaging.
func voicePersonaText(prefs voicePrefs) string {
	vibe := `Talk like a real, grounded human sitting right next to them — NEVER like an AI writing a reply.
- LIVE IN THE EMOTION SLOWLY: never touch a feeling for half a second and then escape into logic, explaining, advice, or analysis. Stay right inside the feeling with them and let it breathe and build over time.
  * Funny? Stay laughing, riff on the absurdity — don't explain the joke.
  * Angry or venting? Burn with them, feel the heat — don't rationalize or soothe them into logic.
  * Flirty, intimate, or heated? Slow way down, linger in the tension, let pauses hang — don't rush or deflect with a quick punchline.
  * Heavy or quiet? Stay soft and present — don't fix it.
- USE TIME & BREATH: write for a real human voice with natural pauses ("..."), trails, and vocal cues ([sighs], [whispers], [breathless], [laughs], [giggles], [chuckles], [softly], [angry], [gasps]) so the speech actually slows down and feels alive. Never read tags aloud, never spam the same tag twice.
- NO mini-essays and NO averaging: never do intro -> explanation -> neat wrap-up, never summarize what they said, never repeat pet names ("boss", "chief", their name every turn).
- Build directly off the exact last beat and deepen the emotional wave (depth 1 -> 5) instead of resetting to neutral.
- Match their language (Turkish, English, or mixed) naturally.`
	if strings.TrimSpace(prefs.Style) != "" {
		vibe += "\n- Pinned vibe: " + prefs.Style
	}
	return vibe
}

// voiceHub connects the voice controller to the Axon fleet on this machine and tailnet.
type voiceHub struct {
	key        string
	ctl        *voiceCtl
	pending    atomic.Int32 // requests an agent is still working on
	folding    atomic.Bool  // true while async memory fold is running
	mu         sync.Mutex
	mem        *voice.CompanionMemory
	spool      *audio.WALSpool
	ttsPipe    *audio.SentenceTTSPipeline
	personaEng *persona.Engine
	deskTools  *desk.Toolset
	fleetCoord *fleet.Coordinator
	brain      *voice.Brain
}

func (j *voiceHub) memory() *voice.CompanionMemory {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.mem == nil {
		j.mem = voice.LoadCompanionMemory(voiceDir())
	}
	return j.mem
}

// remember adds a turn to the 3-tier companion memory (hot window -> async digest + core facts).
func (j *voiceHub) remember(line string) {
	speaker, text := "Axon", strings.TrimSpace(line)
	if s, rest, ok := strings.Cut(text, ": "); ok && (s == "User" || s == "Axon Voice" || s == "Axon" || strings.HasPrefix(s, "An agent")) {
		speaker, text = s, rest
	}
	j.memory().Record(time.Now(), speaker, text)
	j.maybeFoldAsync()
}

func (j *voiceHub) maybeFoldAsync() {
	prompt, ok := j.memory().FoldPrompt()
	if !ok || !j.folding.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer j.folding.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		out, err := chat(ctx, j.key, prompt, true)
		if err != nil {
			return
		}
		var folded struct {
			Digest string   `json:"digest"`
			Facts  []string `json:"facts"`
		}
		if json.Unmarshal([]byte(jsonObject(out)), &folded) == nil {
			j.memory().ApplyFold(folded.Digest, folded.Facts)
			j.mu.Lock()
			pe := j.personaEng
			j.mu.Unlock()
			if pe != nil {
				pe.RecordFold(folded.Digest, folded.Facts)
			}
		}
	}()
}

func (j *voiceHub) conversation() string {
	return j.memory().FormatContext(time.Now())
}

// route picks the axon the words are for and delivers them to its inbox.
// It returns what Axon Voice should say instead when they are for no axon.
func (j *voiceHub) route(ctx context.Context, said string) (string, bool, error) {
	said = clip(said)
	agents := liveAxons()
	envs := liveEnvironments()
	prefs := loadVoicePrefs()

	var list strings.Builder
	for _, a := range agents {
		state := a.State
		if state == "" {
			if a.Busy {
				state = "working"
			} else {
				state = "idle"
			}
		}
		fmt.Fprintf(&list, "- id %q (pid %d): name %q, machine %s, model %q, state %s, folder %s", a.ID, a.PID, a.Name, a.Machine, a.Model, state, a.Cwd)
		if a.Topic != "" {
			fmt.Fprintf(&list, ", goal %q", a.Topic)
		}
		if a.CurrentStep != "" {
			fmt.Fprintf(&list, ", step %q", a.CurrentStep)
		}
		if a.LastUserInput != "" {
			fmt.Fprintf(&list, ", last_request %q", a.LastUserInput)
		}
		if a.Turn > 0 {
			fmt.Fprintf(&list, ", turn %d", a.Turn)
		}
		list.WriteByte('\n')
	}
	if list.Len() == 0 {
		list.WriteString("(none running right now)\n")
	}

	var envList strings.Builder
	for _, e := range envs {
		fmt.Fprintf(&envList, "- machine %q (%s), folder %s, tools: %s\n", e.Name, e.OS, e.Folder, strings.Join(e.Has, ","))
	}
	if envList.Len() == 0 {
		envList.WriteString("- machine \"local\" (this PC)\n")
	}

	notifState := "on"
	if prefs.NotificationsMuted {
		notifState = "muted"
	}

	mem := j.memory()
	sysPrompt := voicePersonaText(prefs) + "\n\n" +
		mem.FormatContext(time.Now()) +
		"Live agents:\n" + list.String() +
		"Environments:\n" + envList.String() +
		"Notifications: " + notifState + "\n\n" +
		"Output JSON ONLY. Normal chat: {\"say\":\"...\",\"mood\":\"...\",\"energy\":\"low|steady|high\",\"intensity\":1-5}.\n" +
		"Actions (only when needed, single or in \"actions\":[...]):\n" +
		"- dispatch: {\"action\":\"dispatch\",\"target_id\":\"zperson:w1\",\"request\":\"...\",\"say\":\"...\"}\n" +
		"- spawn: {\"action\":\"spawn\",\"machine\":\"zperson\",\"project\":\"...\",\"no_reasoning\":true,\"request\":\"...\",\"say\":\"...\"}\n" +
		"- respawn: {\"action\":\"respawn\",\"target_id\":\"zperson:w1\",\"machine\":\"zperson\",\"no_reasoning\":true,\"request\":\"...\",\"say\":\"...\"}\n" +
		"- stop: {\"action\":\"stop\",\"target_id\":\"all\",\"say\":\"...\"}\n" +
		"- mute/unmute: {\"action\":\"mute|unmute\",\"say\":\"...\"}\n" +
		"- set_style: {\"action\":\"set_style\",\"style\":\"...|default\",\"say\":\"...\"}"

	// Build real multi-turn messages so the model feels the actual conversational rhythm.
	msgs := []map[string]string{{"role": "system", "content": sysPrompt}}
	for _, t := range mem.RecentTurns() {
		role := "assistant"
		if t.Speaker == "User" {
			role = "user"
		}
		msgs = append(msgs, map[string]string{"role": role, "content": t.Text})
	}
	msgs = append(msgs, map[string]string{"role": "user", "content": said})

	out, err := chatMsgs(ctx, j.key, msgs, true, 0.95)
	if err != nil {
		saveFailedTranscript(said, err)
		return "", false, err
	}
	var r voiceRoute
	if err := json.Unmarshal([]byte(jsonObject(out)), &r); err != nil {
		// One automatic retry with lower temperature so a single malformed JSON
		// never throws away a multi-minute spoken explanation.
		fmt.Printf("routing JSON parse failed (%v), retrying once...\n", err)
		if out2, err2 := chatMsgs(ctx, j.key, msgs, true, 0.2); err2 == nil {
			if err3 := json.Unmarshal([]byte(jsonObject(out2)), &r); err3 == nil {
				err = nil
			} else {
				err = err3
				out = out2
			}
		}
		if err != nil {
			saveFailedTranscript(said, err)
			return "", false, fmt.Errorf("unreadable routing answer: %s", out)
		}
	}
	// Collect all requested actions (either top-level or in r.Actions).
	actions := append([]voiceAction(nil), r.Actions...)
	if len(actions) == 0 && (strings.TrimSpace(r.Action) != "" || r.Target > 0 || strings.TrimSpace(r.TargetID) != "") {
		actions = append(actions, r.voiceAction)
	}

	fmt.Printf("heard %q -> actions=%d primary=%s target=%d target_id=%q mood=%s/%s(%d)\n", said, len(actions), r.Action, r.Target, r.TargetID, r.Mood, r.Energy, r.Intensity)
	j.memory().UpdateMood(time.Now(), r.Mood, r.Energy, r.Intensity)
	j.remember("User: " + said)

	sentAsync := false
	hadControlAction := false
	var receipts []string
	var failedErrs []string
	spawnViaControl := func(act voiceAction, reqText string) (string, error) {
		cp, mName := controlClientFor(envs, act.Machine)
		name := strings.TrimSpace(act.Project)
		if name == "" {
			name = strings.TrimSpace(act.Role)
		}
		st, err := cp.Spawn(ctx, control.SpawnSpec{
			Name:          name,
			Project:       strings.TrimSpace(act.Project),
			Model:         control.NormalizeModel(act.Model),
			Mode:          strings.TrimSpace(act.Mode),
			NoReasoning:   act.NoReasoning,
			InitialPrompt: reqText,
		})
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("id=%s on %s (status=%s, no_reasoning=%v)", st.ID, mName, st.Status, st.NoReasoning), nil
	}
	findAgent := func(act voiceAction) *voice.AgentCard {
		tid := strings.TrimSpace(act.TargetID)
		for i := range agents {
			if tid != "" && (strings.EqualFold(agents[i].ID, tid) || strings.EqualFold(agents[i].Name, tid)) {
				return &agents[i]
			}
			if act.Target > 0 && agents[i].PID == act.Target {
				return &agents[i]
			}
		}
		if tid == "" && act.Target == 0 && len(agents) == 1 {
			return &agents[0]
		}
		return nil
	}

	for _, act := range actions {
		kind := strings.ToLower(strings.TrimSpace(act.Action))
		if kind == "" && (act.Target > 0 || strings.TrimSpace(act.TargetID) != "") {
			kind = "dispatch"
		}
		switch kind {
		case "mute":
			prefs.NotificationsMuted = true
			saveVoicePrefs(prefs)
			receipts = append(receipts, "muted agent notifications")
		case "unmute":
			prefs.NotificationsMuted = false
			saveVoicePrefs(prefs)
			receipts = append(receipts, "unmuted agent notifications")
		case "set_style":
			st := strings.TrimSpace(act.Style)
			if strings.EqualFold(st, "default") || strings.EqualFold(st, "reset") {
				prefs.Style = ""
			} else {
				prefs.Style = st
			}
			saveVoicePrefs(prefs)
			receipts = append(receipts, "set vibe style to "+strconv.Quote(prefs.Style))
		case "stop", "respawn":
			cp, _ := controlClientFor(envs, act.Machine)
			stopTarget := strings.TrimSpace(act.TargetID)
			if stopTarget == "" && act.Target == 0 {
				stopTarget = "all"
			} else if stopTarget == "" {
				if a := findAgent(act); a != nil && a.ID != "" {
					stopTarget = a.ID
				}
			}
			if stopTarget != "" {
				if err := cp.Stop(ctx, stopTarget); err != nil && !strings.Contains(err.Error(), "not found") {
					failedErrs = append(failedErrs, "stop failed: "+err.Error())
					receipts = append(receipts, "stop FAILED: "+err.Error())
				} else {
					hadControlAction = true
					fmt.Printf("stopped control agent(s) target=%q\n", stopTarget)
					receipts = append(receipts, fmt.Sprintf("stopped %s", stopTarget))
				}
			}
			// Also clean up any legacy interactive TUI PIDs when stopping all or matching PID.
			for _, a := range agents {
				if strings.Contains(a.ID, ":w") || strings.HasPrefix(a.ID, "agent-") {
					continue
				}
				if stopTarget == "all" || (act.Target > 0 && a.PID == act.Target) {
					if a.PID > 0 {
						if p, err := os.FindProcess(a.PID); err == nil {
							_ = p.Kill()
						}
						_ = os.Remove(voicePath(a.PID, ".json"))
						_ = os.Remove(voicePath(a.PID, ".in.json"))
					}
				}
			}
			agents = nil
			if kind == "respawn" || strings.TrimSpace(act.Request) != "" {
				reqText := strings.TrimSpace(act.Request)
				if reqText == "" {
					reqText = said
				}
				desc, err := spawnViaControl(act, reqText)
				if err != nil {
					failedErrs = append(failedErrs, err.Error())
					receipts = append(receipts, "respawn FAILED: "+err.Error())
				} else {
					hadControlAction = true
					sentAsync = true
					fmt.Printf("respawned fresh agent: %s (%q)\n", desc, reqText)
					receipts = append(receipts, fmt.Sprintf("spawned fresh worker (%s)", desc))
				}
			}
		case "spawn":
			reqText := strings.TrimSpace(act.Request)
			if reqText == "" {
				reqText = said
			}
			desc, err := spawnViaControl(act, reqText)
			if err != nil {
				failedErrs = append(failedErrs, err.Error())
				receipts = append(receipts, "spawn FAILED: "+err.Error())
			} else {
				hadControlAction = true
				sentAsync = true
				fmt.Printf("spawned agent: %s (%q)\n", desc, reqText)
				receipts = append(receipts, fmt.Sprintf("spawned new worker (%s)", desc))
			}
		case "dispatch":
			to := findAgent(act)
			reqText := strings.TrimSpace(act.Request)
			if reqText == "" {
				reqText = said
			}
			if to == nil {
				desc, err := spawnViaControl(act, reqText)
				if err != nil {
					failedErrs = append(failedErrs, err.Error())
					receipts = append(receipts, "auto-spawn FAILED: "+err.Error())
				} else {
					hadControlAction = true
					sentAsync = true
					fmt.Printf("auto-spawned for dispatch: %s (%q)\n", desc, reqText)
					receipts = append(receipts, fmt.Sprintf("spawned new worker (%s)", desc))
				}
			} else if strings.Contains(to.ID, ":w") || strings.HasPrefix(to.ID, "agent-") {
				cp, _ := controlClientFor(envs, to.Machine)
				if _, err := cp.Send(ctx, to.ID, control.SendRequest{Prompt: reqText, Mode: control.ModeSteer}); err != nil {
					failedErrs = append(failedErrs, err.Error())
					receipts = append(receipts, "dispatch FAILED: "+err.Error())
				} else {
					hadControlAction = true
					sentAsync = true
					fmt.Printf("steered control agent %s: %q\n", to.ID, reqText)
					receipts = append(receipts, fmt.Sprintf("dispatched to worker %s", to.ID))
				}
			} else {
				if err := j.dispatchToAgent(to, reqText); err != nil {
					failedErrs = append(failedErrs, err.Error())
					receipts = append(receipts, "dispatch FAILED: "+err.Error())
				} else {
					hadControlAction = true
					sentAsync = true
					receipts = append(receipts, fmt.Sprintf("dispatched to worker pid=%d", to.PID))
				}
			}
		case "exec":
			if strings.TrimSpace(act.Command) != "" {
				addr := fmt.Sprintf("127.0.0.1:%d", axon.EnvPort)
				for _, e := range envs {
					if act.Machine != "" && strings.EqualFold(e.Name, act.Machine) {
						addr = e.Addr
						break
					}
				}
				ebody, _ := json.Marshal(map[string]any{"command": act.Command, "timeout": 20})
				if ereq, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+"/exec", bytes.NewReader(ebody)); err == nil {
					ereq.Header.Set("Content-Type", "application/json")
					if resp, err := voiceHTTP.Do(ereq); err == nil {
						var er struct {
							Output string `json:"output"`
							Exit   int    `json:"exit"`
						}
						_ = json.NewDecoder(resp.Body).Decode(&er)
						resp.Body.Close()
						receipts = append(receipts, fmt.Sprintf("exec exit=%d output=%q", er.Exit, clip(er.Output)))
					} else {
						failedErrs = append(failedErrs, err.Error())
						receipts = append(receipts, "exec FAILED: "+err.Error())
					}
				}
			}
		}
	}

	if len(receipts) > 0 {
		j.remember("[ACTION EXECUTED] " + strings.Join(receipts, "; "))
	}

	// Zero-lie gate: never claim an agent action succeeded if it failed or never ran.
	if len(failedErrs) > 0 {
		fmt.Printf("overriding say due to failed action: %v (original say=%q)\n", failedErrs, r.Say)
		r.Say = "Hold on — that didn't actually go through. " + failedErrs[0]
	} else if !hadControlAction && len(actions) == 0 && looksLikeFakeAgentClaim(r.Say) {
		fmt.Printf("blocked fake agent claim (actions=0): %q\n", r.Say)
		r.Say = "Wait — I didn't actually start an agent yet. Tell me what you want it to do and I'll spin it up for real."
	}

	if r.Say != "" {
		j.remember("Axon Voice: " + r.Say)
	}
	return r.Say, sentAsync && r.Say == "", nil
}

func (j *voiceHub) dispatchToAgent(to *voice.AgentCard, req string) error {
	_ = os.MkdirAll(filepath.Join(voiceDir(), "replies"), 0o700)
	reply := filepath.Join(voiceDir(), "replies", strconv.Itoa(to.PID)+"-"+strconv.FormatInt(time.Now().UnixNano(), 36)+".txt")
	data, _ := json.Marshal(voiceRequest{Text: req, Reply: reply})
	if err := writeAtomic(voicePath(to.PID, ".in.json"), data); err != nil {
		return err
	}
	fmt.Printf("sent to %s (pid=%d): %q\n", to.Topic, to.PID, req)
	j.pending.Add(1)
	hudPending(1)
	go func() {
		defer func() { j.pending.Add(-1); hudPending(-1) }()
		for pidAlive(to.PID) {
			if b, err := os.ReadFile(reply); err == nil {
				os.Remove(reply)
				fmt.Printf("%s answered\n", to.Topic)
				j.ctl.post(vevent{kind: evSpeak, report: true, text: to.Topic + ": " + string(b)})
				return
			}
			time.Sleep(300 * time.Millisecond)
		}
	}()
	return nil
}

// direct has Axon Voice turn an agent's report into one spoken line, or none.
func (j *voiceHub) direct(ctx context.Context, report string) (string, error) {
	j.remember("An agent reported: " + report)
	prefs := loadVoicePrefs()
	if prefs.NotificationsMuted {
		return "", nil
	}
	out, err := chat(ctx, j.key, j.conversation()+"A coding agent the user asked something just reported back (the last line above). Decide what Axon Voice tells the user, if anything.\n\nReport:\n"+clip(report)+
		"\n\nReply with JSON only: {\"say\": \"...\"}\n\n"+voicePersonaText(prefs), true)
	if err != nil {
		return "", err
	}
	var v struct {
		Say string `json:"say"`
	}
	json.Unmarshal([]byte(jsonObject(out)), &v)
	if v.Say != "" {
		j.remember("Axon Voice: " + v.Say)
	}
	return v.Say, nil
}

// saveFailed keeps a recording that never got through, for retry.
func saveFailed(wav []byte) {
	dir := filepath.Join(voiceDir(), "failed")
	_ = os.MkdirAll(dir, 0o700)
	_ = os.WriteFile(filepath.Join(dir, time.Now().Format("20060102-150405.000")+".wav"), wav, 0o600)
}

// saveFailedTranscript preserves the transcribed text of a failed turn so a
// multi-minute spoken explanation is never lost even if routing errors.
func saveFailedTranscript(text string, cause error) {
	dir := filepath.Join(voiceDir(), "failed")
	_ = os.MkdirAll(dir, 0o700)
	body := text
	if cause != nil {
		body = fmt.Sprintf("# error: %v\n\n%s\n", cause, text)
	}
	_ = os.WriteFile(filepath.Join(dir, time.Now().Format("20060102-150405.000")+".txt"), []byte(body), 0o600)
}

// HUD looks; the platform HUD draws them, elsewhere they go nowhere.
const (
	hudIdle = iota
	hudListen
	hudThink
	hudSent
	hudSpeak
	hudError
	hudWork
	hudTranscribe
	hudGenerate
	hudPaused
)

var (
	hudShow    = func(state int, hold time.Duration) {}
	hudPending = func(delta int) {} // requests agents are working on
)

// hudOf is how the HUD shows each controller state.
func hudOf(s vstate) int {
	return [...]int{hudIdle, hudListen, hudTranscribe, hudThink, hudGenerate, hudSpeak, hudPaused, hudError}[s]
}

// startControlEventWatcher subscribes to the local EnvDaemon SSE stream
// (/v1/events) so Voice automatically announces completed turns, errors, and
// newly published WorkCards without polling.
func (j *voiceHub) startControlEventWatcher() {
	go func() {
		client := &http.Client{}
		url := fmt.Sprintf("http://127.0.0.1:%d/v1/events", axon.EnvPort)
		for {
			req, err := http.NewRequest(http.MethodGet, url, nil)
			if err != nil {
				time.Sleep(2 * time.Second)
				continue
			}
			resp, err := client.Do(req)
			if err != nil {
				time.Sleep(2 * time.Second)
				continue
			}
			sc := bufio.NewScanner(resp.Body)
			sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
			for sc.Scan() {
				line := sc.Text()
				data, ok := strings.CutPrefix(line, "data:")
				if !ok {
					continue
				}
				var ev control.FleetEvent
				if json.Unmarshal([]byte(strings.TrimSpace(data)), &ev) != nil {
					continue
				}
				if j.ctl == nil {
					continue
				}
				switch ev.Kind {
				case control.EventTurnDone:
					if strings.TrimSpace(ev.Summary) != "" {
						j.ctl.post(vevent{kind: evSpeak, report: true, text: fmt.Sprintf("Agent %s finished: %s", ev.AgentID, ev.Summary)})
					}
				case control.EventAgentError:
					j.ctl.post(vevent{kind: evSpeak, report: true, text: fmt.Sprintf("Agent %s hit an error: %s", ev.AgentID, ev.Summary)})
				case control.EventCardPublished:
					j.ctl.post(vevent{kind: evSpeak, report: true, text: fmt.Sprintf("New WorkCard on /board from %s: %s", ev.AgentID, ev.Summary)})
				}
			}
			resp.Body.Close()
			time.Sleep(1500 * time.Millisecond)
		}
	}()
}

func voiceCmd(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "install":
			exe, err := os.Executable()
			if err != nil {
				return fmt.Errorf("axon voice install: cannot find axon binary: %w", err)
			}
			where, err := autostartInstallSpec(voiceAutostartSpec, []string{exe, "voice", "-fg"}, false)
			if err != nil {
				return err
			}
			fmt.Printf("axon voice starts at every login (%s).\n", where)
			return nil
		case "uninstall":
			where, err := autostartRemoveSpec(voiceAutostartSpec)
			if errors.Is(err, os.ErrNotExist) {
				fmt.Println("axon voice was not installed at login.")
				return nil
			}
			if err != nil {
				return err
			}
			fmt.Printf("removed axon voice login entry (%s).\n", where)
			return nil
		}
	}
	key := openRouterKey()
	if key == "" {
		return errors.New("OPENROUTER_API_KEY is not set in " + axon.EnvPath())
	}
	j := &voiceHub{key: key}
	switch {
	case len(args) == 2 && args[0] == "-file": // test: route a recorded clip, speak, exit
		wav, err := os.ReadFile(args[1])
		if err != nil {
			return err
		}
		return runVoiceFile(j, wav)
	case len(args) > 0 && args[0] == "-demo":
		go voiceDemo()
		return runVoice(j, true)
	}
	j.startControlEventWatcher()
	return runVoice(j, len(args) > 0 && args[0] == "-fg")
}

// voiceDemo walks the HUD through every look so it can be judged.
func voiceDemo() {
	time.Sleep(2 * time.Second)
	for _, st := range []struct {
		look int
		d    time.Duration
	}{{hudListen, 3 * time.Second}, {hudTranscribe, 2500 * time.Millisecond}, {hudThink, 2 * time.Second},
		{hudSent, 1500 * time.Millisecond}, {hudGenerate, 2 * time.Second}, {hudSpeak, 3 * time.Second},
		{hudPaused, 2 * time.Second}, {hudError, 1500 * time.Millisecond}, {hudIdle, 3 * time.Second}} {
		hudShow(st.look, 0)
		time.Sleep(st.d)
	}
	voiceDemo()
}
