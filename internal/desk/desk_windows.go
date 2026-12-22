//go:build windows

package desk

import (
	"errors"
	"fmt"
	"image"
	"image/png"
	"math"
	"os"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	u32  = windows.NewLazySystemDLL("user32.dll")
	g32  = windows.NewLazySystemDLL("gdi32.dll")
	k32  = windows.NewLazySystemDLL("kernel32.dll")
	sh32 = windows.NewLazySystemDLL("shell32.dll")
	ole  = windows.NewLazySystemDLL("ole32.dll")

	procEnumWindows              = u32.NewProc("EnumWindows")
	procIsWindowVisible          = u32.NewProc("IsWindowVisible")
	procGetWindowTextW           = u32.NewProc("GetWindowTextW")
	procGetWindowTextLengthW     = u32.NewProc("GetWindowTextLengthW")
	procGetWindowThreadProcessId = u32.NewProc("GetWindowThreadProcessId")
	procGetForegroundWindow      = u32.NewProc("GetForegroundWindow")
	procSetForegroundWindow      = u32.NewProc("SetForegroundWindow")
	procShowWindow               = u32.NewProc("ShowWindow")
	procIsIconic                 = u32.NewProc("IsIconic")
	procPostMessageW             = u32.NewProc("PostMessageW")
	procKeybdEvent               = u32.NewProc("keybd_event")
	procOpenClipboard            = u32.NewProc("OpenClipboard")
	procCloseClipboard           = u32.NewProc("CloseClipboard")
	procEmptyClipboard           = u32.NewProc("EmptyClipboard")
	procGetClipboardData         = u32.NewProc("GetClipboardData")
	procSetClipboardData         = u32.NewProc("SetClipboardData")
	procGetDC                    = u32.NewProc("GetDC")
	procReleaseDC                = u32.NewProc("ReleaseDC")
	procMonitorFromWindow        = u32.NewProc("MonitorFromWindow")
	procGetMonitorInfoW          = u32.NewProc("GetMonitorInfoW")
	procSetThreadDpiAwareness    = u32.NewProc("SetThreadDpiAwarenessContext")

	procCreateCompatibleDC     = g32.NewProc("CreateCompatibleDC")
	procDeleteDC               = g32.NewProc("DeleteDC")
	procCreateCompatibleBitmap = g32.NewProc("CreateCompatibleBitmap")
	procDeleteObject           = g32.NewProc("DeleteObject")
	procSelectObject           = g32.NewProc("SelectObject")
	procBitBlt                 = g32.NewProc("BitBlt")
	procGetDIBits              = g32.NewProc("GetDIBits")

	procGlobalAlloc  = k32.NewProc("GlobalAlloc")
	procGlobalLock   = k32.NewProc("GlobalLock")
	procGlobalUnlock = k32.NewProc("GlobalUnlock")
	procGlobalFree   = k32.NewProc("GlobalFree")

	procShellExecuteW = sh32.NewProc("ShellExecuteW")

	procCoInitializeEx   = ole.NewProc("CoInitializeEx")
	procCoCreateInstance = ole.NewProc("CoCreateInstance")
)

// NewPlatformAudio returns the native Windows WASAPI audio controller.
func NewPlatformAudio() AudioController { return &winAudio{} }

// NewPlatformDesktop returns the native Win32 desktop controller.
func NewPlatformDesktop() DesktopController { return &winDesktop{} }

// --- Windows WASAPI COM Audio Controller (Zero CGO, <1ms latency) ---

var (
	clsidMMDeviceEnumerator = windows.GUID{Data1: 0xBCDE0395, Data2: 0xE52F, Data3: 0x467C, Data4: [8]byte{0x8E, 0x3D, 0xC4, 0x57, 0x92, 0x91, 0x69, 0x2E}}
	iidIMMDeviceEnumerator  = windows.GUID{Data1: 0xA95664D2, Data2: 0x9614, Data3: 0x4F35, Data4: [8]byte{0xA7, 0x46, 0xDE, 0x8D, 0xB6, 0x36, 0x17, 0xE6}}
	iidIAudioEndpointVolume = windows.GUID{Data1: 0x5CDF2C82, Data2: 0x841E, Data3: 0x4546, Data4: [8]byte{0x97, 0x22, 0x0C, 0xF7, 0x40, 0x78, 0x22, 0x9A}}
	iidIAudioMeterInfo      = windows.GUID{Data1: 0xC02216F6, Data2: 0x8C67, Data3: 0x4B5B, Data4: [8]byte{0x9D, 0x00, 0xD0, 0x08, 0xE7, 0x3E, 0x00, 0x64}}
)

type comObj struct{ vt *[32]uintptr }

func (o *comObj) release() {
	if o != nil && o.vt != nil {
		_, _, _ = syscall.SyscallN(o.vt[2], uintptr(unsafe.Pointer(o)))
	}
}

func defaultRenderDevice() (*comObj, error) {
	// COINIT_MULTITHREADED = 0x0; ignore RPC_E_CHANGED_MODE (0x80010106).
	_, _, _ = procCoInitializeEx.Call(0, 0)
	var enum *comObj
	hr, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidMMDeviceEnumerator)),
		0,
		23, // CLSCTX_ALL
		uintptr(unsafe.Pointer(&iidIMMDeviceEnumerator)),
		uintptr(unsafe.Pointer(&enum)),
	)
	if hr != 0 || enum == nil {
		return nil, fmt.Errorf("WASAPI enumerator failed (hr=0x%x)", hr)
	}
	defer enum.release()

	// IMMDeviceEnumerator::GetDefaultAudioEndpoint (vtable slot 4): eRender=0, eMultimedia=1
	var dev *comObj
	hr, _, _ = syscall.SyscallN(enum.vt[4], uintptr(unsafe.Pointer(enum)), 0, 1, uintptr(unsafe.Pointer(&dev)))
	if hr != 0 || dev == nil {
		return nil, fmt.Errorf("no active speaker endpoint (hr=0x%x)", hr)
	}
	return dev, nil
}

func activateAudioInterface(dev *comObj, iid *windows.GUID) (*comObj, error) {
	// IMMDevice::Activate (vtable slot 3)
	var obj *comObj
	hr, _, _ := syscall.SyscallN(
		dev.vt[3],
		uintptr(unsafe.Pointer(dev)),
		uintptr(unsafe.Pointer(iid)),
		23, // CLSCTX_ALL
		0,
		uintptr(unsafe.Pointer(&obj)),
	)
	if hr != 0 || obj == nil {
		return nil, fmt.Errorf("WASAPI Activate failed (hr=0x%x)", hr)
	}
	return obj, nil
}

type winAudio struct{}

func (w *winAudio) Status() (AudioStatus, error) {
	dev, err := defaultRenderDevice()
	if err != nil {
		return AudioStatus{}, err
	}
	defer dev.release()

	var st AudioStatus
	if ep, err := activateAudioInterface(dev, &iidIAudioEndpointVolume); err != nil {
		return st, err
	} else {
		defer ep.release()
		// GetMasterVolumeLevelScalar = slot 9; GetMute = slot 15
		var vol float32
		if hr, _, _ := syscall.SyscallN(ep.vt[9], uintptr(unsafe.Pointer(ep)), uintptr(unsafe.Pointer(&vol))); hr != 0 {
			return st, fmt.Errorf("the volume cannot be read (hr=0x%x)", hr) // 0 would mean silent
		}
		st.VolumePercent = int(math.Round(float64(vol) * 100))
		var mute int32
		if hr, _, _ := syscall.SyscallN(ep.vt[15], uintptr(unsafe.Pointer(ep)), uintptr(unsafe.Pointer(&mute))); hr == 0 {
			st.Muted = mute != 0
		}
	}

	if meter, err := activateAudioInterface(dev, &iidIAudioMeterInfo); err == nil {
		defer meter.release()
		// Sample 3 times across 120 ms so brief waveform zero-crossings don't false-negative.
		var maxPeak float64
		for i := range 3 {
			var peak float32
			// IAudioMeterInformation::GetPeakValue = slot 3
			if hr, _, _ := syscall.SyscallN(meter.vt[3], uintptr(unsafe.Pointer(meter)), uintptr(unsafe.Pointer(&peak))); hr == 0 {
				if float64(peak) > maxPeak {
					maxPeak = float64(peak)
				}
			}
			if maxPeak > 0.004 || i == 2 {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		st.PeakLevel = math.Round(maxPeak*10000) / 10000
		st.IsPlayingAudio = !st.Muted && st.VolumePercent > 0 && maxPeak > 0.003
	}
	return st, nil
}

func (w *winAudio) SetVolume(percent int) error {
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	dev, err := defaultRenderDevice()
	if err != nil {
		return err
	}
	defer dev.release()
	ep, err := activateAudioInterface(dev, &iidIAudioEndpointVolume)
	if err != nil {
		return err
	}
	defer ep.release()
	scalar := float32(percent) / 100.0
	// SetMasterVolumeLevelScalar = slot 7 (float32 passed in low 32 bits on x64 ABI)
	hr, _, _ := syscall.SyscallN(ep.vt[7], uintptr(unsafe.Pointer(ep)), uintptr(math.Float32bits(scalar)), 0)
	if hr != 0 {
		return fmt.Errorf("SetMasterVolumeLevelScalar failed (hr=0x%x)", hr)
	}
	if percent > 0 {
		// Unmute automatically when user explicitly sets a positive volume.
		_, _, _ = syscall.SyscallN(ep.vt[14], uintptr(unsafe.Pointer(ep)), 0, 0)
	}
	return nil
}

func (w *winAudio) SetMuted(muted bool) error {
	dev, err := defaultRenderDevice()
	if err != nil {
		return err
	}
	defer dev.release()
	ep, err := activateAudioInterface(dev, &iidIAudioEndpointVolume)
	if err != nil {
		return err
	}
	defer ep.release()
	var flag uintptr
	if muted {
		flag = 1
	}
	// SetMute = slot 14
	hr, _, _ := syscall.SyscallN(ep.vt[14], uintptr(unsafe.Pointer(ep)), flag, 0)
	if hr != 0 {
		return fmt.Errorf("SetMute failed (hr=0x%x)", hr)
	}
	return nil
}

func (w *winAudio) MediaKey(action string) error {
	var vk uintptr
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "play", "pause", "play_pause", "toggle":
		vk = 0xB3 // VK_MEDIA_PLAY_PAUSE
	case "next", "skip":
		vk = 0xB0 // VK_MEDIA_NEXT_TRACK
	case "prev", "previous", "back":
		vk = 0xB1 // VK_MEDIA_PREV_TRACK
	case "stop":
		vk = 0xB2 // VK_MEDIA_STOP
	case "vol_up", "up":
		vk = 0xAF // VK_VOLUME_UP
	case "vol_down", "down":
		vk = 0xAE // VK_VOLUME_DOWN
	case "mute":
		vk = 0xAD // VK_VOLUME_MUTE
	default:
		return fmt.Errorf("unknown media key action %q", action)
	}
	_, _, _ = procKeybdEvent.Call(vk, 0, 0, 0)
	_, _, _ = procKeybdEvent.Call(vk, 0, 2, 0) // KEYEVENTF_KEYUP
	return nil
}

// --- Win32 Desktop Controller (Windows, Clipboard, Launch, Fast BitBlt PNG) ---

type winDesktop struct{}

// The callback Windows calls for each window is made once: Go never frees one,
// and crashes the program after about 2000.
var (
	enumMu    sync.Mutex
	enumEach  func(hwnd uintptr)
	enumProcs = sync.OnceValue(func() uintptr {
		return syscall.NewCallback(func(hwnd, _ uintptr) uintptr { enumEach(hwnd); return 1 })
	})
)

// asleep is a store app that is not open: its window counts as visible anyway.
// (A window on another virtual desktop is hidden in a different way.)
func asleep(hwnd uintptr) bool {
	const byItself = 1
	var hidden uint32
	err := windows.DwmGetWindowAttribute(windows.HWND(hwnd), windows.DWMWA_CLOAKED, unsafe.Pointer(&hidden), uint32(unsafe.Sizeof(hidden)))
	return err == nil && hidden&byItself != 0
}

func (d *winDesktop) ListWindows() ([]WindowInfo, error) {
	fg, _, _ := procGetForegroundWindow.Call()
	var out []WindowInfo
	enumMu.Lock()
	defer enumMu.Unlock()
	enumEach = func(hwnd uintptr) {
		vis, _, _ := procIsWindowVisible.Call(hwnd)
		if vis == 0 || asleep(hwnd) {
			return
		}
		length, _, _ := procGetWindowTextLengthW.Call(hwnd)
		if length == 0 {
			return
		}
		buf := make([]uint16, length+1)
		_, _, _ = procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), length+1)
		title := strings.TrimSpace(windows.UTF16ToString(buf))
		if title == "" || title == "Program Manager" || title == "AxonAxon VoiceHUD" {
			return
		}
		var pid uint32
		_, _, _ = procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
		out = append(out, WindowInfo{
			Handle: hwnd,
			PID:    int(pid),
			Title:  title,
			Active: hwnd == fg,
		})
	}
	_, _, _ = procEnumWindows.Call(enumProcs(), 0)
	return out, nil
}

func (d *winDesktop) FocusWindow(titleQuery string) (WindowInfo, error) {
	win, err := d.matchWindow(titleQuery)
	if err != nil {
		return WindowInfo{}, err
	}
	iconic, _, _ := procIsIconic.Call(win.Handle)
	if iconic != 0 {
		_, _, _ = procShowWindow.Call(win.Handle, 9) // SW_RESTORE
	}
	for try := range 2 {
		if try == 1 {
			// Windows lets only the program with the latest input take the front.
			// Letting go of a key that does not exist is such an input, and does nothing.
			const noKey, keyUp = 0xE8, 2
			_, _, _ = procKeybdEvent.Call(noKey, 0, keyUp, 0)
		}
		_, _, _ = procSetForegroundWindow.Call(win.Handle)
		for end := time.Now().Add(200 * time.Millisecond); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			if fg, _, _ := procGetForegroundWindow.Call(); fg == win.Handle {
				win.Active = true
				return win, nil
			}
		}
	}
	return win, fmt.Errorf("Windows did not let %q come to the front", win.Title)
}

func (d *winDesktop) CloseWindow(titleQuery string) (WindowInfo, error) {
	list, err := d.ListWindows()
	if err != nil {
		return WindowInfo{}, err
	}
	win, err := windowToClose(list, titleQuery)
	if err != nil {
		return WindowInfo{}, err
	}
	const wmClose = 0x0010
	if ok, _, err := procPostMessageW.Call(win.Handle, wmClose, 0, 0); ok == 0 {
		return WindowInfo{}, fmt.Errorf("could not close %q: %w", win.Title, err)
	}
	return win, nil
}

func (d *winDesktop) matchWindow(query string) (WindowInfo, error) {
	list, err := d.ListWindows()
	if err != nil {
		return WindowInfo{}, err
	}
	return findWindow(list, query)
}

func (d *winDesktop) OpenTarget(urlOrPath string) error {
	target := strings.TrimSpace(urlOrPath)
	if target == "" {
		return errors.New("empty target")
	}
	verb, _ := windows.UTF16PtrFromString("open")
	file, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	rc, _, _ := procShellExecuteW.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(file)), 0, 0, 1) // SW_SHOWNORMAL
	if rc <= 32 {
		return fmt.Errorf("ShellExecute failed for %q (code=%d)", target, rc)
	}
	return nil
}

// openClipboard waits a moment for a program that is using it. The clipboard
// belongs to the thread that opened it, so the caller stays on that thread.
func openClipboard() (closeIt func(), err error) {
	runtime.LockOSThread()
	for range 20 {
		if r, _, _ := procOpenClipboard.Call(0); r != 0 {
			return func() { _, _, _ = procCloseClipboard.Call(); runtime.UnlockOSThread() }, nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	runtime.UnlockOSThread()
	return nil, errors.New("clipboard busy")
}

func (d *winDesktop) GetClipboard() (string, error) {
	closeIt, err := openClipboard()
	if err != nil {
		return "", err
	}
	defer closeIt()
	const cfUnicodeText = 13
	h, _, _ := procGetClipboardData.Call(cfUnicodeText)
	if h == 0 {
		return "", nil
	}
	ptr, _, _ := procGlobalLock.Call(h)
	if ptr == 0 {
		return "", nil
	}
	defer procGlobalUnlock.Call(h)
	return windows.UTF16PtrToString(*(**uint16)(unsafe.Pointer(&ptr))), nil
}

func (d *winDesktop) SetClipboard(text string) error {
	u16, err := windows.UTF16FromString(text)
	if err != nil {
		return err
	}
	closeIt, err := openClipboard()
	if err != nil {
		return err
	}
	defer closeIt()
	_, _, _ = procEmptyClipboard.Call()
	size := uintptr(len(u16) * 2)
	const gmemMoveable = 0x0002
	hMem, _, _ := procGlobalAlloc.Call(gmemMoveable, size)
	if hMem == 0 {
		return errors.New("GlobalAlloc failed")
	}
	ptr, _, _ := procGlobalLock.Call(hMem)
	if ptr == 0 {
		_, _, _ = procGlobalFree.Call(hMem)
		return errors.New("GlobalLock failed")
	}
	dst := unsafe.Slice(*(**uint16)(unsafe.Pointer(&ptr)), len(u16))
	copy(dst, u16)
	_, _, _ = procGlobalUnlock.Call(hMem)
	const cfUnicodeText = 13
	if rc, _, _ := procSetClipboardData.Call(cfUnicodeText, hMem); rc == 0 {
		_, _, _ = procGlobalFree.Call(hMem) // still ours when Windows did not take it
		return errors.New("SetClipboardData failed")
	}
	return nil
}

type bitmapInfoHeader struct {
	Size          uint32
	Width         int32
	Height        int32
	Planes        uint16
	BitCount      uint16
	Compression   uint32
	SizeImage     uint32
	XPelsPerMeter int32
	YPelsPerMeter int32
	ClrUsed       uint32
	ClrImportant  uint32
}

// CaptureScreenPNG snapshots the primary monitor in ~25ms via GDI BitBlt.
type monitorInfo struct {
	Size          uint32
	Monitor, Work windows.Rect
	Flags         uint32
}

// screenInUse is where the monitor with the user's current window is.
func screenInUse() (windows.Rect, error) {
	const orPrimary = 1
	fg, _, _ := procGetForegroundWindow.Call()
	mon, _, _ := procMonitorFromWindow.Call(fg, orPrimary)
	mi := monitorInfo{Size: uint32(unsafe.Sizeof(monitorInfo{}))}
	ok, _, _ := procGetMonitorInfoW.Call(mon, uintptr(unsafe.Pointer(&mi)))
	if ok == 0 || mi.Monitor.Right <= mi.Monitor.Left || mi.Monitor.Bottom <= mi.Monitor.Top {
		return windows.Rect{}, errors.New("no screen found")
	}
	return mi.Monitor, nil
}

// realPixels makes this thread see the screen as it is. On a scaled display
// (125 %, 150 %) Windows otherwise gives a smaller screen, and a picture of
// only a part of it. The thread must be locked; call the result to go back.
func realPixels() func() {
	const perMonitorV2 = ^uintptr(3) // -4
	if procSetThreadDpiAwareness.Find() != nil {
		return func() {} // before Windows 10
	}
	was, _, _ := procSetThreadDpiAwareness.Call(perMonitorV2)
	return func() {
		if was != 0 {
			procSetThreadDpiAwareness.Call(was)
		}
	}
}

func (d *winDesktop) CaptureScreenPNG(outPath string) (string, error) {
	const srccopy = 0x00CC0020
	// Windows takes a screen handle back only from the thread it gave it to.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer realPixels()()
	at, err := screenInUse()
	if err != nil {
		return "", err
	}
	w, h := uintptr(at.Right-at.Left), uintptr(at.Bottom-at.Top)

	hdcScreen, _, _ := procGetDC.Call(0)
	if hdcScreen == 0 {
		return "", errors.New("GetDC failed")
	}
	defer procReleaseDC.Call(0, hdcScreen)

	hdcMem, _, _ := procCreateCompatibleDC.Call(hdcScreen)
	if hdcMem == 0 {
		return "", errors.New("CreateCompatibleDC failed")
	}
	defer procDeleteDC.Call(hdcMem)

	hBmp, _, _ := procCreateCompatibleBitmap.Call(hdcScreen, w, h)
	if hBmp == 0 {
		return "", errors.New("CreateCompatibleBitmap failed")
	}
	defer procDeleteObject.Call(hBmp)

	old, _, _ := procSelectObject.Call(hdcMem, hBmp)
	defer procSelectObject.Call(hdcMem, old)

	ok, _, _ := procBitBlt.Call(hdcMem, 0, 0, w, h, hdcScreen, uintptr(at.Left), uintptr(at.Top), srccopy)
	if ok == 0 {
		return "", errors.New("BitBlt failed")
	}

	bi := bitmapInfoHeader{
		Size:     uint32(unsafe.Sizeof(bitmapInfoHeader{})),
		Width:    int32(w),
		Height:   -int32(h), // top-down DIB
		Planes:   1,
		BitCount: 32,
	}
	bgra := make([]byte, int(w)*int(h)*4)
	lines, _, _ := procGetDIBits.Call(
		hdcMem, hBmp, 0, h,
		uintptr(unsafe.Pointer(&bgra[0])),
		uintptr(unsafe.Pointer(&bi)),
		0, // DIB_RGB_COLORS
	)
	if lines == 0 {
		return "", errors.New("GetDIBits failed")
	}

	img := image.NewRGBA(image.Rect(0, 0, int(w), int(h)))
	// Swap BGRA -> RGBA.
	for i := 0; i+3 < len(bgra); i += 4 {
		img.Pix[i+0] = bgra[i+2]
		img.Pix[i+1] = bgra[i+1]
		img.Pix[i+2] = bgra[i+0]
		img.Pix[i+3] = 255
	}

	outPath, err = shotPath(outPath)
	if err != nil {
		return "", err
	}
	f, err := os.Create(outPath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		return "", err
	}
	return outPath, nil
}
