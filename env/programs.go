package env

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"sync"
	"time"
	"unicode/utf8"
)

// A program runs under a name and belongs to the machine, not to its caller:
// the caller can leave, and anyone the machine lets in can read on, send it
// text or stop it. It ends with the daemon.

// Program is what to run, and where.
type Program struct {
	Command string `json:"command"`         // for the machine's shell
	Share   string `json:"share,omitempty"` // which shared folder Path is in; empty: Path is of this machine
	Path    string `json:"path,omitempty"`  // empty: the home folder
}

// Running is a program as it is now. One that ended is kept until its name is
// used again.
type Running struct {
	Name    string    `json:"name"`
	Command string    `json:"command"`
	Started time.Time `json:"started"`
	Ended   time.Time `json:"ended,omitzero"`
	Exit    int       `json:"exit"`
}

// Output is a piece of what a program said.
type Output struct {
	Running
	Text string `json:"text"`
	Next int64  `json:"next"`          // read on from here
	Cut  bool   `json:"cut,omitempty"` // older text was dropped before Text
}

const (
	keepOutput = 1 << 20 // per program
	keepEnded  = 50      // programs that ended
	stopAfter  = 5 * time.Second
	longWait   = 5 * time.Minute
)

type program struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
	done  chan struct{}

	mu   sync.Mutex
	now  Running
	text []byte
	base int64         // where text starts in all that was said
	more chan struct{} // closed when there is something new
}

func (p *program) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.text = append(p.text, b...)
	if over := len(p.text) - keepOutput; over > 0 {
		p.text = append([]byte(nil), p.text[over:]...)
		p.base += int64(over)
	}
	p.tell()
	return len(b), nil
}

// tell wakes the readers. p.mu is held.
func (p *program) tell() {
	close(p.more)
	p.more = make(chan struct{})
}

// read waits up to wait for something after from.
func (p *program) read(ctx context.Context, from int64, wait time.Duration) Output {
	timeout := time.NewTimer(wait)
	defer timeout.Stop()
	for {
		p.mu.Lock()
		o := Output{Running: p.now}
		if from < p.base {
			o.Cut = true
			from = p.base
		}
		end := p.base + int64(len(p.text))
		from = min(from, end)
		text := p.text[from-p.base:]
		if p.now.Ended.IsZero() {
			text = text[:wholeRunes(text)]
		}
		o.Text, o.Next = string(text), from+int64(len(text))
		more := p.more
		p.mu.Unlock()
		if o.Text != "" || !o.Ended.IsZero() {
			return o
		}
		select {
		case <-more:
		case <-timeout.C:
			return o
		case <-ctx.Done():
			return o
		}
	}
}

// wholeRunes leaves a letter that is not completely written yet for later.
func wholeRunes(b []byte) int {
	for i := len(b) - 1; i >= 0 && i >= len(b)-utf8.UTFMax; i-- {
		if utf8.RuneStart(b[i]) {
			if !utf8.FullRune(b[i:]) {
				return i
			}
			break
		}
	}
	return len(b)
}

type programs struct {
	mu   sync.Mutex
	all  map[string]*program
	shut bool
}

var programName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// ErrNoProgram means no program has that name here.
var ErrNoProgram = errors.New("no program with that name")

// Run starts a program under a name that no running one has.
func (d *Daemon) Run(name string, p Program) error {
	if !programName.MatchString(name) {
		return fmt.Errorf("%q is not a name: use letters, digits, - and _", name)
	}
	if p.Command == "" {
		return errors.New("nothing to run")
	}
	dir := p.Path
	var err error
	if p.Share != "" {
		dir, err = d.Place(p.Share, p.Path)
	} else if dir == "" {
		dir, err = os.UserHomeDir()
	}
	if err != nil {
		return err
	}

	d.programs.mu.Lock()
	defer d.programs.mu.Unlock()
	if d.programs.shut {
		return errors.New("this machine's daemon is stopping")
	}
	if old := d.programs.all[name]; old != nil && old.state().Ended.IsZero() {
		return fmt.Errorf("%q is already running: %s", name, old.state().Command)
	}
	pr := &program{done: make(chan struct{}), more: make(chan struct{}),
		now: Running{Name: name, Command: p.Command, Started: time.Now()}}
	pr.cmd = shell(p.Command)
	pr.cmd.Dir = dir
	pr.cmd.Stdout, pr.cmd.Stderr = pr, pr
	pr.cmd.WaitDelay = time.Second
	if pr.stdin, err = pr.cmd.StdinPipe(); err != nil {
		return err
	}
	if err := startTree(pr.cmd); err != nil {
		return err
	}
	if d.programs.all == nil {
		d.programs.all = map[string]*program{}
	}
	d.programs.all[name] = pr
	d.programs.forget()
	go pr.wait()
	return nil
}

func (p *program) state() Running {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.now
}

func (p *program) wait() {
	_ = p.cmd.Wait()
	endTree(p.cmd, true) // what it left behind
	p.mu.Lock()
	p.now.Ended, p.now.Exit = time.Now(), p.cmd.ProcessState.ExitCode()
	p.tell()
	p.mu.Unlock()
	close(p.done)
}

// forget drops the oldest programs that ended. The lock is held.
func (ps *programs) forget() {
	var ended []Running
	for _, p := range ps.all {
		if s := p.state(); !s.Ended.IsZero() {
			ended = append(ended, s)
		}
	}
	sort.Slice(ended, func(i, j int) bool { return ended[i].Ended.After(ended[j].Ended) })
	for i := keepEnded; i < len(ended); i++ {
		delete(ps.all, ended[i].Name)
	}
}

func (d *Daemon) program(name string) (*program, error) {
	d.programs.mu.Lock()
	defer d.programs.mu.Unlock()
	if p := d.programs.all[name]; p != nil {
		return p, nil
	}
	return nil, fmt.Errorf("%w: %q", ErrNoProgram, name)
}

// Programs lists what runs here and what ended lately, oldest first.
func (d *Daemon) Programs() []Running {
	d.programs.mu.Lock()
	defer d.programs.mu.Unlock()
	out := make([]Running, 0, len(d.programs.all))
	for _, p := range d.programs.all {
		out = append(out, p.state())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Started.Before(out[j].Started) })
	return out
}

// Busy is how many programs are running, so a restart can wait for them.
func (d *Daemon) Busy() int64 {
	var n int64
	for _, p := range d.Programs() {
		if p.Ended.IsZero() {
			n++
		}
	}
	return n
}

// Send types text into a program. The daemon does not read it.
func (d *Daemon) Send(name string, text []byte) error {
	p, err := d.program(name)
	if err != nil {
		return err
	}
	if !p.state().Ended.IsZero() {
		return fmt.Errorf("%q has ended", name)
	}
	// A program that does not read must not hold the caller.
	wrote := make(chan error, 1)
	go func() { _, err := p.stdin.Write(text); wrote <- err }()
	select {
	case err := <-wrote:
		return err
	case <-time.After(stopAfter):
		return fmt.Errorf("%q is not reading what it is sent", name)
	}
}

// Stop ends a program and everything it started. It asks first.
func (d *Daemon) Stop(name string) error {
	p, err := d.program(name)
	if err != nil {
		return err
	}
	p.stop()
	return nil
}

func (p *program) stop() {
	select {
	case <-p.done:
		return
	default:
	}
	endTree(p.cmd, false)
	select {
	case <-p.done:
	case <-time.After(stopAfter):
		endTree(p.cmd, true)
		<-p.done
	}
}

func (d *Daemon) stopAll() {
	d.programs.mu.Lock()
	d.programs.shut = true
	var wg sync.WaitGroup
	for _, p := range d.programs.all {
		wg.Go(p.stop)
	}
	d.programs.mu.Unlock()
	wg.Wait()
}

func shell(command string) *exec.Cmd {
	if runtime.GOOS == "windows" {
		return exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", command)
	}
	return exec.Command("sh", "-c", command)
}

func (d *Daemon) programRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /programs", d.guard(func(w http.ResponseWriter, r *http.Request) { writeJSON(w, d.Programs()) }))
	mux.HandleFunc("POST /programs/{name}", d.guard(func(w http.ResponseWriter, r *http.Request) {
		var p Program
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&p); err != nil {
			http.Error(w, "not a program: "+err.Error(), http.StatusBadRequest)
			return
		}
		answer(w, d.Run(r.PathValue("name"), p))
	}))
	mux.HandleFunc("GET /programs/{name}", d.guard(func(w http.ResponseWriter, r *http.Request) {
		p, err := d.program(r.PathValue("name"))
		if err != nil {
			answer(w, err)
			return
		}
		from, _ := strconv.ParseInt(r.URL.Query().Get("from"), 10, 64)
		wait, _ := time.ParseDuration(r.URL.Query().Get("wait"))
		writeJSON(w, p.read(r.Context(), max(from, 0), min(wait, longWait)))
	}))
	mux.HandleFunc("POST /programs/{name}/input", d.guard(func(w http.ResponseWriter, r *http.Request) {
		text, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err == nil {
			err = d.Send(r.PathValue("name"), text)
		}
		answer(w, err)
	}))
	mux.HandleFunc("DELETE /programs/{name}", d.guard(func(w http.ResponseWriter, r *http.Request) {
		answer(w, d.Stop(r.PathValue("name")))
	}))
}

func answer(w http.ResponseWriter, err error) {
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, ErrNoProgram):
		http.Error(w, err.Error(), http.StatusNotFound)
	default:
		http.Error(w, err.Error(), http.StatusConflict)
	}
}
