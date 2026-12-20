package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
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
	jarvisHearModel  = "google/gemini-3.5-flash-lite"
	jarvisSpeakModel = "openai/gpt-audio-mini"
	jarvisVoice      = "marin"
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

// hear transcribes the clip and routes it in one call.
func hear(ctx context.Context, key string, wav []byte, agents []jarvisPresence) (jarvisHeard, error) {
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
		"The audio is the user speaking Turkish or English. Transcribe it exactly, then decide which agent it is for.\n\n" +
		"Agents:\n" + list.String() + "\n" +
		"Reply with JSON only: {\"transcript\": \"...\", \"target\": <agent id, or 0 if it is for you or matches none>, " +
		"\"request\": \"the request to send the agent, in the user's own words and language, without the agent's name\", " +
		"\"say\": \"if target is 0: a short spoken answer (e.g. what the agents are), else empty\"}"
	resp, err := openRouter(ctx, key, map[string]any{
		"model":           jarvisHearModel,
		"response_format": map[string]string{"type": "json_object"},
		"messages": []any{map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "text", "text": prompt},
			map[string]any{"type": "input_audio", "input_audio": map[string]string{"data": base64.StdEncoding.EncodeToString(wav), "format": "wav"}},
		}}},
	})
	if err != nil {
		return jarvisHeard{}, err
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
		return jarvisHeard{}, errors.New("no answer from " + jarvisHearModel)
	}
	text := out.Choices[0].Message.Content
	if i, j := strings.Index(text, "{"), strings.LastIndex(text, "}"); i >= 0 && j > i {
		text = text[i : j+1]
	}
	var h jarvisHeard
	if err := json.Unmarshal([]byte(text), &h); err != nil {
		return jarvisHeard{}, fmt.Errorf("unreadable routing answer: %s", text)
	}
	return h, nil
}

// voice turns text into 24 kHz 16-bit mono PCM. summarize asks for a short
// spoken summary instead of the text read verbatim.
func voice(ctx context.Context, key, text string, summarize bool) ([]byte, error) {
	sys := "You are Jarvis, a warm, calm companion. Say exactly the user's text, nothing else. Use the text's language."
	if summarize {
		sys = "You are Jarvis, a warm, calm companion. The user's text is a coding agent's report. Tell the user what it says in one or two short spoken sentences, in the report's language. No code, no paths."
	}
	resp, err := openRouter(ctx, key, map[string]any{
		"model": jarvisSpeakModel, "modalities": []string{"text", "audio"}, "stream": true,
		"audio":    map[string]string{"voice": jarvisVoice, "format": "pcm16"},
		"messages": []any{map[string]string{"role": "system", "content": sys}, map[string]string{"role": "user", "content": text}},
	})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var pcm []byte
	s := bufio.NewScanner(resp.Body)
	s.Buffer(make([]byte, 1<<16), 1<<24)
	for s.Scan() {
		line, ok := strings.CutPrefix(s.Text(), "data: ")
		if !ok || line == "[DONE]" {
			continue
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Audio struct {
						Data string `json:"data"`
					} `json:"audio"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if json.Unmarshal([]byte(line), &chunk) != nil {
			continue
		}
		for _, c := range chunk.Choices {
			if d, err := base64.StdEncoding.DecodeString(c.Delta.Audio.Data); err == nil {
				pcm = append(pcm, d...)
			}
		}
	}
	return pcm, s.Err()
}

// HUD states; the platform HUD draws them, elsewhere they go nowhere.
const (
	hudHidden = iota
	hudListen
	hudThink
	hudSent
	hudSpeak
	hudError
)

var hudShow = func(state int, text, sub string, hold time.Duration) {}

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
		return string(r[:n]) + "â€¦"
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
		hudShow(hudSpeak, s.label, short(s.text, 90), 0)
		play(pcm, 24000)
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
	hudShow(hudSent, short(req, 70), "â†’ "+to.Topic, 3*time.Second)
	go func() {
		defer close(done)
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
	return runJarvis(j, len(args) > 0 && args[0] == "-fg")
}
