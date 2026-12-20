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
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	axon "github.com/atakang7/axon/v2"
)

// axon jarvis: a voice front for the axons running on this machine. Hold
// Right Ctrl to talk; the clip is transcribed, a small model picks the axon it
// is for, the request goes into that axon's inbox (jarvis_inbox.go) and its
// answer comes back spoken.

const (
	jarvisHearModel  = "fish-audio/transcribe-2-pro:free"
	jarvisRouteModel = "deepseek/deepseek-v4.1-flash-1214"
	jarvisSpeakModel = "fish-audio/s3-pro:free"
	jarvisSpeakRate  = 44100
	jarvisVoice      = "933563129e564b19a115bedd57b7406a" // Fish library "Sarah", a soft female voice; JARVIS_VOICE overrides
	jarvisRate       = 16000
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

// liveAxons are the bridges announcing themselves in jarvisDir.
func liveAxons() []jarvisPresence {
	files, _ := filepath.Glob(filepath.Join(jarvisDir(), "*.json"))
	var out []jarvisPresence
	for _, f := range files {
		if strings.HasSuffix(f, ".in.json") {
			continue
		}
		data, err := os.ReadFile(f)
		var p jarvisPresence
		if err != nil || json.Unmarshal(data, &p) != nil {
			continue
		}
		if !pidAlive(p.PID) {
			os.Remove(f)
			continue
		}
		out = append(out, p)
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

// jarvisHTTP keeps one warm connection to OpenRouter for every call.
var jarvisHTTP = &http.Client{Transport: &http.Transport{
	MaxIdleConnsPerHost: 4,
	IdleConnTimeout:     90 * time.Second,
	ForceAttemptHTTP2:   true,
}}

// warmHTTP opens the connection (TLS included) so the next real call skips it.
func warmHTTP() {
	req, _ := http.NewRequest("HEAD", "https://openrouter.ai/api/v1/models", nil)
	if resp, err := jarvisHTTP.Do(req); err == nil {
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

// retryOnce runs fn and, on a transient failure (network, 5xx, 429 with a
// delay that fits the deadline), runs it once more.
func retryOnce(ctx context.Context, fn func() error) error {
	err := fn()
	if err == nil || ctx.Err() != nil {
		return err
	}
	wait := 250 * time.Millisecond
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
	return fn()
}

func openRouter(ctx context.Context, key, path, ctype string, body []byte) (*http.Response, error) {
	req, _ := http.NewRequestWithContext(ctx, "POST", "https://openrouter.ai/api/v1/"+path, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", ctype)
	resp, err := jarvisHTTP.Do(req)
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

// transcribe turns the clip into text with the speech model.
func transcribe(ctx context.Context, key string, wav []byte) (string, error) {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	mw.WriteField("model", jarvisHearModel)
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

func jarvisVoiceRef() string {
	if v := os.Getenv("JARVIS_VOICE"); v != "" {
		return v
	}
	return jarvisVoice
}

// speakStream synthesizes text and hands 16-bit mono PCM at jarvisSpeakRate
// to out as it arrives. It retries once only if nothing has arrived yet.
func speakStream(ctx context.Context, key, text string, out func([]byte)) error {
	body, _ := json.Marshal(map[string]string{"model": jarvisSpeakModel, "voice": jarvisVoiceRef(), "input": text, "response_format": "pcm"})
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
	err := attempt()
	if err != nil && !got {
		err = retryOnce(ctx, func() error { return err })
		if err == nil {
			return attempt()
		}
	}
	return err
}

// chat runs one text-only call on the routing model.
func jsonObject(s string) string {
	if i, j := strings.Index(s, "{"), strings.LastIndex(s, "}"); i >= 0 && j > i {
		return s[i : j+1]
	}
	return s
}

type jarvisRoute struct {
	Target  int    `json:"target"`
	Request string `json:"request"`
	Say     string `json:"say"`
}

// jarvisPersona is how Jarvis talks: the routing and reply prompts both end
// with it, so every spoken line is written by the same character.
const jarvisPersona = `How Jarvis speaks (every "say"):
- A calm, dry-witted, quietly confident assistant who knows the work. Never chatty, never servile, no "certainly" or "great question".
- Extremely short: 2 to 12 words. One beat, like a line in a film.
- Same language as the user (Turkish or English).
- Lead with tone tags in square brackets that the voice engine performs and never reads, e.g. [calm], [amused], [dry], [softly], [satisfied], [concerned], [chuckles], [sighs]. One or two tags, placed where the tone changes.
- Only what matters: the outcome, or the one thing the user must know or decide. No code, paths, numbers or lists unless that single fact is the point.
- Silence is often right: return an empty say when there is nothing worth saying aloud.`

// jarvis connects the controller to the axons on this machine.
type jarvis struct {
	key     string
	ctl     *voiceCtl
	pending atomic.Int32 // requests an agent is still working on
	mu      sync.Mutex
	talk    []string // the conversation so far, oldest first
}

// remember adds a line to the conversation Jarvis carries into every prompt,
// kept across restarts in jarvis/conversation.json.
func (j *jarvis) remember(line string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.talk == nil {
		if data, err := os.ReadFile(filepath.Join(jarvisDir(), "conversation.json")); err == nil {
			_ = json.Unmarshal(data, &j.talk)
		}
	}
	j.talk = append(j.talk, time.Now().Format("15:04 ")+clip(line))
	if len(j.talk) > 40 {
		j.talk = j.talk[len(j.talk)-40:]
	}
	if data, err := json.Marshal(j.talk); err == nil {
		_ = writeAtomic(filepath.Join(jarvisDir(), "conversation.json"), data)
	}
}

func (j *jarvis) conversation() string {
	j.remember("") // loads it on first use
	j.mu.Lock()
	defer j.mu.Unlock()
	j.talk = j.talk[:len(j.talk)-1]
	if len(j.talk) == 0 {
		return "Conversation so far: none yet.\n\n"
	}
	return "Conversation so far, oldest first (use it: names, what was asked, what was said):\n" + strings.Join(j.talk, "\n") + "\n\n"
}

// route picks the axon the words are for and delivers them to its inbox.
// It returns what Jarvis should say instead when they are for no axon.
func (j *jarvis) route(ctx context.Context, said string) (string, bool, error) {
	said = clip(said)
	agents := liveAxons()
	var list strings.Builder
	for _, a := range agents {
		state := "idle"
		if a.Busy {
			state = "busy"
		}
		fmt.Fprintf(&list, "- id %d: topic %q, folder %s, %s\n", a.PID, a.Topic, a.Cwd, state)
	}
	if list.Len() == 0 {
		list.WriteString("(none running)\n")
	}
	history := j.conversation()
	prompt := "You are Jarvis, the user's voice front for their running Axon coding agents, and a knowledgeable assistant: " +
		"answer general questions yourself from your own knowledge and from the conversation. " + history +
		"The user now said (Turkish or English): " + strconv.Quote(said) + "\n\nAgents:\n" + list.String() + "\n" +
		"Decide which agent it is for. Reply with JSON only: {\"target\": <agent id, or 0 if it is for you or matches none>, " +
		"\"request\": \"the request to send the agent, in the user's own words and language, without the agent's name\", " +
		"\"say\": \"what Jarvis says out loud now, or empty. When target is set say nothing (the request just goes). When target is 0, answer it.\"}\n\n" + jarvisPersona
	out, err := chat(ctx, j.key, prompt, true)
	if err != nil {
		return "", false, err
	}
	var r jarvisRoute
	if err := json.Unmarshal([]byte(jsonObject(out)), &r); err != nil {
		return "", false, fmt.Errorf("unreadable routing answer: %s", out)
	}
	fmt.Printf("heard %q -> %d\n", said, r.Target)
	j.remember("User: " + said)
	if r.Say != "" {
		j.remember("Jarvis: " + r.Say)
	}
	var to *jarvisPresence
	for i := range agents {
		if agents[i].PID == r.Target {
			to = &agents[i]
		}
	}
	if to == nil {
		return r.Say, false, nil
	}
	req := r.Request
	if req == "" {
		req = said
	}
	_ = os.MkdirAll(filepath.Join(jarvisDir(), "replies"), 0o700)
	reply := filepath.Join(jarvisDir(), "replies", strconv.Itoa(to.PID)+"-"+strconv.FormatInt(time.Now().UnixNano(), 36)+".txt")
	data, _ := json.Marshal(jarvisRequest{Text: req, Reply: reply})
	if err := writeAtomic(jarvisPath(to.PID, ".in.json"), data); err != nil {
		return "", false, err
	}
	fmt.Printf("sent to %s: %q\n", to.Topic, req)
	j.remember(fmt.Sprintf("Jarvis sent to agent %q: %s", to.Topic, req))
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
	return "", true, nil
}

// direct has Jarvis turn an agent's report into one spoken line, or none.
func (j *jarvis) direct(ctx context.Context, report string) (string, error) {
	j.remember("An agent reported: " + report)
	out, err := chat(ctx, j.key, j.conversation()+"A coding agent the user asked something just reported back (the last line above). Decide what Jarvis tells the user, if anything.\n\nReport:\n"+clip(report)+
		"\n\nReply with JSON only: {\"say\": \"...\"}\n\n"+jarvisPersona, true)
	if err != nil {
		return "", err
	}
	var v struct {
		Say string `json:"say"`
	}
	json.Unmarshal([]byte(jsonObject(out)), &v)
	if v.Say != "" {
		j.remember("Jarvis: " + v.Say)
	}
	return v.Say, nil
}

// saveFailed keeps a recording that never got through, for retry.
func saveFailed(wav []byte) {
	dir := filepath.Join(jarvisDir(), "failed")
	_ = os.MkdirAll(dir, 0o700)
	_ = os.WriteFile(filepath.Join(dir, time.Now().Format("20060102-150405.000")+".wav"), wav, 0o600)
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

func jarvisCmd(args []string) error {
	key := openRouterKey()
	if key == "" {
		return errors.New("OPENROUTER_API_KEY is not set in " + axon.EnvPath())
	}
	j := &jarvis{key: key}
	switch {
	case len(args) == 2 && args[0] == "-file": // test: route a recorded clip, speak, exit
		wav, err := os.ReadFile(args[1])
		if err != nil {
			return err
		}
		return runJarvisFile(j, wav)
	case len(args) > 0 && args[0] == "-demo":
		go jarvisDemo()
		return runJarvis(j, true)
	}
	return runJarvis(j, len(args) > 0 && args[0] == "-fg")
}

// jarvisDemo walks the HUD through every look so it can be judged.
func jarvisDemo() {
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
	jarvisDemo()
}
