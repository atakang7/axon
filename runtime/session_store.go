package axon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"time"
)

// SessionStore is the bridge between the loop and wherever sessions live. A
// name is the store's own word for one session (a file store uses the file's
// path); the runtime passes it back as it got it. A session given no store
// lives in memory.
//
// A store that is also an io.Closer is closed with its agent.
type SessionStore interface {
	// Load returns the session saved under name, or fs.ErrNotExist.
	Load(name string) ([]byte, error)
	Save(name string, session []byte) error
	// SetAside keeps what is saved under name under another one that carries
	// label, and frees name. It returns where the session is now, "" when
	// nothing was saved.
	SetAside(name, label string) (kept string, err error)
	// List describes every saved session, newest first.
	List() ([]SessionMeta, error)
}

// SessionOpen is what a session plug gets to open its store.
type SessionOpen struct {
	Settings Settings
	// Fresh says the run starts a new session, so the saved one is only moved
	// aside and an older copy of it will do.
	Fresh bool
	// Tell shows the user a notice, now or later, from any goroutine.
	Tell func(text string)
}

// OpenSessions opens a session plug's store and names the session this run
// belongs to.
type OpenSessions func(SessionOpen) (store SessionStore, name string, err error)

var (
	sessionPlugsMu sync.RWMutex
	sessionPlugs   = map[string]OpenSessions{}
)

// RegisterSessions makes a store available as storage.sessions.use: <use>.
func RegisterSessions(use string, open OpenSessions) {
	sessionPlugsMu.Lock()
	defer sessionPlugsMu.Unlock()
	sessionPlugs[use] = open
}

func sessionPlug(use string) (OpenSessions, bool) {
	sessionPlugsMu.RLock()
	defer sessionPlugsMu.RUnlock()
	open, ok := sessionPlugs[use]
	return open, ok
}

// sessionPlugNames lists every accepted storage.sessions.use, for messages.
func sessionPlugNames() string {
	sessionPlugsMu.RLock()
	defer sessionPlugsMu.RUnlock()
	names := []string{"ram"}
	for use := range sessionPlugs {
		names = append(names, use)
	}
	slices.Sort(names[1:])
	return strings.Join(names, ", ")
}

func newSession(store SessionStore, name string) *Session {
	s := &Session{ID: fmt.Sprintf("%d", time.Now().UnixNano()), StartedAt: time.Now(), store: store, name: name}
	s.ensure()
	return s
}

// NewMemorySession starts a session that is never saved.
func NewMemorySession() *Session { return newSession(nil, "") }

// OpenSession loads the session store keeps under name, or starts one there.
// A saved session that cannot be parsed is set aside, never replaced: it is
// the only record of what happened. One that cannot be read at all is an error.
func OpenSession(store SessionStore, name string) (*Session, error) {
	data, err := store.Load(name)
	if errors.Is(err, fs.ErrNotExist) {
		return newSession(store, name), nil
	}
	if err != nil {
		return nil, fmt.Errorf("agent: the saved session could not be read: %w", err)
	}
	s := &Session{}
	if perr := json.Unmarshal(data, s); perr != nil {
		kept, err := store.SetAside(name, fmt.Sprintf("unreadable-%d", time.Now().Unix()))
		if err != nil {
			return nil, fmt.Errorf("agent: the saved session could not be read (%w) or set aside: %w", perr, err)
		}
		s = newSession(store, name)
		s.notice = "The saved session could not be read, so this is a new one. The old one is kept at " + kept
		return s, nil
	}
	s.store, s.name = store, name
	s.ensure()
	s.assignIDs()
	return s, nil
}

// SessionsOf opens the store an agent's sessions live in, to list them without
// running the agent. It is nil when its sessions are not saved.
func SessionsOf(m *Manifest, settings Settings) (SessionStore, error) {
	open, ok := sessionPlug(m.Storage.Sessions.Use)
	if !ok {
		return nil, nil
	}
	store, _, err := open(SessionOpen{Settings: settings.WithDefaults(), Tell: func(string) {}})
	return store, err
}

// Path returns the name the session is saved under, "" for one in memory.
func (s *Session) Path() string { return s.name }

// Reset starts the session over in the same place.
func (s *Session) Reset() {
	cwd, inMemory, runner := s.Cwd, s.store == nil, s.runner
	*s = Session{ID: fmt.Sprintf("%d", time.Now().UnixNano()), StartedAt: time.Now(), store: s.store, name: s.name, runner: runner}
	if inMemory {
		s.Cwd = cwd
	}
	s.ensure()
}

// Save hands the session to its store.
func (s *Session) Save() error {
	s.ensure()
	if s.store == nil {
		return nil
	}
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return s.store.Save(s.name, data)
}

// SessionMeta describes one saved session, for a picker to show. The JSON
// fields are the saved session's own, so a store can read them straight off it.
type SessionMeta struct {
	ID        string    `json:"id"`
	Cwd       string    `json:"cwd"`
	StartedAt time.Time `json:"started_at"`
	Title     string    `json:"title,omitempty"`
	Turn      int       `json:"turn,omitempty"`
	// Path is the name the session is saved under.
	Path      string    `json:"-"`
	UpdatedAt time.Time `json:"-"`
	Current   bool      `json:"-"`
}

// Sessions lists the sessions saved where this agent's own is, newest first.
func (a *Agent) Sessions() []SessionMeta {
	if a.session == nil || a.session.store == nil {
		return nil
	}
	metas, err := a.session.store.List()
	if err != nil {
		return nil
	}
	for i := range metas {
		metas[i].Current = metas[i].Path == a.session.name
	}
	return metas
}

// SwitchSession replaces the agent's session with the one saved under name,
// starting one there when none is, and ends the background shells of the
// session being left. On an error the agent keeps the session it has.
func (a *Agent) SwitchSession(name string) error {
	if name == "" {
		return errors.New("agent: SwitchSession requires a path")
	}
	if a.session.store == nil {
		return errors.New("agent: this agent's sessions are not saved")
	}
	sess, err := OpenSession(a.session.store, name)
	if err != nil {
		return err
	}

	a.shells.KillAll()

	a.session = sess
	if a.tracer != nil {
		a.tracer.session = sess
	}
	a.initSessionMessages()

	a.keptTokens = 0
	a.rebindTools()
	a.noteActivity()
	a.tellSessionNotice()

	return nil
}

// tellSessionNotice shows what opening the session has to say, once.
func (a *Agent) tellSessionNotice() {
	if text := a.session.notice; text != "" {
		a.session.notice = ""
		a.emit(context.Background(), Event{Kind: KindInfo, Text: text})
	}
}
