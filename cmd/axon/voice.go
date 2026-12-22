package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"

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
			k, v, ok := strings.Cut(strings.TrimPrefix(strings.TrimSpace(s.Text()), "export "), "=")
			if ok && strings.TrimSpace(k) == keyName {
				return strings.Trim(strings.TrimSpace(v), `"'`)
			}
		}
	}
	return axon.String(keyName)
}

func localControlClient() *control.HTTPClient {
	return &control.HTTPClient{BaseURL: "http://" + axon.LocalEnvAddr()}
}

var projectsSeen struct {
	sync.Mutex
	list []control.Project
	at   time.Time
}

// localProjects are the projects this machine's service offers, asked for at
// most every half minute: each spoken turn names them to the companion.
func localProjects() []control.Project {
	p := &projectsSeen
	p.Lock()
	defer p.Unlock()
	if time.Since(p.at) > 30*time.Second {
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		defer cancel()
		if list, err := localControlClient().Projects(ctx, ""); err == nil {
			p.list = list
		}
		p.at = time.Now()
	}
	return p.list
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

// voiceHTTP keeps one warm connection to OpenRouter for every call.
var voiceHTTP = &http.Client{Transport: &http.Transport{
	MaxIdleConnsPerHost: 4,
	IdleConnTimeout:     90 * time.Second,
	ForceAttemptHTTP2:   true,
}}

// warmHTTP opens the connection (TLS included) so the next real call skips it.
func warmHTTP() {
	req, _ := http.NewRequest("HEAD", openRouterURL()+"/models", nil)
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

// userName is what the voice calls the user until told otherwise:
// AXON_USER_NAME, or the first name on this computer's account.
func userName() string {
	if name := strings.TrimSpace(axon.String("AXON_USER_NAME")); name != "" {
		return name
	}
	u, err := user.Current()
	if err != nil {
		return ""
	}
	if first := strings.Fields(u.Name); len(first) > 0 {
		return first[0]
	}
	return ""
}

// openRouterURL is OpenRouter, or a stand-in or proxy that speaks the same API.
func openRouterURL() string {
	return strings.TrimRight(firstNonEmpty(axon.String("AXON_OPENROUTER_URL"), openrouter.DefaultBaseURL), "/")
}

func openRouter(ctx context.Context, key, path, ctype string, body []byte) (*http.Response, error) {
	req, _ := http.NewRequestWithContext(ctx, "POST", openRouterURL()+"/"+path, bytes.NewReader(body))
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
	return transcribeFile(ctx, key, "clip.wav", wav)
}

// transcribeFile takes any sound file; its name says which kind it is.
func transcribeFile(ctx context.Context, key, name string, sound []byte) (string, error) {
	run := func(model string) (string, error) {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		mw.WriteField("model", model)
		fw, _ := mw.CreateFormFile("file", name)
		fw.Write(sound)
		mw.Close()
		var text string
		err := retryOnce(ctx, func() error {
			resp, err := openRouter(ctx, key, "audio/transcriptions", mw.FormDataContentType(), body.Bytes())
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			var out struct {
				Text  string          `json:"text"`
				Error json.RawMessage `json:"error"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
				return err
			}
			if len(out.Error) > 0 && string(out.Error) != "null" { // it can come with a 200
				return fmt.Errorf("openrouter: %s", out.Error)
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
	got := false // once something was heard, starting over would say it twice
	run := func(model string) error {
		body, _ := json.Marshal(map[string]string{"model": model, "voice": voiceIDRef(), "input": text, "response_format": "pcm"})
		attempt := func() error {
			resp, err := openRouter(ctx, key, "audio/speech", "application/json", body)
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			if strings.Contains(resp.Header.Get("Content-Type"), "json") { // an error, not sound
				return statusErr(resp)
			}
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
	if err != nil && !got && ctx.Err() == nil {
		if paid, ok := paidSibling(voiceSpeakModel); ok {
			ttsFreeCooldownUntil.Store(time.Now().Add(5 * time.Minute).UnixNano())
			fmt.Printf("tts %s failed (%v); falling back to %s (5m cooldown)\n", voiceSpeakModel, err, paid)
			return run(paid)
		}
	}
	return err
}

func jsonObject(s string) string {
	if i, j := strings.Index(s, "{"), strings.LastIndex(s, "}"); i >= 0 && j > i {
		return s[i : j+1]
	}
	return s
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
		_ = os.MkdirAll(voiceDir(), 0o700) // the phone may ask for quiet before the voice ever ran
		_ = atomicfile.Write(filepath.Join(voiceDir(), "prefs.json"), data, 0o600)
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
	localAddr := axon.LocalEnvAddr()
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
	folding    atomic.Bool                 // true while async memory fold is running
	pairing    atomic.Bool                 // a phone is being connected
	joining    atomic.Bool                 // another computer is
	front      atomic.Pointer[frontWindow] // seen when the user began to speak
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
	hudWorking = func(agents int) {} // how many agents are working now
)

// hudOf is how the HUD shows each controller state.
func hudOf(s vstate) int {
	return [...]int{hudIdle, hudListen, hudTranscribe, hudThink, hudGenerate, hudSpeak, hudPaused, hudError}[s]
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
		case "talk", "pause", "stop", "again", "quit":
			return sendVoiceSignal(args[0])
		}
	}
	key := openRouterKey()
	if key == "" && atTerminal() {
		if err := setupHere(context.Background()); err != nil {
			return err
		}
		key = openRouterKey()
	}
	if key == "" {
		return errors.New("Axon isn't set up yet. Run: axon setup")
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
	go j.tellNews(context.Background(), localFeedback(), userDesktop{})
	go watchWorking(context.Background(), localControlClient(), func(n int) { hudWorking(n) })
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
