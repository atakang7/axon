// Package stream is what Axon knows, as one stream of signals in one file.
//
// A signal says that something is so since a moment, or no longer. The newest
// word about a key holds. Saying is adding a line, and what is known is what the
// lines add up to. Any process may speak; one at a time has the file (a lock
// beside it, which the system takes back from one that dies). The user's other
// machines hold the same stream: two of them that met know the same, in
// whatever order they heard it.
package stream

import (
	"bytes"
	"cmp"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"
)

// Signal is one thing that is so.
type Signal struct {
	Key   string          `json:"k"`
	At    time.Time       `json:"at"`
	Until time.Time       `json:"until,omitzero"` // nobody needs it after this
	Gone  bool            `json:"gone,omitempty"`
	Value json.RawMessage `json:"v,omitempty"`
}

// Read puts what the signal says into v.
func (s Signal) Read(v any) error { return json.Unmarshal(s.Value, v) }

func (s Signal) over(now time.Time) bool { return !s.Until.IsZero() && now.After(s.Until) }

// after orders two words about the same key, on every machine the same way.
func (s Signal) after(o Signal) bool {
	gone := func(s Signal) int {
		if s.Gone {
			return 1
		}
		return 0
	}
	return cmp.Or(s.At.Compare(o.At), cmp.Compare(gone(s), gone(o)), bytes.Compare(s.Value, o.Value), s.Until.Compare(o.Until)) > 0
}

// Stream is the file and what it adds up to.
type Stream struct {
	file string // "" is none

	mu     sync.Mutex
	known  map[string]Signal
	info   os.FileInfo     // the file that was read
	mark   []byte          // how it starts
	read   int64           // up to here
	owed   []Signal        // known, but not in the file yet
	trying bool            // to write what is owed
	closed map[string]bool // files that could not be opened, however long it waited
	hear   []listener
	told   []Signal         // for the listeners
	clock  func() time.Time // nil is the computer's
	last   time.Time        // when something was last said here
}

type listener struct {
	prefix string
	f      func(Signal)
}

const (
	slack   = 256 << 10 // bytes of old words before the file is written anew
	markLen = 32        // bytes that tell one file from another
)

// owedEvery is how long to wait before what could not be written is tried again.
var owedEvery = 5 * time.Second

var (
	openMu sync.Mutex
	open   = map[string]*Stream{}
)

// Open is the stream kept in file: one for the whole process.
func Open(file string) *Stream {
	openMu.Lock()
	defer openMu.Unlock()
	if s := open[file]; s != nil {
		return s
	}
	s := New()
	s.file = file
	open[file] = s
	return s
}

// New is a stream that lasts as long as the process.
func New() *Stream { return &Stream{known: map[string]Signal{}} }

// Say makes key so from now on.
func (s *Stream) Say(key string, value any) error { return s.SayUntil(key, value, time.Time{}) }

// SayUntil is Say for what nobody needs to know after a time.
func (s *Stream) SayUntil(key string, value any, until time.Time) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return s.say(Signal{Key: key, Value: raw, Until: until})
}

// Forget makes key no longer so, here and on the user's other machines. Until
// says when no machine can still believe it; zero is never.
func (s *Stream) Forget(key string, until time.Time) error {
	return s.say(Signal{Key: key, Gone: true, Until: until})
}

// tick is now, but later than what was said before: a slow clock shows several
// things one time, and what was said last has to be seen to be last. A clock
// that was set back is believed.
func (s *Stream) tick() time.Time {
	now := time.Now()
	if s.clock != nil {
		now = s.clock()
	}
	now = now.UTC().Round(0)
	if !now.After(s.last) && s.last.Sub(now) < time.Second {
		now = s.last.Add(time.Nanosecond)
	}
	s.last = now
	return now
}

// Keep is Say for what nobody can be told is not written down, such as what the
// user just said. While the file can't be written, it is so in this process, and
// goes into the file as soon as that works again.
func (s *Stream) Keep(key string, value any) { s.KeepUntil(key, value, time.Time{}) }

// KeepUntil is Keep for what nobody needs to know after a time.
func (s *Stream) KeepUntil(key string, value any, until time.Time) {
	raw, err := json.Marshal(value)
	if err != nil {
		return
	}
	s.keep(Signal{Key: key, Value: raw, Until: until})
}

// Drop is Forget the way Keep is Say: it is gone here at once, also while the
// file can't be written.
func (s *Stream) Drop(key string, until time.Time) {
	s.keep(Signal{Key: key, Gone: true, Until: until})
}

func (s *Stream) keep(n Signal) {
	defer s.tell()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.write(n) != nil {
		n.At = s.after(s.known[n.Key])
		s.know(n)
		s.owe(n)
	}
}

// owe remembers what is known but could not be written, and tries again.
func (s *Stream) owe(more ...Signal) {
	s.owed = append(s.owed, more...)
	if s.trying {
		return
	}
	s.trying = true
	time.AfterFunc(owedEvery, func() {
		defer s.tell()
		s.mu.Lock()
		defer s.mu.Unlock()
		defer s.alone()()
		s.trying = false
		owed := s.owed
		s.owed = nil
		if s.readNew() != nil || s.append(owed...) != nil {
			s.owe(owed...)
		}
	})
}

func (s *Stream) say(n Signal) error {
	defer s.tell()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.write(n)
}

// write says n now, unless it is so already.
func (s *Stream) write(n Signal) error {
	defer s.alone()()
	if err := s.readNew(); err != nil {
		return err
	}
	was, ok := s.known[n.Key]
	if ok && was.Gone == n.Gone && bytes.Equal(was.Value, n.Value) && was.Until.Equal(n.Until) || !ok && n.Gone {
		return nil
	}
	n.At = s.after(was)
	return s.add(n)
}

// after is now, and later than was even if the clock went back.
func (s *Stream) after(was Signal) time.Time {
	now := s.tick()
	if !now.After(was.At) {
		now = was.At.Add(time.Millisecond)
	}
	return now
}

// Get reads what is so about key.
func (s *Stream) Get(key string, v any) bool {
	n, ok := s.Signal(key)
	return ok && n.Read(v) == nil
}

// Signal is the word that holds about key.
func (s *Stream) Signal(key string) (Signal, bool) {
	defer s.tell()
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.catchUp()
	n, ok := s.known[key]
	return n, ok && !n.Gone && !n.over(time.Now())
}

// Err says why the file cannot be read, if so.
func (s *Stream) Err() error {
	defer s.tell()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.catchUp()
}

// All is everything that is so and begins with prefix, by key.
func (s *Stream) All(prefix string) []Signal {
	defer s.tell()
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.catchUp()
	return s.pick(func(n Signal) bool { return !n.Gone && strings.HasPrefix(n.Key, prefix) })
}

func (s *Stream) pick(want func(Signal) bool) []Signal {
	var out []Signal
	now := time.Now()
	for _, n := range s.known {
		if want(n) && !n.over(now) {
			out = append(out, n)
		}
	}
	slices.SortFunc(out, func(a, b Signal) int { return strings.Compare(a.Key, b.Key) })
	return out
}

// Listen calls f for every new word about a key that begins with prefix,
// whoever said it and wherever, once this process gets to know it.
func (s *Stream) Listen(prefix string, f func(Signal)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hear = append(s.hear, listener{prefix, f})
}

func (s *Stream) tell() {
	s.mu.Lock()
	told, hear := s.told, slices.Clone(s.hear)
	s.told = nil
	s.mu.Unlock()
	for _, n := range told {
		for _, l := range hear {
			if strings.HasPrefix(n.Key, l.prefix) {
				l.f(n)
			}
		}
	}
}

// Take is all of it, for the user's other machines.
func (s *Stream) Take() (json.RawMessage, error) {
	defer s.tell()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.catchUp(); err != nil {
		return nil, err
	}
	return json.Marshal(s.pick(func(Signal) bool { return true }))
}

// Merge takes in what another machine knows.
func (s *Stream) Merge(_ string, theirs json.RawMessage) error {
	var more []Signal
	if err := json.Unmarshal(theirs, &more); err != nil {
		return err
	}
	return s.Bring(more...)
}

// Bring adds words that were said before, with the time they were said.
func (s *Stream) Bring(more ...Signal) error {
	defer s.tell()
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.alone()()
	if err := s.readNew(); err != nil {
		return err
	}
	return s.add(more...)
}

// add writes down what is new, and then knows it.
func (s *Stream) add(more ...Signal) error {
	now := time.Now()
	var fresh []Signal
	for _, n := range more {
		if was, ok := s.known[n.Key]; n.Key == "" || n.over(now) || ok && !n.after(was) {
			continue
		}
		fresh = append(fresh, n)
	}
	if err := s.append(fresh...); err != nil {
		return err
	}
	for _, n := range fresh {
		s.know(n)
	}
	return nil
}

// open waits a moment for a file that another program holds, such as a virus
// scan or a backup: what is said meanwhile would be lost. It waits once, not
// each time, for a file that stays closed.
func (s *Stream) open(path string, how int) (f *os.File, err error) {
	open := func() error {
		f, err = os.OpenFile(path, how, 0o600)
		return err
	}
	if s.closed[path] {
		err = open()
	} else {
		err = atomicfile.Patiently(path, open)
	}
	if s.closed == nil {
		s.closed = map[string]bool{}
	}
	s.closed[path] = err != nil && !errors.Is(err, fs.ErrNotExist)
	return f, err
}

// append adds lines to the file.
func (s *Stream) append(more ...Signal) error {
	if len(more) == 0 || s.file == "" {
		return nil
	}
	lines := bytes.NewBufferString("\n") // whoever wrote last may have been cut off
	for _, n := range more {
		line, err := json.Marshal(n)
		if err != nil {
			return err
		}
		lines.Write(line)
		lines.WriteByte('\n')
	}
	f, err := s.open(s.file, os.O_APPEND|os.O_CREATE|os.O_WRONLY)
	if err != nil {
		return err
	}
	_, err = f.Write(lines.Bytes())
	return errors.Join(err, f.Close())
}

// alone waits until no other process has the file, and returns how to give it
// back.
func (s *Stream) alone() func() {
	if s.file == "" {
		return func() {}
	}
	_ = os.MkdirAll(filepath.Dir(s.file), 0o700)
	f, err := s.open(s.file+".lock", os.O_CREATE|os.O_RDWR)
	if err != nil {
		return func() {} // then the file cannot be written either
	}
	_ = atomicfile.Lock(f) // a disk without locks is better than no memory
	return func() {
		atomicfile.Unlock(f)
		_ = f.Close()
	}
}

func (s *Stream) know(n Signal) {
	if was, ok := s.known[n.Key]; n.Key != "" && (!ok || n.after(was)) {
		s.known[n.Key] = n
		s.told = append(s.told, n)
	}
}

// catchUp reads what was added since the last time, by any process.
func (s *Stream) catchUp() error {
	if s.file == "" || s.same() {
		return nil
	}
	if _, err := os.Stat(filepath.Dir(s.file)); errors.Is(err, fs.ErrNotExist) {
		return nil // nothing was ever said
	}
	defer s.alone()()
	return s.readNew()
}

// same is whether the file is as it was when it was read.
func (s *Stream) same() bool {
	info, err := os.Stat(s.file)
	return err == nil && s.info != nil && info.Size() == s.read && info.ModTime().Equal(s.info.ModTime()) && os.SameFile(info, s.info)
}

// readNew is catchUp for who has the file alone.
func (s *Stream) readNew() error {
	if s.file == "" || s.same() {
		return nil
	}
	f, err := s.open(s.file, os.O_RDONLY)
	if errors.Is(err, fs.ErrNotExist) {
		s.info, s.read = nil, 0
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	// A new file often gets the number of an old one, so SameFile is not enough.
	mark := make([]byte, markLen)
	n, err := f.ReadAt(mark, 0)
	if err != nil && err != io.EOF {
		return err
	}
	mark = mark[:n]
	anew := len(s.known) > 0 && (s.read == 0 || info.Size() < s.read || !bytes.HasPrefix(mark, s.mark) || !os.SameFile(info, s.info))
	s.mark = mark
	if anew {
		s.read = 0
	}
	if _, err := f.Seek(s.read, io.SeekStart); err != nil {
		return err
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return err
	}
	data = data[:bytes.LastIndexByte(data, '\n')+1] // the rest is still being written
	in := map[string]Signal{}
	for _, n := range signals(data) {
		s.know(n)
		if was, ok := in[n.Key]; !ok || n.after(was) {
			in[n.Key] = n
		}
	}
	s.info, s.read = info, s.read+int64(len(data))
	if anew { // by somebody who may not know all that is known here
		var lost []Signal
		for k, n := range s.known {
			if was, ok := in[k]; (!ok || n.after(was)) && !n.over(time.Now()) {
				lost = append(lost, n)
			}
		}
		if s.append(lost...) != nil {
			s.owe(lost...)
		}
	}
	_ = f.Close() // Windows replaces no file that is open
	return s.shorten()
}

func signals(data []byte) []Signal {
	var out []Signal
	for line := range bytes.Lines(data) {
		var n Signal
		if json.Unmarshal(line, &n) == nil && n.Key != "" {
			out = append(out, n)
		}
	}
	return out
}

// shorten writes the file anew when most of it is old words.
func (s *Stream) shorten() error {
	if s.read < slack {
		return nil
	}
	var out bytes.Buffer
	fmt.Fprintf(&out, "%-*q\n", markLen-1, rand.Text())
	for _, n := range s.pick(func(Signal) bool { return true }) {
		line, err := json.Marshal(n)
		if err != nil {
			return err
		}
		out.Write(line)
		out.WriteByte('\n')
	}
	if s.read < slack+2*int64(out.Len()) {
		return nil
	}
	if atomicfile.Write(s.file, out.Bytes(), 0o600) != nil {
		return nil // it is only longer than it needs to be
	}
	s.info, s.read = nil, 0
	now := time.Now()
	for k, n := range s.known {
		if n.over(now) {
			delete(s.known, k)
		}
	}
	return nil
}
