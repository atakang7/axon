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
	"time"

	axon "github.com/atakang7/axon/v2"
)

// axon jarvis: a voice front for the axons running on this machine. A key
// toggles the mic; one model call hears the clip and picks the axon it is
// for; the request goes into that axon's inbox (jarvis_inbox.go) and its
// answer comes back spoken.

const (
	jarvisHearModel  = "fish-audio/transcribe-2-pro:free"
	jarvisRouteModel = "deepseek/deepseek-v4.1-flash-1214"
	jarvisSpeakModel = "fish-audio/s3-pro:free"
	jarvisSpeakRate  = 44100
	jarvisVoice      = "711cf3ed00ab441a8f54a45058047b7a" // Fish library "Verity"; JARVIS_VOICE overrides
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

func openRouter(ctx context.Context, key string, body map[string]any) (*http.Response, error) {
	data, _ := json.Marshal(body)
	req, _ := http.NewRequestWithContext(ctx, "POST", "https://openrouter.ai/api/v1/chat/completions", bytes.NewReader(data))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		msg, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return nil, fmt.Errorf("openrouter %d: %s", resp.StatusCode, msg)
	}
	return resp, nil
}

type jarvisHeard struct {
	Transcript string `json:"transcript"`
	Target     int    `json:"target"`
	Request    string `json:"request"`
	Say        string `json:"say"`
}

// postAudio calls an OpenRouter audio endpoint and returns the body.
func postAudio(ctx context.Context, key, path, ctype string, body io.Reader) ([]byte, error) {
	req, _ := http.NewRequestWithContext(ctx, "POST", "https://openrouter.ai/api/v1/audio/"+path, body)
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", ctype)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("openrouter %d: %s", resp.StatusCode, data)
	}
	return data, err
}

var speakerTag = regexp.MustCompile(`<\|[^|]*\|>`)

// transcribe turns the clip into text with the speech model.
func transcribe(ctx context.Context, key string, wav []byte) (string, error) {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	mw.WriteField("model", jarvisHearModel)
	fw, _ := mw.CreateFormFile("file", "clip.wav")
	fw.Write(wav)
	mw.Close()
	data, err := postAudio(ctx, key, "transcriptions", mw.FormDataContentType(), &body)
	if err != nil {
		return "", err
	}
	var out struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return "", err
	}
	return strings.TrimSpace(speakerTag.ReplaceAllString(out.Text, "")), nil
}

// chat runs one text-only call on the routing model.
func chat(ctx context.Context, key, prompt string, asJSON bool) (string, error) {
	body := map[string]any{"model": jarvisRouteModel, "messages": []any{map[string]string{"role": "user", "content": prompt}},
		"reasoning": map[string]any{"enabled": false}, "provider": map[string]any{"sort": "latency"}}
	if asJSON {
		body["response_format"] = map[string]string{"type": "json_object"}
	}
	resp, err := openRouter(ctx, key, body)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || len(out.Choices) == 0 {
		return "", errors.New("no answer from " + jarvisRouteModel)
	}
	return out.Choices[0].Message.Content, nil
}

// hear transcribes the clip, then routes the words to an agent.
func hear(ctx context.Context, key string, wav []byte, agents []jarvisPresence) (jarvisHeard, error) {
	said, err := transcribe(ctx, key, wav)
	if err != nil {
		return jarvisHeard{}, err
	}
	if said == "" {
		return jarvisHeard{}, errors.New("heard nothing")
	}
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
	prompt := "You are Jarvis, the user's voice front for their running Axon coding agents. " +
		"The user said (Turkish or English): " + strconv.Quote(said) + "\n\nAgents:\n" + list.String() + "\n" +
		"Decide which agent it is for. Reply with JSON only: {\"target\": <agent id, or 0 if it is for you or matches none>, " +
		"\"request\": \"the request to send the agent, in the user's own words and language, without the agent's name\", " +
		"\"say\": \"what Jarvis says out loud now, or empty. When target is set say nothing (the request just goes). When target is 0, answer it.\"}\n\n" + jarvisPersona
	text, err := chat(ctx, key, prompt, true)
	if err != nil {
		return jarvisHeard{Transcript: said}, err
	}
	if i, j := strings.Index(text, "{"), strings.LastIndex(text, "}"); i >= 0 && j > i {
		text = text[i : j+1]
	}
	var h jarvisHeard
	if err := json.Unmarshal([]byte(text), &h); err != nil {
		return jarvisHeard{Transcript: said}, fmt.Errorf("unreadable routing answer: %s", text)
	}
	h.Transcript = said
	return h, nil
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

// voice turns text into 16-bit mono PCM at jarvisSpeakRate. A coding agent's
// report goes through Jarvis first, who may decide it needs no words at all;
// then voice returns nil.
func voice(ctx context.Context, key, text string, report bool) ([]byte, error) {
	if report {
		out, err := chat(ctx, key, "A coding agent the user asked something just reported back. Decide what Jarvis tells the user, if anything.\n\nReport:\n"+text+
			"\n\nReply with JSON only: {\"say\": \"...\"}\n\n"+jarvisPersona, true)
		if err != nil {
			return nil, err
		}
		var v struct {
			Say string `json:"say"`
		}
		if i, j := strings.Index(out, "{"), strings.LastIndex(out, "}"); i >= 0 && j > i {
			json.Unmarshal([]byte(out[i:j+1]), &v)
		}
		text = v.Say
	}
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	ref := jarvisVoice
	if v := os.Getenv("JARVIS_VOICE"); v != "" {
		ref = v
	}
	body, _ := json.Marshal(map[string]string{"model": jarvisSpeakModel, "voice": ref, "input": text, "response_format": "pcm"})
	return postAudio(ctx, key, "speech", "application/json", bytes.NewReader(body))
}

// HUD states; the platform HUD draws them, elsewhere they go nowhere.
const (
	hudHidden = iota
	hudListen
	hudThink
	hudSent
	hudSpeak
	hudError
	hudWork
)

var (
	hudShow    = func(state int, text, sub string, hold time.Duration) {}
	hudPending = func(delta int) {}            // requests agents are working on
	hudVoice   = func(pcm []byte, rate int) {} // the answer about to play
)

// jarvis is the state shared by the platform's key and audio code.
type jarvis struct {
	key   string
	speak chan speech
}

type speech struct {
	text, label string
	summarize   bool
}

func short(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "\u2026"
	}
	return s
}

func (j *jarvis) say(label, text string, summarize bool) {
	select {
	case j.speak <- speech{text, label, summarize}:
	default:
	}
}

// speaker plays queued speech one at a time.
func (j *jarvis) speaker(play func(pcm []byte, rate int)) {
	for s := range j.speak {
		pcm, err := voice(context.Background(), j.key, s.text, s.summarize)
		if err != nil {
			fmt.Println("voice:", err)
			continue
		}
		if len(pcm) == 0 { // Jarvis chose silence
			continue
		}
		hudVoice(pcm, jarvisSpeakRate)
		hudShow(hudSpeak, s.label, short(s.text, 90), 0)
		play(pcm, jarvisSpeakRate)
		hudShow(hudHidden, "", "", 0)
	}
}

// handle takes one recorded clip from hearing to delivery.
func (j *jarvis) handle(pcm []byte) {
	if len(pcm) < jarvisRate/2 { // under ~0.25 s: an accidental tap
		return
	}
	j.handleWav(wavBytes(pcm, jarvisRate))
}

// handleWav routes one clip. It returns once the request is delivered; done
// is closed once the answer has been spoken (or there is none to wait for).
func (j *jarvis) handleWav(wav []byte) (done chan struct{}) {
	done = make(chan struct{})
	start := time.Now()
	hudShow(hudThink, "Thinking", "", 0)
	agents := liveAxons()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	h, err := hear(ctx, j.key, wav, agents)
	if err != nil {
		fmt.Println("hear:", err)
		hudShow(hudError, "Couldn't hear that", short(err.Error(), 80), 3*time.Second)
		close(done)
		return done
	}
	fmt.Printf("heard in %s: %q -> %d\n", time.Since(start).Round(time.Millisecond), h.Transcript, h.Target)
	var to *jarvisPresence
	for i := range agents {
		if agents[i].PID == h.Target {
			to = &agents[i]
		}
	}
	if to == nil {
		if h.Say != "" {
			j.say("Jarvis", h.Say, false)
		} else {
			hudShow(hudError, short(h.Transcript, 60), "No axon matched", 3*time.Second)
		}
		close(done)
		return done
	}
	req := h.Request
	if req == "" {
		req = h.Transcript
	}
	_ = os.MkdirAll(filepath.Join(jarvisDir(), "replies"), 0o700)
	reply := filepath.Join(jarvisDir(), "replies", strconv.Itoa(to.PID)+"-"+strconv.FormatInt(time.Now().UnixNano(), 36)+".txt")
	data, _ := json.Marshal(jarvisRequest{Text: req, Reply: reply})
	if err := writeAtomic(jarvisPath(to.PID, ".in.json"), data); err != nil {
		fmt.Println("send:", err)
		hudShow(hudError, "Couldn't reach "+to.Topic, short(err.Error(), 80), 3*time.Second)
		close(done)
		return done
	}
	fmt.Printf("sent to %s: %q\n", to.Topic, req)
	hudPending(1)
	hudShow(hudSent, short(req, 70), "\u2192 "+to.Topic, 1200*time.Millisecond)
	go func() {
		defer close(done)
		defer hudPending(-1)
		for pidAlive(to.PID) {
			if b, err := os.ReadFile(reply); err == nil {
				os.Remove(reply)
				fmt.Printf("%s answered\n", to.Topic)
				j.say(to.Topic, to.Topic+": "+string(b), true)
				return
			}
			time.Sleep(500 * time.Millisecond)
		}
	}()
	return done
}

func jarvisCmd(args []string) error {
	key := openRouterKey()
	if key == "" {
		return errors.New("OPENROUTER_API_KEY is not set in " + axon.EnvPath())
	}
	j := &jarvis{key: key, speak: make(chan speech, 4)}
	if len(args) == 2 && args[0] == "-file" { // test: route a recorded clip, speak, exit
		wav, err := os.ReadFile(args[1])
		if err != nil {
			return err
		}
		spoken := make(chan struct{})
		go func() { j.speaker(playPCM); close(spoken) }()
		<-j.handleWav(wav)
		close(j.speak)
		<-spoken
		return nil
	}
	if len(args) > 0 && args[0] == "-demo" {
		go jarvisDemo()
		return runJarvis(j, true)
	}
	return runJarvis(j, len(args) > 0 && args[0] == "-fg")
}

// jarvisDemo walks the HUD through every state so its look can be judged.
func jarvisDemo() {
	time.Sleep(3 * time.Second)
	for {
		hudShow(hudListen, "", "", 3*time.Second)
		time.Sleep(3 * time.Second)
		hudShow(hudThink, "", "", 0)
		time.Sleep(2500 * time.Millisecond)
		hudPending(1)
		hudShow(hudSent, "", "", 1200*time.Millisecond)
		time.Sleep(4 * time.Second)
		hudPending(-1)
		hudShow(hudSpeak, "", "", 3*time.Second)
		time.Sleep(3 * time.Second)
		hudShow(hudError, "", "", 1500*time.Millisecond)
		time.Sleep(3 * time.Second)
	}
}
