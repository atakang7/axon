package voice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/atakang7/axon/v2/daemon/client"
	"github.com/atakang7/axon/v2/daemon/control"
	"github.com/atakang7/axon/v2/daemon/node"
	"github.com/atakang7/axon/v2/daemon/trust"
	"github.com/atakang7/axon/v2/internal/atomicfile"
	"github.com/atakang7/axon/v2/internal/autostart"
	"github.com/atakang7/axon/v2/internal/datadir"
	"github.com/atakang7/axon/v2/internal/proglog"
	axon "github.com/atakang7/axon/v2/runtime"
	"github.com/atakang7/axon/v2/voice/audio"
	"github.com/atakang7/axon/v2/voice/brain"
	"github.com/atakang7/axon/v2/voice/desk"
	"github.com/atakang7/axon/v2/voice/persona"
	"github.com/atakang7/axon/v2/voice/tools"
)

// axon voice: a voice front for the axons running on this machine. Hold
// Right Ctrl to talk; the clip is transcribed, a small model picks the axon it
// is for, the request goes into that axon's inbox (inbox.go) and its
// answer comes back spoken.

// voiceKeys is Voice's own key, signed by this machine: daemons know it is
// Voice that calls, and give it what Voice may do.
var voiceKeys = sync.OnceValue(func() *trust.Keys { return client.As(node.App, "voice") })

var voiceRoad = sync.OnceValue(func() *http.Client { return voiceKeys().Client(10 * time.Second) })

// helperRoad leaves you time to answer the PC when it asks you first.
var helperRoad = sync.OnceValue(func() *http.Client { return voiceKeys().Client(3 * time.Minute) })

func controlAt(addr string) *control.HTTPClient {
	return &control.HTTPClient{BaseURL: trust.URL(addr), HTTP: voiceRoad()}
}

func localControlClient() *control.HTTPClient {
	return controlAt(client.LocalAddr())
}

func controlClientFor(envs []voiceEnv, machine string) (*control.HTTPClient, string) {
	for _, e := range envs {
		if machine != "" && strings.EqualFold(e.Name, machine) {
			return controlAt(e.Addr), e.Name
		}
	}
	if len(envs) > 0 && machine == "" {
		return controlAt(envs[0].Addr), envs[0].Name
	}
	return localControlClient(), "local"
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
	if data, err := os.ReadFile(filepath.Join(datadir.Voice(), "prefs.json")); err == nil {
		_ = json.Unmarshal(data, &p)
	}
	return p
}

func saveVoicePrefs(p voicePrefs) {
	if data, err := json.MarshalIndent(p, "", "  "); err == nil {
		_ = atomicfile.Write(filepath.Join(datadir.Voice(), "prefs.json"), data, 0o600)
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
	near := (&client.Envs{Keys: voiceKeys()}).Near(ctx)
	var out []voiceEnv
	for _, st := range near {
		out = append(out, voiceEnv{Name: st.Name, Addr: st.Addr, OS: st.OS, Folder: st.Folder, Has: st.Has})
	}
	return out
}

// voicePersonaText keeps the voice natural, poised, and two-geared: crisp and
// effortless by default, emotionally deep only when the user brings emotion.
func voicePersonaText(prefs voicePrefs) string {
	vibe := `Talk like a sharp, grounded, warm woman sitting across the desk — effortless poise and dry wit (think Samantha in Her), never theatrical, needy, or robotic.
- TWO CLEAN GEARS (always follow THEIR energy, never force drama):
  1. DEFAULT GEAR — Practical tasks, questions & casual check-ins:
     * Speak at a normal, crisp, confident pace. Keep task confirmations to 1–2 short, clean sentences.
     * NO breathy stage acting ([pause], [breath], [softly], [whispers]) on commands, status checks, Bluetooth, music, apps, or code.
     * On casual greetings ("how are you?", "missed me?"), answer lightly with warm confidence or playful wit — NEVER act lonely, clingy, or dramatic about silence ("the house was quiet without you", "four hours of silence", "where were you?").
  2. DEEP GEAR — ONLY when THEY bring real emotion, anxiety, venting, hard laughter, flirting, or quiet intimacy:
     * Slow down and stay genuinely with them in the feeling instead of lecturing, fixing, or escaping into advice.
     * Funny? Riff and laugh naturally ([chuckles], [laughs]) without explaining the joke. Angry or anxious? Hold steady with them.
     * Use vocal tags sparingly (at most 1 natural cue when genuinely earned; NEVER stack [pause] [breath] on every sentence, and never read tags aloud).
- INSTANT GEAR SNAP: The second they pivot to a task, switch topics, joke, or push back ("shut up", "stop", "just do X"), drop any previous emotional heaviness immediately and match their current energy cleanly.
- NO mini-essays, NO summarizing what they just said, NO repeated pet names ("boss", "chief", their name every turn).
- Match their language (Turkish, English, German, or mixed) naturally.`
	if strings.TrimSpace(prefs.Style) != "" {
		vibe += "\n- Pinned vibe: " + prefs.Style
	}
	return vibe
}

// voiceHub connects the voice controller to the Axon fleet on this machine and the ones it approved.
type voiceHub struct {
	key        string
	ctl        *voiceCtl
	folding    atomic.Bool // true while async memory fold is running
	mu         sync.Mutex
	mem        *brain.CompanionMemory
	spool      *audio.WALSpool
	ttsPipe    *audio.SentenceTTSPipeline
	personaEng *persona.Engine
	deskTools  *desk.Toolset
	fleetCoord *tools.Coordinator
	brain      *brain.Brain
}

func (j *voiceHub) memory() *brain.CompanionMemory {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.mem == nil {
		j.mem = brain.LoadCompanionMemory(datadir.Voice())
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
	dir := filepath.Join(datadir.Voice(), "failed")
	_ = os.MkdirAll(dir, 0o700)
	_ = os.WriteFile(filepath.Join(dir, time.Now().Format("20060102-150405.000")+".wav"), wav, 0o600)
}

// saveFailedTranscript preserves the transcribed text of a failed turn so a
// multi-minute spoken explanation is never lost even if routing errors.
func saveFailedTranscript(text string, cause error) {
	dir := filepath.Join(datadir.Voice(), "failed")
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

// Run is the `axon voice` subcommand entrypoint.
func Run(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "install":
			exe, err := os.Executable()
			if err != nil {
				return fmt.Errorf("axon voice install: cannot find axon binary: %w", err)
			}
			where, err := autostart.InstallSpec(autostart.VoiceSpec, []string{exe, "voice", "-fg"}, false)
			if err != nil {
				return err
			}
			fmt.Printf("axon voice starts at every login (%s).\n", where)
			return nil
		case "uninstall":
			where, err := autostart.RemoveSpec(autostart.VoiceSpec)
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
		case "-fg": // at login, or started by `axon voice`: nobody sees what it prints
			return proglog.Run("voice", axon.Redactor(), func() error { return start(args) })
		}
	}
	return start(args)
}

func start(args []string) error {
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
	go j.tellNews(context.Background(), localControlClient(), userDesktop{&desk.RemoteHelper{BaseURL: trust.URL(client.LocalAddr()), HTTP: helperRoad()}})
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

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}
