package bridge

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// editor is a pretend window on the other end of the line.
type editor struct {
	t     *testing.T
	in    *io.PipeWriter
	out   *io.PipeReader
	heard chan map[string]any
	ended chan error
	conn  *Conn
}

// open starts a talk; what the host leaves out answers plainly.
func open(t *testing.T, h Host) *editor {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	e := &editor{t: t, in: inW, out: outR, heard: make(chan map[string]any, 4096), ended: make(chan error, 1), conn: New(inR, outW)}
	if h.State == nil {
		h.State = func() any { return "idle" }
	}
	if h.Do == nil {
		h.Do = func(r Request) (any, error) { return r.Type, nil }
	}
	if h.Step == nil {
		h.Step = func(context.Context, Turn) error { return nil }
	}
	go func() {
		defer close(e.heard)
		for r := bufio.NewReader(outR); ; {
			line, err := r.ReadBytes('\n')
			if err != nil {
				return
			}
			var v map[string]any
			if err := json.Unmarshal(line, &v); err != nil {
				t.Errorf("not one whole message: %q", line)
				continue
			}
			e.heard <- v
		}
	}()
	go func() { e.ended <- e.conn.Serve(h); _ = outW.Close() }()
	t.Cleanup(func() { _ = inW.Close(); _ = outR.Close() })
	return e
}

func (e *editor) say(line string) {
	e.t.Helper()
	if _, err := io.WriteString(e.in, line+"\n"); err != nil {
		e.t.Fatal(err)
	}
}

// next is the next message of a kind.
func (e *editor) next(kind string) map[string]any {
	e.t.Helper()
	late := time.After(10 * time.Second)
	for {
		select {
		case v, ok := <-e.heard:
			if !ok {
				e.t.Fatalf("the line ended before %s", kind)
			}
			if v["type"] == kind {
				return v
			}
		case <-late:
			e.t.Fatalf("no %s", kind)
		}
	}
}

func (e *editor) over() error {
	e.t.Helper()
	select {
	case err := <-e.ended:
		return err
	case <-time.After(10 * time.Second):
		e.t.Fatal("the talk never ended")
		return nil
	}
}

// untilStopped is a turn that works until it is told to stop.
func untilStopped(ctx context.Context, _ Turn) error { <-ctx.Done(); return ctx.Err() }

func TestEverythingAskedIsAnswered(t *testing.T) {
	e := open(t, Host{Do: func(r Request) (any, error) {
		switch r.Type {
		case "breaks":
			panic("a hole")
		case "refused":
			return "half", errors.New("not that")
		case "nothing":
			return nil, nil
		}
		var v struct{ Mine int }
		return v, r.Into(&v)
	}})
	for i, c := range []struct {
		line, id, err string
		state         any
	}{
		{`{"id":"a","type":"get","mine":3}`, "a", "", "idle"},
		{`{"id":"b","type":"nothing"}`, "b", "", "idle"},
		{`{"id":"c","type":"refused"}`, "c", "not that", "idle"},
		{`{"id":"d","type":"breaks"}`, "d", "a hole", "idle"},
		{`{"id":"e","type":"step","text":7}`, "e", "cannot unmarshal", "idle"},
		{`{"id":"f","type":"get","mine":"x"}`, "f", "cannot unmarshal", "idle"},
		{`{"id":"g","type":"step"}`, "g", "A prompt is required", "idle"},
		{`{"id":"h","type":"cancel"}`, "h", "", "idle"},
	} {
		e.say(c.line)
		v := e.next("response")
		msg, _ := v["error"].(string)
		if v["id"] != c.id || v["ok"] != (c.err == "") || !strings.Contains(msg, c.err) || v["state"] != c.state {
			t.Errorf("%d: %s answered with %v", i, c.line, v)
		}
	}
	for _, line := range []string{"", "nonsense", `{"id":`, `[1]`} {
		e.say(line)
		if line != "" {
			e.next("notice")
		}
	}
	e.say(`{"id":"z","type":"get"}`)
	if v := e.next("response"); v["id"] != "z" {
		t.Errorf("after nonsense: %v", v)
	}
}

func TestOneTurnAtATimeAndAStopAtAnyMoment(t *testing.T) {
	var inside, most atomic.Int32
	var e *editor
	e = open(t, Host{
		State: func() any {
			if inside.Load() != 0 {
				t.Error("asked for its state during a turn")
			}
			return "idle"
		},
		Step: func(ctx context.Context, turn Turn) error {
			most.Store(max(most.Load(), inside.Add(1)))
			defer inside.Add(-1)
			return untilStopped(ctx, turn)
		}})
	for range 50 {
		e.say(`{"id":"1","type":"step","text":"go"}`)
		if v := e.next("response"); v["ok"] != true || v["state"] != nil {
			t.Fatalf("start: %v", v)
		}
		if !e.conn.Busy() {
			t.Fatal("not busy")
		}
		for _, k := range []string{"step", "reset"} {
			e.say(`{"id":"2","type":"` + k + `","text":"x"}`)
			if v := e.next("response"); v["error"] != ErrBusy.Error() {
				t.Fatalf("%s during a turn: %v", k, v)
			}
		}
		e.say(`{"id":"3","type":"cancel"}`)
		if v := e.next("turn_complete"); v["ok"] != false || v["interrupted"] != true || v["error"] != nil || v["state"] != "idle" {
			t.Fatalf("stopped: %v", v)
		}
	}
	if most.Load() != 1 {
		t.Errorf("%d turns at once", most.Load())
	}
}

func TestATurnThatFailsOrBreaksOnlyEndsItself(t *testing.T) {
	after := make(chan bool, 9)
	e := open(t, Host{
		After: func() { after <- true; panic("so does this") },
		Step: func(_ context.Context, turn Turn) error {
			if turn.Text == "break" {
				panic("a hole")
			}
			return errors.New("no credit")
		}})
	for text, want := range map[string]string{"break": "a hole", "fail": "no credit"} {
		e.say(`{"id":"1","type":"step","text":"` + text + `"}`)
		v := e.next("turn_complete")
		if msg, _ := v["error"].(string); !strings.Contains(msg, want) || v["ok"] != false || v["interrupted"] != false {
			t.Errorf("%s: %v", text, v)
		}
		<-after
	}
	e.say(`{"id":"2","type":"get"}`)
	e.next("response")
}

// Whichever way the editor goes, the turn is stopped, ends, and is put away
// before the talk is over.
func TestAnEditorThatLeavesEndsTheTurnFirst(t *testing.T) {
	for name, leave := range map[string]func(*editor){
		"closes the way in": func(e *editor) { _ = e.in.Close() },
		"hears nothing":     func(e *editor) { _ = e.out.Close(); e.conn.Notice("anyone?") },
	} {
		t.Run(name, func(t *testing.T) {
			var saved, put atomic.Bool
			e := open(t, Host{
				After: func() { put.Store(saved.Load()) },
				Step: func(ctx context.Context, _ Turn) error {
					<-ctx.Done()
					time.Sleep(20 * time.Millisecond)
					saved.Store(true)
					return ctx.Err()
				}})
			e.say(`{"id":"1","type":"step","text":"go"}`)
			e.next("response")
			leave(e)
			if err := e.over(); err != nil {
				t.Error(err)
			}
			if !put.Load() {
				t.Error("over before the turn was put away")
			}
		})
	}
}

func TestASpokenWishWaitsForItsTurn(t *testing.T) {
	spoken, begun := make(chan Spoken), make(chan bool, 1)
	turns := make(chan string, 9)
	e := open(t, Host{Spoken: spoken, Step: func(ctx context.Context, turn Turn) error {
		turns <- turn.Text
		if turn.Text == "typed" {
			return untilStopped(ctx, turn)
		}
		return nil
	}})
	e.say(`{"id":"1","type":"step","text":"typed"}`)
	e.next("response")
	select {
	case spoken <- Spoken{Text: "said", Begun: func() { begun <- true }}:
		t.Fatal("taken during a turn")
	case <-time.After(50 * time.Millisecond):
	}
	e.say(`{"id":"2","type":"cancel"}`)
	e.next("turn_complete")
	spoken <- Spoken{Text: "said", Begun: func() { begun <- true }}
	if v := e.next("notice"); v["text"] != "Axon Voice: said" {
		t.Errorf("%v", v)
	}
	e.next("turn_complete")
	<-begun
	if a, b := <-turns, <-turns; a != "typed" || b != "said" {
		t.Errorf("turns %s, %s", a, b)
	}
}

// Many talk at once, and every message arrives whole and in its order.
func TestMessagesNeverMix(t *testing.T) {
	e := open(t, Host{})
	const who, times = 8, 200
	long := strings.Repeat("ş\n", 5000)
	var all sync.WaitGroup
	for w := range who {
		all.Go(func() {
			for i := range times {
				e.conn.Send(map[string]any{"type": "event", "who": w, "n": i, "text": long[:i*3]})
			}
		})
	}
	last := map[any]float64{}
	for range who * times {
		v := e.next("event")
		if n := v["n"].(float64); n != last[v["who"]] {
			t.Fatalf("%v came at %v", v["n"], last[v["who"]])
		}
		last[v["who"]]++
	}
	all.Wait()
	e.conn.Send(func() {}) // cannot be written down: dropped, the line lives
	e.say(`{"id":"1","type":"get"}`)
	e.next("response")
}

func TestWhatIsAttachedReachesTheTurn(t *testing.T) {
	dir := t.TempDir()
	img, doc := filepath.Join(dir, "a.png"), filepath.Join(dir, "notes.txt")
	for _, p := range []string{img, doc} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	list := "Attached files:\n- " + doc
	for _, c := range []struct {
		r    Request
		text string // "" is refused
	}{
		{Request{Text: " look ", Images: []string{img}, Files: []string{doc}}, "look\n\n" + list},
		{Request{Files: []string{doc}}, list},
		{Request{Images: []string{img}}, "Inspect the attached image."},
		{Request{Text: "x", Images: []string{dir}}, ""},
		{Request{Text: "x", Images: []string{img + "gone"}}, ""},
		{Request{Text: "x", Files: []string{doc + "gone"}}, ""},
		{Request{}, ""},
	} {
		got, err := turnOf(c.r)
		if (err != nil) != (c.text == "") || got.Text != c.text || len(got.Images) != len(c.r.Images) && err == nil {
			t.Errorf("%+v: %+v, %v", c.r, got, err)
		}
	}
}

// Whatever arrives, the line lives, everything with an id has one answer and
// every turn that began ends once.
func FuzzAnyLines(f *testing.F) {
	f.Add("{\"id\":\"1\",\"type\":\"step\",\"text\":\"a\"}\n{\"id\":\"2\",\"type\":\"cancel\"}\n")
	f.Add("{\"id\":\"1\",\"type\":7}\nnull\n\n[]\n{\"id\":[]}")
	f.Add("{\"ID\":\"1\",\"type\":\"get\",\"id\":\"\"}\r\n\x00\xff")
	f.Fuzz(func(t *testing.T, lines string) {
		var out strings.Builder
		var began, over int
		c := New(strings.NewReader(lines), &out)
		if err := c.Serve(Host{
			State: func() any { return 1 },
			Do:    func(r Request) (any, error) { return nil, r.Into(&struct{ Text int }{}) },
			Step:  func(context.Context, Turn) error { return nil },
			After: func() { over++ },
		}); err != nil {
			t.Fatal(err)
		}
		want := map[string]int{}
		for _, l := range strings.Split(lines, "\n") {
			var r Request
			err := json.Unmarshal([]byte(l), &r)
			if strings.TrimSpace(l) != "" && (err == nil || r.ID != "") {
				want[r.ID]++
			}
		}
		for _, l := range strings.Split(strings.TrimSpace(out.String()), "\n") {
			var v struct {
				Type, ID string
				OK       bool
				State    any
			}
			if l == "" {
				continue
			}
			if err := json.Unmarshal([]byte(l), &v); err != nil {
				t.Fatalf("%q: %v", l, err)
			}
			if v.Type == "response" {
				want[v.ID]--
				if v.OK && v.State == nil {
					began++
				}
			}
		}
		for id, n := range want {
			if n != 0 && !strings.ContainsRune(id, '\ufffd') {
				t.Errorf("%q: %d not answered", id, n)
			}
		}
		if over > began { // a stop during a turn also has no state
			t.Error(fmt.Sprint(over, " ends of ", began, " turns"))
		}
	})
}
