package pchelper

import (
	"time"
	"unsafe"
)

var (
	procGetLastInputInfo = u32.NewProc("GetLastInputInfo")
	procGetTickCount     = k32.NewProc("GetTickCount")
)

func (d *winDesktop) IdleFor() (time.Duration, error) {
	in := struct{ size, tick uint32 }{size: 8}
	if ok, _, err := procGetLastInputInfo.Call(uintptr(unsafe.Pointer(&in))); ok == 0 {
		return 0, err
	}
	now, _, _ := procGetTickCount.Call()
	return time.Duration(uint32(now)-in.tick) * time.Millisecond, nil
}

// HasDesktop reports whether someone could be sitting at this machine.
func HasDesktop() bool { return true }
