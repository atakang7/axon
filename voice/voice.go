// Package voice is Axon Voice, the ears and the mouth: it hears you, sends what
// you said to an agent, and speaks what the agent answers. It knows Axon only
// by the contract.
package voice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/acp/key"
	"github.com/atakang7/axon/v2/acp/piece"
	"github.com/atakang7/axon/v2/voice/audio"
)

// Launcher is what Voice leaves to the axon command.
type Launcher struct {
	// Open is a line to an agent; it starts the daemon when none runs.
	Open func(context.Context, home.LineAsk) (io.ReadWriteCloser, error)
	// AtLogin has Voice start at every login, or not any more, and says where
	// that is kept. os.ErrNotExist means it was not.
	AtLogin func(on bool) (where string, err error)
	// Start starts Voice on its own, apart from this terminal.
	Start func() error
	// Replaced is told how Voice makes way for a newer one.
	Replaced func(leave func() bool)
}

// axonHome is this machine's daemon, as it lets Voice in.
var axonHome = sync.OnceValues(func() (*home.Home, error) { return home.Open("voice") })

// within is the road to the daemon for a call that may take d.
func within(d time.Duration) *http.Client {
	h, err := axonHome()
	if err != nil {
		return &http.Client{Timeout: d}
	}
	return &http.Client{Transport: h.HTTP.Transport, Timeout: d}
}

func fleet() *home.FleetClient {
	return &home.FleetClient{BaseURL: "https://" + home.Addr(), HTTP: within(10 * time.Second)}
}

// secretsFile is the person's .env, where the key to the speech models is.
func secretsFile() string {
	if path := os.Getenv("AXON_ENV"); path != "" {
		return path
	}
	return filepath.Join(key.Config(), ".env")
}

// folder is where Voice keeps its own things.
func folder() string { return filepath.Join(filepath.Dir(secretsFile()), "voice") }

type voicePrefs struct {
	NotificationsMuted bool   `json:"notifications_muted,omitempty"`
	Agent              string `json:"agent,omitempty"` // the axon.yaml picked; "" is the built-in agent
}

func loadVoicePrefs() voicePrefs {
	var p voicePrefs
	if data, err := os.ReadFile(filepath.Join(folder(), "prefs.json")); err == nil {
		_ = json.Unmarshal(data, &p)
	}
	return p
}

func saveVoicePrefs(p voicePrefs) error {
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(folder(), 0o700); err != nil {
		return err
	}
	return audio.WriteFile(filepath.Join(folder(), "prefs.json"), data)
}

// voiceHub holds what one running Voice is made of.
type voiceHub struct {
	key   string
	with  Launcher
	ctl   *voiceCtl
	agent *agent

	mu      sync.Mutex
	spool   *audio.WALSpool
	ttsPipe *audio.SentenceTTSPipeline
}

func newHub(key string, with Launcher) *voiceHub {
	j := &voiceHub{key: key, with: with}
	j.agent = &agent{
		dial: with.Open,
		say: func(text string) {
			if j.ctl != nil {
				j.ctl.post(vevent{kind: evSpeak, text: text})
			}
		},
		quiet: func(on bool) {
			if p := loadVoicePrefs(); p.NotificationsMuted != on {
				p.NotificationsMuted = on
				if err := saveVoicePrefs(p); err != nil {
					log.Printf("axon voice: your settings were not saved: %v", err)
				}
			}
		},
	}
	return j
}

// saveFailed keeps a recording that never got through, for retry.
func saveFailed(wav []byte) {
	dir := filepath.Join(folder(), "failed")
	_ = os.MkdirAll(dir, 0o700)
	_ = os.WriteFile(filepath.Join(dir, time.Now().Format("20060102-150405.000")+".wav"), wav, 0o600)
}

// saveFailedTranscript preserves the transcribed text of a failed turn so a
// multi-minute spoken explanation is never lost even if routing errors.
func saveFailedTranscript(text string, cause error) {
	dir := filepath.Join(folder(), "failed")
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

// Main is the program axon-voice.
func Main(args []string) error {
	return Run(args, Launcher{
		Open: piece.Open,
		AtLogin: func(on bool) (string, error) {
			args := []string{"login", "off", "voice"}
			if on {
				args = []string{"login", "on", "voice", "-fg"}
			}
			where, err := piece.Ask(context.Background(), piece.Launcher, args...)
			if err == nil && where == "" {
				err = os.ErrNotExist
			}
			return where, err
		},
		Start: func() error {
			_, err := piece.Start(piece.Launcher, "voice", "-fg")
			return err
		},
		Replaced: piece.OnReplaced,
	})
}

// Run does what args say with Voice.
func Run(args []string, with Launcher) error {
	if len(args) > 0 {
		switch args[0] {
		case "install":
			where, err := with.AtLogin(true)
			if err != nil {
				return err
			}
			fmt.Printf("axon voice starts at every login (%s).\n", where)
			return nil
		case "uninstall":
			where, err := with.AtLogin(false)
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
		case "-agent":
			if len(args) != 2 {
				return errors.New("usage: axon voice -agent <axon.yaml | default>")
			}
			return pickAgent(args[1], with.Open)
		case "-fg": // at login, or started by `axon voice`: nobody sees what it prints
			return start(args, with)
		}
	}
	return start(args, with)
}

func start(args []string, with Launcher) error {
	key := openRouterKey()
	if key == "" {
		return errors.New("OPENROUTER_API_KEY is not set in " + secretsFile())
	}
	j := newHub(key, with)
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
	case len(args) == 0 || args[0] != "-fg":
		return runVoice(j, false)
	}
	go j.tellNews(context.Background(), fleet(), userDesktop{})
	go watchWorking(context.Background(), fleet(), func(n int) { hudWorking(n) })
	return runVoice(j, true)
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
