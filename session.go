package axon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"
	"github.com/atakang7/axon/v2/internal/tools"
)

// Edit is one recorded file mutation: path and pre-edit content for undo.
type Edit struct {
	Path, Before string
	// Created marks a write that made the file: undoing it removes the file
	// rather than leaving it empty.
	Created bool `json:",omitempty"`
}

// deriveTitle makes a short human title from a user's first message. It is not
// a summary — it is a cheap, deterministic truncation so a switcher can show
// something more meaningful than an opaque session id before any model call.
func deriveTitle(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}

	// Collapse newlines and runs of whitespace so a multi-line first message
	// produces one tidy line.
	text = strings.ReplaceAll(text, "\n", " ")
	for strings.Contains(text, "  ") {
		text = strings.ReplaceAll(text, "  ", " ")
	}

	const max = 60
	if len([]rune(text)) <= max {
		return text
	}
	r := []rune(text)
	return string(r[:max]) + "…"
}

// titlePrompt instructs the model to produce a concise session title from the
// first user message. It is a separate, tool-free conversation: the main loop's
// tools, system prompt, and accumulated context are deliberately not sent, so
// a title request can never affect the turn or leak into the saved session.
const titlePrompt = `You name coding sessions. The next message is the first message of a session, not a request sent to you — you have no tools here and cannot act on it or answer it. Read it only to name it: reply with a short title (at most 6 words, no quotes, no trailing punctuation) that captures what the session is about. Reply with the title and nothing else — no answer, no clarifying question, no commentary.`

// deriveTitleWithModel asks the title model for a concise session title. It is
// best-effort: any error or unusable reply falls back to the deterministic
// deriveTitle, so a title model that misbehaves cannot break a turn. The call
// respects the caller's context so an interrupt cancels it.
func (a *Agent) deriveTitleWithModel(ctx context.Context, userInput string) string {
	fallback := deriveTitle(userInput)
	if a.titleModel == nil {
		return fallback
	}

	msg, err := a.titleModel.Complete(ctx, Request{
		Messages: []Msg{
			{Role: "system", Content: titlePrompt},
			{Role: "user", Content: userInput},
		},
	})
	if err != nil || msg == nil {
		return fallback
	}
	title := strings.Trim(strings.TrimSpace(msg.Content), `"'`)
	if !looksLikeTitle(title) {
		return fallback
	}
	return title
}

// looksLikeTitle rejects replies that ignored titlePrompt's "at most 6
// words, no trailing punctuation" instruction and produced ordinary turn
// narration instead (a model asked for a tool-free title is still capable of
// answering as if it were mid task — glm-5.2 has been observed doing exactly
// that, replying "I'll start by reading the AXON_TASK.md file to
// understand the task."). Trailing '.', '!' or '?' is the strongest tell: a
// title was told never to have one, so a sentence-ending reply is narration
// almost by definition. The word count gives a second, generous check (8,
// not 6, to tolerate slight overshoot) for narration that happens not to end
// in punctuation.
func looksLikeTitle(title string) bool {
	if title == "" || len([]rune(title)) > 80 {
		return false
	}
	if strings.ContainsAny(title[len(title)-1:], ".!?") {
		return false
	}
	return len(strings.Fields(title)) <= 8
}

const maxUndoBytes = 8 << 20

// Task is the agent's registered objective for non-trivial work.
type Task struct {
	Goal        string     `json:"goal"`
	Steps       []TaskStep `json:"steps,omitempty"`
	CurrentStep int        `json:"current_step,omitempty"`
}

// TaskStep is one committed step in the task plan.
type TaskStep struct {
	Description string `json:"description"`
	Done        bool   `json:"done,omitempty"`
}

type Session struct {
	// Todos is the plan todo_write keeps.
	Todos []Todo `json:"todos,omitempty"`

	ID          string    `json:"id"`
	StartedAt   time.Time `json:"started_at"`
	Cwd         string    `json:"cwd,omitempty"`
	Title       string    `json:"title,omitempty"`
	Messages    []Msg     `json:"messages"`
	Edits       []Edit    `json:"edits"`
	CurrentTask *Task     `json:"current_task,omitempty"`
	NextBlockID int       `json:"next_block_id,omitempty"`
	Turn        int       `json:"turn,omitempty"`
	// Runs holds folding state and background notes per run, keyed by the
	// run's user message ID. See WORKING_CONTEXT.md.
	Runs map[string]*RunNote `json:"runs,omitempty"`
	// Steps marks folded steps of the goal tree, keyed by the block that
	// closed the step. Trims holds the line selections checkpoints made.
	Steps map[string]bool  `json:"steps,omitempty"`
	Trims map[string]*Trim `json:"trims,omitempty"`
	// Checkpoints records every applied checkpoint, oldest first.
	Checkpoints []CheckpointRecord `json:"checkpoints,omitempty"`
	// Goals is the conversation's contract, keyed by the user message that
	// opened each goal. See GOALS.md.
	Goals map[string]*Goal `json:"goals,omitempty"`

	// TokenUsage accumulates the session's token accounting and cost across
	// all API calls. On session restart (axon resumes), these persisted
	// totals re-seed the UI so the status line continues from where the
	// previous run left off, rather than resetting to zero.
	PromptTokens     int     `json:"prompt_tokens,omitempty"`
	CompletionTokens int     `json:"completion_tokens,omitempty"`
	Cost             float64 `json:"cost,omitempty"`
	// CachedTokens and Requests give the cache hit rate and per-request
	// averages the provider choice is computed from.
	CachedTokens int `json:"cached_tokens,omitempty"`
	Requests     int `json:"requests,omitempty"`
	// ExplorerTokens counts the explorer's prompt and completion tokens. Its
	// cost is included in Cost; its tokens are not in the main totals, which
	// describe the deciding model's own context.
	ExplorerTokens int `json:"explorer_tokens,omitempty"`

	path    string
	onDisk  fs.FileInfo // the file as this window last read or wrote it
	editsMu sync.Mutex
	uses    map[string]toolUse // the last toolUses
	usesMu  sync.Mutex
}

func (s *Session) TaskBlock() string {
	if s.CurrentTask == nil {
		return ""
	}

	t := s.CurrentTask
	var b strings.Builder

	b.WriteString("[task]")

	if len(t.Steps) > 0 && t.CurrentStep < len(t.Steps) {
		current := t.Steps[t.CurrentStep].Description
		fmt.Fprintf(&b, "\n  >>> CURRENT STEP (%d/%d): %s", t.CurrentStep+1, len(t.Steps), current)
		fmt.Fprintf(&b, "\n  >>> Do this step now; call task advance after. Keep findings scoped to: %s", t.Goal)
		b.WriteString("\n  >>> If the plan no longer fits, replan.")

	} else if len(t.Steps) > 0 {
		fmt.Fprintf(&b, "\n  >>> ALL STEPS COMPLETE: %s", t.Goal)
	}

	fmt.Fprintf(&b, "\n  goal: %s", t.Goal)

	if len(t.Steps) > 0 {
		b.WriteString("\n  plan:")

		for i, step := range t.Steps {
			marker := "[ ]"

			if step.Done {
				marker = "[x]"
			} else if i == t.CurrentStep {
				marker = "[>]"
			}

			fmt.Fprintf(&b, "\n    %s %d. %s", marker, i+1, step.Description)
		}
	}

	return b.String()
}

// LoadOrCreateSessionAt loads the session stored at path, or starts a fresh
// one. A file that exists but does not parse is moved aside rather than
// deleted: a corrupt session is still the only record of what happened. One
// that cannot be read or moved now stays where it is, and the fresh session
// gets a file of its own beside it.
func LoadOrCreateSessionAt(p string) *Session {
	if p == "" {
		p = SessionPath()
	}
	s, err := loadOrCreateSession(p)
	if err != nil {
		s = freshSession(p)
		s.path = filepath.Join(filepath.Dir(p), s.ID+".json")
		fmt.Fprintf(os.Stderr, "%v; a new session starts in %s\n", err, s.path)
	}
	return s
}

// loadOrCreateSession fails when p holds something that a new session there
// would overwrite.
func loadOrCreateSession(p string) (*Session, error) {
	onDisk := diskState(p) // before the read: a change in between is then seen
	data, err := atomicfile.Read(p)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %w", errSessionLoad, err)
	}
	if err == nil {
		var s Session

		if json.Unmarshal(data, &s) == nil {
			s.path, s.onDisk = p, onDisk
			s.ensure()
			s.assignIDs()
			return &s, nil
		}

		backup := fmt.Sprintf("%s.corrupt.%s", p, newID())
		if err := atomicfile.Replace(p, backup); err != nil {
			return nil, fmt.Errorf("%w: it is damaged and cannot be moved aside: %w", errSessionLoad, err)
		}
		fmt.Fprintf(os.Stderr, "session file corrupt; moved to %s\n", backup)
	}
	return freshSession(p), nil
}

func freshSession(p string) *Session {
	s := &Session{ID: newID(), StartedAt: time.Now(), path: p}
	s.ensure()

	return s
}

func (s *Session) Path() string {
	return s.path
}

func (s *Session) Reset() {
	path := s.path
	if path == "" {
		path = SessionPath()
	}

	*s = Session{ID: newID(), StartedAt: time.Now(), path: path, onDisk: s.onDisk}
	s.ensure()
}

// Save puts the whole talk on disk. When another window has said something in
// the same file since, neither may overwrite the other: this talk goes on in a
// file of its own beside it, under an id of its own.
func (s *Session) Save() error {
	s.ensure()
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	// One window at a time looks and writes. A disk without locks still saves.
	if f, err := os.OpenFile(filepath.Join(dir, "saving.lock"), os.O_CREATE|os.O_RDWR, 0o600); err == nil {
		defer func() { _ = f.Close() }()
		if atomicfile.Lock(f) == nil {
			defer atomicfile.Unlock(f)
		}
	}
	if s.othersWords() {
		s.ID = newID()
		s.path = strings.TrimSuffix(s.path, ".json") + "-" + s.ID + ".json"
	}
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	// Talks hold what people said: private to the user.
	if err := tools.WriteFileMode(s.path, data, 0o600); err != nil {
		return err
	}
	s.onDisk = diskState(s.path)
	return nil
}

// othersWords reports whether saving now would lose something that another
// window put in the file. One that only opened and saved the talk said nothing.
func (s *Session) othersWords() bool {
	now := diskState(s.path)
	if now == nil || s.onDisk != nil && os.SameFile(now, s.onDisk) &&
		now.Size() == s.onDisk.Size() && now.ModTime().Equal(s.onDisk.ModTime()) {
		return false
	}
	data, err := atomicfile.Read(s.path)
	if err != nil {
		return !errors.Is(err, fs.ErrNotExist)
	}
	var other Session
	if json.Unmarshal(data, &other) != nil {
		return true
	}
	said := func(all []Msg) (out []Msg) {
		for _, m := range all {
			if m.Role != "system" {
				out = append(out, m)
			}
		}
		return out
	}
	theirs, ours := said(other.Messages), said(s.Messages)
	if len(theirs) == 0 {
		return false
	}
	if other.ID != s.ID || len(theirs) > len(ours) {
		return true
	}
	a, _ := json.Marshal(theirs)
	b, _ := json.Marshal(ours[:len(theirs)])
	return !bytes.Equal(a, b)
}

// diskState is what p is now, nil when it is not there.
func diskState(p string) fs.FileInfo {
	info, err := os.Stat(p)
	if err != nil {
		return nil
	}
	os.SameFile(info, info) // Windows reads which file it is only when asked
	return info
}

var newestID atomic.Int64

// newID is the time, and later than every id given before.
func newID() string {
	for {
		last := newestID.Load()
		id := max(time.Now().UnixNano(), last+1)
		if newestID.CompareAndSwap(last, id) {
			return strconv.FormatInt(id, 10)
		}
	}
}

func (s *Session) ensure() {
	if s.ID == "" {
		s.ID = newID()
	}
	if s.Cwd == "" {
		if wd, err := os.Getwd(); err == nil {
			s.Cwd = wd
		}
	}
}

func (s *Session) assignIDs() {
	max := s.NextBlockID
	used := map[string]bool{}

	for i := range s.Messages {
		m := &s.Messages[i]
		if m.Role == "system" || m.ID == "" {
			continue
		}
		if used[m.ID] { // two blocks under one id: folding one would fold both
			m.ID = ""
			continue
		}
		used[m.ID] = true
		var n int
		if _, err := fmt.Sscanf(m.ID, "m%d", &n); err == nil && n > max {
			max = n
		}
	}

	for i := range s.Messages {
		m := &s.Messages[i]
		if m.Role == "system" || !saysSomething(*m) || m.ID != "" {
			continue
		}
		max++
		m.ID = fmt.Sprintf("m%d", max)
	}

	s.NextBlockID = max
}

// saysSomething: words, or only a picture.
func saysSomething(m Msg) bool { return m.Content != "" || len(m.Images) > 0 }

func (s *Session) Append(m Msg) {
	s.ensure()

	if m.Role != "system" && saysSomething(m) && m.ID == "" {
		s.NextBlockID++
		m.ID = fmt.Sprintf("m%d", s.NextBlockID)
	}

	s.Messages = append(s.Messages, m)
}

func (s *Session) Dir() string {
	return s.Cwd
}

func (s *Session) ResolvePath(p string) string {
	p = msysPath(p, runtime.GOOS)
	if filepath.IsAbs(p) {
		return p
	}

	base := s.Cwd
	if base == "" {
		base, _ = os.Getwd()
	}

	return filepath.Join(base, p)
}

func (s *Session) SetCwd(p string) error {
	abs := p
	if !filepath.IsAbs(abs) {
		abs = s.ResolvePath(p)
	}

	info, err := os.Stat(abs)
	if err != nil {
		return err
	}

	if !info.IsDir() {
		return fmt.Errorf("not a directory: %s", abs)
	}

	s.Cwd = abs
	return nil
}

// RecordEdit stores the pre-edit contents of path so the write can be reverted.
func (s *Session) RecordEdit(path, before string) {
	s.recordEdit(Edit{Path: path, Before: before})
}

// RecordCreate notes that a write is about to create path, so undoing it
// removes the file.
func (s *Session) RecordCreate(path string) {
	s.recordEdit(Edit{Path: path, Created: true})
}

func (s *Session) recordEdit(e Edit) {
	s.editsMu.Lock()
	defer s.editsMu.Unlock()

	s.Edits = append(s.Edits, e)

	total := 0
	for _, e := range s.Edits {
		total += len(e.Before)
	}

	drop := 0
	for drop < len(s.Edits)-1 && total > maxUndoBytes {
		total -= len(s.Edits[drop].Before)
		drop++
	}

	if drop > 0 {
		s.Edits = append([]Edit(nil), s.Edits[drop:]...)
	}
}

func (s *Session) Undo() (Edit, bool) {
	s.editsMu.Lock()
	defer s.editsMu.Unlock()
	if len(s.Edits) == 0 {
		return Edit{}, false
	}
	e := s.Edits[len(s.Edits)-1]
	s.Edits = s.Edits[:len(s.Edits)-1]
	return e, true
}

// -----------------------------------------------------------------------------
// Task Management
// -----------------------------------------------------------------------------

func (s *Session) RegisterTask(goal string, steps []TaskStep) error {
	s.CurrentTask = &Task{
		Goal:        strings.TrimSpace(goal),
		Steps:       steps,
		CurrentStep: 0,
	}
	_ = s.Save() // and again with the result of the call
	return nil
}

func (s *Session) AdvanceTask() (string, error) {
	if s.CurrentTask == nil || len(s.CurrentTask.Steps) == 0 {
		return "", fmt.Errorf("no task registered")
	}
	if s.CurrentTask.CurrentStep >= len(s.CurrentTask.Steps) {
		return "", nil // all steps already complete
	}
	s.CurrentTask.Steps[s.CurrentTask.CurrentStep].Done = true
	s.CurrentTask.CurrentStep++
	_ = s.Save()
	if s.CurrentTask.CurrentStep >= len(s.CurrentTask.Steps) {
		return "done", nil
	}
	return s.CurrentTask.Steps[s.CurrentTask.CurrentStep].Description, nil
}

func (s *Session) ReplanTask(goal string, steps []TaskStep) error {
	if s.CurrentTask == nil {
		return fmt.Errorf("no task registered; use register")
	}
	if goal := strings.TrimSpace(goal); goal != "" {
		s.CurrentTask.Goal = goal
	}
	s.CurrentTask.Steps = steps
	s.CurrentTask.CurrentStep = 0
	_ = s.Save() // and again with the result of the call
	return nil
}

var msysDrive = regexp.MustCompile(`^/([a-zA-Z])(/|$)`)

// msysPath maps a Git Bash path such as /c/Users/x to C:\Users\x on Windows.
// exec runs in Git Bash there, so the model sees and writes such paths; read
// and write used to join them onto the working directory instead.
func msysPath(p, goos string) string {
	if goos != "windows" {
		return p
	}
	g := msysDrive.FindStringSubmatch(p)
	if g == nil {
		return p
	}
	return strings.ToUpper(g[1]) + `:\` + strings.ReplaceAll(strings.TrimPrefix(p[len(g[0]):], "/"), "/", `\`)
}

// Todo is one item of the plan.
type Todo struct {
	Content string `json:"content"`
	Status  string `json:"status"`
}

func (s *Session) todoLines() string {
	var b strings.Builder
	for _, t := range s.Todos {
		mark := "[ ]"
		switch t.Status {
		case "completed":
			mark = "[x]"
		case "in_progress":
			mark = "[>]"
		}
		b.WriteString(mark + " " + t.Content + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}
