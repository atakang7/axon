package audio

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// RecoverableTurn holds the last in-flight or failed user utterance so retry
// can replay from the already-transcribed text (instant, zero re-upload) or
// fall back to the raw WAV if STT itself failed.
type RecoverableTurn struct {
	ID         string
	WAV        []byte
	Transcript string
	FailedAt   time.Time
	Err        string
}

// WALSpool persists captured audio and transcripts to disk *before* network
// calls run, guaranteeing a multi-minute spoken explanation is never lost.
type WALSpool struct {
	mu          sync.Mutex
	dir         string
	inflightID  string
	inflightWAV []byte
	inflightTxt string
	lastFailed  *RecoverableTurn
}

// NewWALSpool creates a write-ahead audio spool rooted at voiceDir.
// On startup it automatically recovers any orphaned inflight recording left
// behind by a crash or reboot.
func NewWALSpool(voiceDir string) *WALSpool {
	s := &WALSpool{dir: voiceDir}
	if voiceDir == "" {
		return s
	}
	spoolDir := filepath.Join(voiceDir, "spool")
	_ = os.MkdirAll(spoolDir, 0o700)
	wav, werr := os.ReadFile(filepath.Join(spoolDir, "inflight.wav"))
	txt, _ := os.ReadFile(filepath.Join(spoolDir, "inflight.txt"))
	if werr == nil && len(wav) > 0 {
		s.lastFailed = &RecoverableTurn{
			ID:         "recovered",
			WAV:        wav,
			Transcript: strings.TrimSpace(string(txt)),
			FailedAt:   time.Now(),
			Err:        "recovered unfinished turn from previous session",
		}
	}
	return s
}

// Begin persists wav to spool/inflight.wav before STT starts.
func (s *WALSpool) Begin(wav []byte) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := time.Now().Format("20060102-150405.000")
	s.inflightID = id
	s.inflightWAV = append([]byte(nil), wav...)
	s.inflightTxt = ""
	if s.dir != "" && len(wav) > 0 {
		spoolDir := filepath.Join(s.dir, "spool")
		_ = os.MkdirAll(spoolDir, 0o700)
		_ = WriteFile(filepath.Join(spoolDir, "inflight.wav"), wav)
		_ = os.Remove(filepath.Join(spoolDir, "inflight.txt"))
	}
	return id
}

// SaveTranscript persists the STT result to spool/inflight.txt before LLM/tool
// execution begins, so any downstream failure never requires re-transcribing.
func (s *WALSpool) SaveTranscript(id, text string) {
	text = strings.TrimSpace(text)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inflightID == id || s.inflightID == "" {
		s.inflightTxt = text
	}
	if s.dir != "" && text != "" {
		spoolDir := filepath.Join(s.dir, "spool")
		_ = os.MkdirAll(spoolDir, 0o700)
		_ = WriteFile(filepath.Join(spoolDir, "inflight.txt"), []byte(text))
	}
}

// Commit marks the turn delivered and clears the inflight WAL files.
func (s *WALSpool) Commit(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inflightID != "" && id != "" && s.inflightID != id {
		return
	}
	s.inflightID = ""
	s.inflightWAV = nil
	s.inflightTxt = ""
	if s.dir != "" {
		spoolDir := filepath.Join(s.dir, "spool")
		_ = os.Remove(filepath.Join(spoolDir, "inflight.wav"))
		_ = os.Remove(filepath.Join(spoolDir, "inflight.txt"))
	}
}

// Fail archives the failed WAV and transcript (if any) under voiceDir/failed/
// and retains them in memory for instant 1-press or voice-triggered retry.
func (s *WALSpool) Fail(id string, cause error) RecoverableTurn {
	s.mu.Lock()
	defer s.mu.Unlock()
	ts := id
	if ts == "" {
		ts = time.Now().Format("20060102-150405.000")
	}
	errMsg := ""
	if cause != nil {
		errMsg = cause.Error()
	}
	rec := RecoverableTurn{
		ID:         ts,
		WAV:        append([]byte(nil), s.inflightWAV...),
		Transcript: s.inflightTxt,
		FailedAt:   time.Now(),
		Err:        errMsg,
	}
	s.lastFailed = &rec
	if s.dir != "" {
		failDir := filepath.Join(s.dir, "failed")
		_ = os.MkdirAll(failDir, 0o700)
		if len(rec.WAV) > 0 {
			_ = os.WriteFile(filepath.Join(failDir, ts+".wav"), rec.WAV, 0o600)
		}
		if rec.Transcript != "" || errMsg != "" {
			body := rec.Transcript
			if errMsg != "" {
				body = fmt.Sprintf("# error: %s\n\n%s\n", errMsg, rec.Transcript)
			}
			_ = os.WriteFile(filepath.Join(failDir, ts+".txt"), []byte(body), 0o600)
		}
	}
	return rec
}

// LastFailed returns the most recent failed turn (if any) without clearing it.
func (s *WALSpool) LastFailed() (RecoverableTurn, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastFailed == nil || (len(s.lastFailed.WAV) == 0 && s.lastFailed.Transcript == "") {
		return RecoverableTurn{}, false
	}
	cp := *s.lastFailed
	cp.WAV = append([]byte(nil), s.lastFailed.WAV...)
	return cp, true
}

// PopFailed returns and clears the most recent failed turn for retry.
func (s *WALSpool) PopFailed() (RecoverableTurn, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastFailed == nil || (len(s.lastFailed.WAV) == 0 && s.lastFailed.Transcript == "") {
		return RecoverableTurn{}, false
	}
	cp := *s.lastFailed
	cp.WAV = append([]byte(nil), s.lastFailed.WAV...)
	s.lastFailed = nil
	return cp, true
}

// WriteFile replaces a file so that a reader sees the old content or the new,
// never half of it. Windows refuses while somebody reads it, for a moment.
func WriteFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	for try := 0; err == nil; try++ {
		if err = os.Rename(f.Name(), path); err == nil {
			return nil
		}
		if try < 100 {
			time.Sleep(10 * time.Millisecond)
			err = nil
		}
	}
	_ = os.Remove(f.Name())
	return err
}
