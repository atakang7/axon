// Package voice is the agent behind Axon Voice: it answers in words meant to be
// heard, remembers the person, and hands real work to other agents. It runs in
// a process of its own and speaks ACP.
package voice

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/atakang7/axon/v2/acp/key"
	"log"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/agents/voice/brain"
	"github.com/atakang7/axon/v2/agents/voice/desk"
	"github.com/atakang7/axon/v2/agents/voice/internal/atomicfile"
	"github.com/atakang7/axon/v2/agents/voice/persona"
	"github.com/atakang7/axon/v2/agents/voice/tools"
	axon "github.com/atakang7/axon/v2/runtime"
)

// folder is where the agent keeps what it remembers.
func folder() string { return filepath.Join(filepath.Dir(key.Credentials()), "voice") }

// mind is the one conversation this process holds.
type mind struct {
	brain *brain.Brain
	key   string
	say   func(text string) // outside a turn
	quiet func(bool)        // the person wants no news, or wants it again

	folding atomic.Bool
	work    sync.WaitGroup
}

func newMind(key string, say func(string), quiet func(bool)) (*mind, error) {
	h, err := home.Open("voice")
	if err != nil {
		return nil, err
	}
	within := func(d time.Duration) *http.Client { return &http.Client{Transport: h.HTTP.Transport, Timeout: d} }
	m := &mind{key: key, say: say, quiet: quiet}
	hands := desk.NewDefaultToolset(
		// Long enough for the person to answer the PC when it asks first.
		&desk.RemoteHelper{BaseURL: h.URL, HTTP: within(3 * time.Minute), Later: say},
		func(label string, _ time.Duration) { say("Time's up: " + label + ".") },
		openRouterVisionChecker(key))
	hands.Timers = &desk.RemoteTimers{BaseURL: h.URL, HTTP: within(10 * time.Second), Fallback: hands.Timers}
	// Only daemons talk to other machines: this one is asked for all of them.
	fleet := func(machine string) *home.FleetClient {
		return &home.FleetClient{BaseURL: h.URL, HTTP: within(10 * time.Second), Machine: machine}
	}
	m.brain = &brain.Brain{
		Model:   &openRouterStreamToolModel{key: key},
		Memory:  brain.LoadCompanionMemory(folder()),
		Persona: persona.Open(folder(), userName()),
		Desk:    hands,
		Fleet: &tools.Coordinator{
			Local: fleet(""),
			Resolve: func(machine string) (home.Fleet, string) {
				if machine == "" {
					return fleet(""), "local"
				}
				return fleet(machine), machine
			},
			Sessions: tools.NewSessionBridge(h.URL, h.HTTP),
		},
		Agent:       pickedAgent,
		GetPrefs:    loadManners,
		SavePrefs:   m.saveManners,
		OnFoldReady: m.fold,
		TraceSettings: func() axon.Settings {
			if s, err := axon.Load(); err == nil {
				return s
			}
			return axon.DefaultSettings()
		},
	}
	return m, nil
}

// loadManners is how the person wants to be spoken to.
func loadManners() brain.VoicePrefs {
	var p brain.VoicePrefs
	data, err := atomicfile.Read(filepath.Join(folder(), "manners.json"))
	if err != nil { // where it was before the agent had a process of its own
		data, _ = atomicfile.Read(filepath.Join(folder(), "prefs.json"))
	}
	_ = json.Unmarshal(data, &p)
	return p
}

func (m *mind) saveManners(p brain.VoicePrefs) {
	data, err := json.MarshalIndent(p, "", "  ")
	if err == nil {
		err = os.MkdirAll(folder(), 0o700)
	}
	if err == nil {
		err = atomicfile.Write(filepath.Join(folder(), "manners.json"), data, 0o600)
	}
	if err != nil {
		log.Printf("your voice settings were not saved: %v", err)
	}
	m.quiet(p.NotificationsMuted)
}

// spoke remembers what the window said without being asked.
func (m *mind) spoke(text string) {
	m.brain.Memory.Record(time.Now(), "Axon Voice", strings.TrimSpace(text))
	m.fold()
}

// fold shortens the older part of the conversation while nobody waits.
func (m *mind) fold() {
	prompt, ok := m.brain.Memory.FoldPrompt()
	if !ok || !m.folding.CompareAndSwap(false, true) {
		return
	}
	m.work.Go(func() {
		defer m.folding.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		out, err := chat(ctx, m.key, prompt, true)
		if err != nil {
			return
		}
		var folded struct {
			Digest string   `json:"digest"`
			Facts  []string `json:"facts"`
		}
		if json.Unmarshal([]byte(jsonObject(out)), &folded) == nil {
			m.brain.Memory.ApplyFold(folded.Digest, folded.Facts)
			m.brain.Persona.RecordFold(folded.Digest, folded.Facts)
		}
	})
}

// keepBenching measures the providers now and every six hours.
func (m *mind) keepBenching(ctx context.Context) {
	for ctx.Err() == nil {
		benchProviders(ctx, m.key)
		select {
		case <-ctx.Done():
		case <-time.After(benchEvery):
		}
	}
}

// userName is what the person is called until told otherwise: AXON_USER_NAME,
// or the first name on this computer's account.
func userName() string {
	if name := axon.String("AXON_USER_NAME"); name != "" {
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

var errNoKey = errors.New("OPENROUTER_API_KEY is not set in " + axon.EnvPath())
