//go:build !windows

package voice

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/atakang7/axon/v2/internal/datadir"
	"github.com/atakang7/axon/v2/internal/fresh"
	"github.com/atakang7/axon/v2/internal/proctree"
	"github.com/atakang7/axon/v2/voice/audio"
)

// Voice on macOS and Linux. Sound goes through the system's own command-line
// programs, so the binary stays static. Talking is started by `axon voice
// talk`, which the user binds to a shortcut: neither system lets a program
// watch the keyboard without special rights.

// soundProgram returns the first installed program that records from, or plays
// to, the default device as raw 16-bit mono PCM.
func soundProgram(goos string, play bool, rate int, have func(string) bool) ([]string, error) {
	r := strconv.Itoa(rate)
	sox := []string{"-q", "-t", "raw", "-r", r, "-e", "signed-integer", "-b", "16", "-c", "1", "-"}
	var options [][]string
	need := "sox (brew install sox)"
	switch {
	case goos == "darwin" && play:
		options = [][]string{append([]string{"play"}, sox...)}
	case goos == "darwin":
		options = [][]string{append([]string{"rec"}, sox...)}
	case play:
		need = "pacat (pulseaudio-utils), pw-cat (pipewire) or aplay (alsa-utils)"
		options = [][]string{
			{"pacat", "--playback", "--raw", "--format=s16le", "--rate=" + r, "--channels=1", "--latency-msec=50"},
			{"pw-cat", "--playback", "--raw", "--format=s16", "--rate=" + r, "--channels=1", "--latency=50ms", "-"},
			{"aplay", "-q", "-t", "raw", "-f", "S16_LE", "-r", r, "-c", "1", "-"},
		}
	default:
		need = "parec (pulseaudio-utils), pw-cat (pipewire) or arecord (alsa-utils)"
		options = [][]string{
			{"parec", "--raw", "--format=s16le", "--rate=" + r, "--channels=1", "--latency-msec=20"},
			{"pw-cat", "--record", "--raw", "--format=s16", "--rate=" + r, "--channels=1", "--latency=20ms", "-"},
			{"arecord", "-q", "-t", "raw", "-f", "S16_LE", "-r", r, "-c", "1", "-"},
		}
	}
	for _, o := range options {
		if have(o[0]) {
			return o, nil
		}
	}
	return nil, errors.New("voice needs " + need)
}

func installed(name string) bool { _, err := exec.LookPath(name); return err == nil }

func soundCommand(play bool, rate int) (*exec.Cmd, error) {
	argv, err := soundProgram(runtime.GOOS, play, rate, installed)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.WaitDelay = time.Second
	return cmd, nil
}

type recorder struct {
	cmd  *exec.Cmd
	mu   sync.Mutex
	pcm  []byte
	last time.Time
	done chan struct{}
}

func startRecording() (*recorder, error) {
	cmd, err := soundCommand(false, voiceCaptureRate)
	if err != nil {
		return nil, err
	}
	return recordFrom(cmd)
}

func recordFrom(cmd *exec.Cmd) (*recorder, error) {
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	// The program needs a moment to open the microphone, so it starts with credit.
	r := &recorder{cmd: cmd, last: time.Now().Add(2 * time.Second), done: make(chan struct{})}
	go func() {
		defer close(r.done)
		buf := make([]byte, voiceCaptureRate*2/50) // 20 ms
		for {
			n, err := out.Read(buf)
			if n > 0 {
				r.mu.Lock()
				r.pcm = append(r.pcm, buf[:n]...)
				r.last = time.Now()
				r.mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
	return r, nil
}

func (r *recorder) stalled() bool {
	select {
	case <-r.done:
		return true // the program quit: no microphone
	default:
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return time.Since(r.last) > 600*time.Millisecond
}

func (r *recorder) finish() []byte {
	_ = r.cmd.Process.Signal(syscall.SIGTERM) // lets it flush what it has heard
	select {
	case <-r.done:
	case <-time.After(300 * time.Millisecond):
		_ = r.cmd.Process.Kill()
		<-r.done
	}
	_ = r.cmd.Wait()
	return r.pcm[:len(r.pcm)&^1]
}

const (
	playTick  = 20 * time.Millisecond
	playAhead = 100 * time.Millisecond // sent before it is due, so playback has no gaps
)

// pipePlayer feeds the sound program just ahead of real time, so pausing is
// simply not feeding, and the place being heard is known.
type pipePlayer struct {
	mu     sync.Mutex
	rate   int
	cmd    *exec.Cmd
	in     io.WriteCloser
	all    []byte
	fed    int
	heard  time.Duration // played so far, not counting the current stretch
	since  time.Time     // start of the current stretch; zero while not playing
	ended  bool
	paused bool
	quit   chan struct{}
	once   sync.Once
	fin    chan struct{}
}

func openPlayer(rate int) (voicePlayer, error) {
	cmd, err := soundCommand(true, rate)
	if err != nil {
		return nil, err
	}
	return playInto(cmd, rate)
}

func playInto(cmd *exec.Cmd, rate int) (*pipePlayer, error) {
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &pipePlayer{rate: rate, cmd: cmd, in: in, quit: make(chan struct{}), fin: make(chan struct{})}
	go p.feed()
	return p, nil
}

func (p *pipePlayer) bytesIn(d time.Duration) int { return int(d.Seconds()*float64(p.rate)) * 2 }

func (p *pipePlayer) atLocked() time.Duration {
	if p.since.IsZero() {
		return p.heard
	}
	return p.heard + time.Since(p.since)
}

// holdLocked stops the clock.
func (p *pipePlayer) holdLocked() { p.heard, p.since = p.atLocked(), time.Time{} }

func (p *pipePlayer) feed() {
	defer close(p.fin)
	tick := time.NewTicker(playTick)
	defer tick.Stop()
	for {
		p.mu.Lock()
		var next []byte
		finished := p.ended && p.fed == len(p.all)
		if !p.paused && p.fed < len(p.all) {
			if p.since.IsZero() {
				p.since = time.Now()
			}
			// A late start of new sound must not be rushed through.
			if at := p.bytesIn(p.atLocked()); at > p.fed {
				p.heard, p.since = time.Duration(float64(p.fed/2)/float64(p.rate)*float64(time.Second)), time.Now()
			}
			if to := min(len(p.all), p.bytesIn(p.atLocked()+playAhead)); to > p.fed {
				next, p.fed = p.all[p.fed:to], to
			}
		}
		p.mu.Unlock()
		if finished {
			_ = p.in.Close()
			drained := make(chan struct{})
			go func() { _ = p.cmd.Wait(); close(drained) }()
			select {
			case <-drained:
			case <-p.quit:
				_ = p.cmd.Process.Kill()
				<-drained
			}
			return
		}
		if len(next) > 0 {
			if _, err := p.in.Write(next); err != nil { // the program is gone
				_ = p.cmd.Process.Kill()
				_ = p.cmd.Wait()
				return
			}
		}
		select {
		case <-p.quit:
			_ = p.cmd.Process.Kill()
			_ = p.cmd.Wait()
			return
		case <-tick.C:
		}
	}
}

func (p *pipePlayer) write(pcm []byte) { p.mu.Lock(); p.all = append(p.all, pcm...); p.mu.Unlock() }
func (p *pipePlayer) end()             { p.mu.Lock(); p.ended = true; p.mu.Unlock() }
func (p *pipePlayer) pause()           { p.mu.Lock(); p.paused = true; p.holdLocked(); p.mu.Unlock() }
func (p *pipePlayer) resume()          { p.mu.Lock(); p.paused = false; p.mu.Unlock() }

// stop kills the program itself too: feed may be stuck handing it sound.
func (p *pipePlayer) stop() { p.once.Do(func() { close(p.quit); _ = p.cmd.Process.Kill() }) }

func (p *pipePlayer) done() <-chan struct{} { return p.fin }

func (p *pipePlayer) level() float64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	at := p.bytesIn(p.atLocked())
	if p.paused || at >= p.fed {
		return 0
	}
	return math.Min(1, audio.RMS(p.all[at:min(p.fed, at+p.bytesIn(playTick))])*4)
}

func playCue(kind int) {
	go func() {
		p, err := openPlayer(44100)
		if err != nil {
			return
		}
		p.write(cues[kind][44:]) // without the WAV header
		p.end()
		<-p.done()
	}()
}

// talkKeyHeld: there is no held key here, a shortcut starts and ends talking.
func talkKeyHeld() bool { return false }

func voiceSocket() string { return filepath.Join(datadir.Voice(), "voice.sock") }

// voiceSignals are the words `axon voice <word>` sends to the running voice.
var voiceSignals = map[string]int{"talk": evToggle, "pause": evPlayPause, "stop": evStop, "again": evReplay, "quit": evQuit}

func sendVoiceSignal(word string) error {
	c, err := net.DialTimeout("unix", voiceSocket(), time.Second)
	if err != nil {
		return errors.New("axon voice is not running: start it with `axon voice`")
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := fmt.Fprintln(c, word); err != nil {
		return err
	}
	answer, err := bufio.NewReader(c).ReadString('\n')
	if err == nil && strings.TrimSpace(answer) != "ok" {
		err = errors.New("axon voice did not understand " + strconv.Quote(word))
	}
	return err
}

// listenVoiceSignals also makes sure only one voice runs.
func listenVoiceSignals() (net.Listener, error) {
	if err := os.MkdirAll(datadir.Voice(), 0o700); err != nil {
		return nil, err
	}
	if c, err := net.DialTimeout("unix", voiceSocket(), time.Second); err == nil {
		_ = c.Close()
		return nil, errors.New("axon voice is already running")
	}
	_ = os.Remove(voiceSocket()) // left behind by a crash
	return net.Listen("unix", voiceSocket())
}

// serveVoiceSignals passes signals on until told to quit.
func serveVoiceSignals(l net.Listener, post func(vevent)) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		_ = c.SetDeadline(time.Now().Add(time.Second))
		word, _ := bufio.NewReader(c).ReadString('\n')
		kind, ok := voiceSignals[strings.TrimSpace(word)]
		if ok {
			post(vevent{kind: kind})
			fmt.Fprintln(c, "ok")
		} else {
			fmt.Fprintln(c, "unknown")
		}
		_ = c.Close()
		if ok && kind == evQuit {
			return
		}
	}
}

func runVoice(j *voiceHub, foreground bool) error {
	for _, play := range []bool{false, true} { // say what is missing now, not at the first word
		if _, err := soundCommand(play, voiceCaptureRate); err != nil {
			return err
		}
	}
	const how = "Bind `axon voice talk` to a shortcut: press to talk, press again to send."
	if !foreground {
		if on, err := net.DialTimeout("unix", voiceSocket(), time.Second); err == nil {
			_ = on.Close()
			fmt.Println("Axon Voice was already on. " + how)
			return nil
		}
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		cmd := exec.Command(exe, "voice", "-fg")
		proctree.Detach(cmd)
		if err := cmd.Start(); err != nil {
			return err
		}
		fmt.Println("Axon Voice is on. " + how)
		return nil
	}
	l, err := listenVoiceSignals()
	if err != nil {
		return err
	}
	c := newVoiceCtl(voicePortsFor(j))
	j.ctl = c
	j.ensureBrain(openPlayer)
	go c.run()
	go keepBenching(j)
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	go func() { <-stop; _ = l.Close() }()
	fmt.Println("Axon Voice is on. " + how)
	fresh.OnReplaced(func() bool { return c.atRest() && l.Close() == nil })
	serveVoiceSignals(l, c.post)
	_ = l.Close()
	c.post(vevent{kind: evQuit})
	time.Sleep(50 * time.Millisecond)
	return nil
}
