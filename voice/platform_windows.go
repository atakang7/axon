//go:build windows

package voice

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
	"unsafe"

	"github.com/atakang7/axon/v2/internal/proctree"
	"golang.org/x/sys/windows"
)

var (
	user32       = windows.NewLazySystemDLL("user32.dll")
	winmm        = windows.NewLazySystemDLL("winmm.dll")
	kernel32     = windows.NewLazySystemDLL("kernel32.dll")
	hookEx       = user32.NewProc("SetWindowsHookExW")
	unhookEx     = user32.NewProc("UnhookWindowsHookEx")
	nextHk       = user32.NewProc("CallNextHookEx")
	getMsg       = user32.NewProc("GetMessageW")
	peekMsg      = user32.NewProc("PeekMessageW")
	postThread   = user32.NewProc("PostThreadMessageW")
	keybd        = user32.NewProc("keybd_event")
	keyState     = user32.NewProc("GetAsyncKeyState")
	getCurThread = kernel32.NewProc("GetCurrentThread")
	getCurTID    = kernel32.NewProc("GetCurrentThreadId")
	setPriority  = kernel32.NewProc("SetThreadPriority")
	inOpen       = winmm.NewProc("waveInOpen")
	inCount      = winmm.NewProc("waveInGetNumDevs")
	inMsg        = winmm.NewProc("waveInMessage")
	inPrep       = winmm.NewProc("waveInPrepareHeader")
	inUnpr       = winmm.NewProc("waveInUnprepareHeader")
	inAdd        = winmm.NewProc("waveInAddBuffer")
	inStart      = winmm.NewProc("waveInStart")
	inStop       = winmm.NewProc("waveInStop")
	inReset      = winmm.NewProc("waveInReset")
	inClose      = winmm.NewProc("waveInClose")
	outOpen      = winmm.NewProc("waveOutOpen")
	outPrep      = winmm.NewProc("waveOutPrepareHeader")
	outUnpr      = winmm.NewProc("waveOutUnprepareHeader")
	outWrite     = winmm.NewProc("waveOutWrite")
	outPause     = winmm.NewProc("waveOutPause")
	outResume    = winmm.NewProc("waveOutRestart")
	outReset     = winmm.NewProc("waveOutReset")
	outClose     = winmm.NewProc("waveOutClose")
	outPos       = winmm.NewProc("waveOutGetPosition")
	playSnd      = winmm.NewProc("PlaySoundW")
)

func sendVoiceSignal(string) error {
	return errors.New("on Windows, hold Right Ctrl to talk; the media keys pause and stop")
}

func playCue(kind int) {
	playSnd.Call(uintptr(unsafe.Pointer(&cues[kind][0])), 0, 0x0001|0x0004) // SND_ASYNC | SND_MEMORY
}

func runVoice(j *voiceHub, foreground bool) error {
	if !foreground {
		// Run as a windowless app: start ourselves detached and return.
		exe, _ := os.Executable()
		cmd := exec.Command(exe, "voice", "-fg")
		_ = os.MkdirAll(voiceDir(), 0o700)
		if log, err := os.Create(filepath.Join(voiceDir(), "voice.log")); err == nil {
			cmd.Stdout, cmd.Stderr = log, log
		}
		proctree.Detach(cmd)
		if err := cmd.Start(); err != nil {
			// Retry without CREATE_BREAKAWAY_FROM_JOB when launched from a
			// terminal/IDE job that forbids breakaway (Access is denied).
			cmd2 := exec.Command(exe, "voice", "-fg")
			cmd2.Stdout, cmd2.Stderr = cmd.Stdout, cmd.Stderr
			proctree.DetachNoBreakaway(cmd2)
			if err2 := cmd2.Start(); err2 != nil {
				return err2
			}
		}
		fmt.Println("Axon Voice is on: hold Right Ctrl to talk.")
		return nil
	}
	name, _ := windows.UTF16PtrFromString("Local\\AxonVoice")
	if _, err := windows.CreateMutex(nil, false, name); err == windows.ERROR_ALREADY_EXISTS {
		return fmt.Errorf("axon voice is already running")
	}
	c := newVoiceCtl(voicePortsFor(j))
	j.ctl = c
	j.ensureBrain(openPlayer)
	hudShow, hudWorking, hudSpeakLevel = hud.set, hud.setWorking, c.speakLevel
	go c.run()
	go keepBenching(j)

	// Isolate WH_KEYBOARD_LL on its own real-time OS thread with zero windows,
	// timers, or GDI/DWM calls so HUD drawing or tray menus can never stall
	// global Windows keyboard input.
	stopHook, err := startKeyboardHook(c)
	if err != nil {
		return err
	}
	defer stopHook()

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	w := newHUD(c)
	fmt.Println("Axon Voice is on. Hold Right Ctrl to talk, release to send.")
	var msg [48]byte
	for {
		if rc, _, _ := getMsg.Call(uintptr(unsafe.Pointer(&msg[0])), 0, 0, 0); int32(rc) <= 0 {
			w.trayRemove()
			c.post(vevent{kind: evQuit})
			time.Sleep(50 * time.Millisecond)
			return nil
		}
		translate.Call(uintptr(unsafe.Pointer(&msg[0])))
		dispatchMsg.Call(uintptr(unsafe.Pointer(&msg[0])))
	}
}
