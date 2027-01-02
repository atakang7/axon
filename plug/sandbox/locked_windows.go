package sandbox

import (
	"encoding/binary"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"github.com/atakang7/axon/v2/acp/walls"

	"golang.org/x/sys/windows"
)

// Windows pays no attention to a "denied" line when it is a room that asks, so
// a locked file is one where the folder's writing key has lost its right to
// write. Another room may have the same folder without this lock: it carries a
// key of its own to the file, which the lock writes down beside the others.

var procSetFileSecurityW = advapi32.NewProc("SetFileSecurityW")

// moving is what it takes to rename or delete a folder, or what is in it
// without asking each thing, and to change who may.
const moving = windows.DELETE | windows.WRITE_DAC | windows.WRITE_OWNER | 0x40

// lockOS locks r.locked, and returns the keys to what other rooms locked in
// the same folders and this one does not.
func (r *Room) lockOS() (unlocked []*syscall.SID, err error) {
	for _, l := range r.locked {
		for _, g := range r.folders {
			if g.Write && walls.Within(l, g.Path) {
				if err := noteLock(g, l); err != nil {
					return nil, err
				}
			}
		}
		err := filepath.WalkDir(l, func(path string, _ fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			return r.takeWrite(path, l)
		})
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
	}
	if err := r.relock(); err != nil {
		return nil, err
	}
	for _, g := range r.folders {
		for _, l := range notedLocks(g) {
			if r.isLocked(l) {
				continue
			}
			key, err := unlockKey(l)
			if err != nil {
				return nil, err
			}
			unlocked = append(unlocked, key)
		}
	}
	return unlocked, nil
}

// relock looks at the locks again and mends them.
func (r *Room) relock() error {
	for _, l := range r.locked {
		if _, err := os.Lstat(l); err != nil {
			continue
		}
		if err := r.takeWrite(l, l); err != nil {
			return err
		}
		for _, dir := range r.above(l) {
			if err := r.takeWrite(dir, ""); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *Room) isLocked(path string) bool {
	for _, l := range r.locked {
		if strings.EqualFold(l, path) {
			return true
		}
	}
	return false
}

func unlockKey(path string) (*syscall.SID, error) {
	return capability("axon.unlocked." + strings.ToLower(path))
}

// lockNotes is where the locks in g's folder are written down.
func lockNotes(g FolderGrant) (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	key, err := folderKey(g)
	if err != nil {
		return "", err
	}
	id, err := key.String()
	return filepath.Join(cache, "axon", "locks", id+".locked"), err
}

func notedLocks(g FolderGrant) []string {
	if !g.Write {
		return nil
	}
	file, err := lockNotes(g)
	if err != nil {
		return nil
	}
	data, _ := os.ReadFile(file)
	return strings.FieldsFunc(string(data), func(c rune) bool { return c == '\n' })
}

func noteLock(g FolderGrant, path string) error {
	for _, l := range notedLocks(g) {
		if strings.EqualFold(l, path) {
			return nil
		}
	}
	file, err := lockNotes(g)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(path + "\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// takeWrite takes the right to change path from the keys of the writable
// folders it lies in. With locked empty, path is a folder above a locked one:
// it only loses the right to be moved away, and what is in it keeps its own.
func (r *Room) takeWrite(path, locked string) error {
	keys := map[string]bool{}
	for _, g := range r.folders {
		if !g.Write || !walls.Within(path, g.Path) || (locked != "" && !walls.Within(locked, g.Path)) {
			continue
		}
		key, err := folderKey(g)
		if err != nil {
			return err
		}
		id, err := key.String()
		if err != nil {
			return err
		}
		keys[id] = true
	}
	old, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	dacl, _, err := old.DACL()
	if err != nil {
		return err
	}
	const inheritOnly, inheritable = windows.INHERIT_ONLY_ACE, windows.OBJECT_INHERIT_ACE | windows.CONTAINER_INHERIT_ACE
	var lines [][]byte
	line := func(from []byte, flags byte, mask uint32) {
		l := append([]byte(nil), from...)
		l[1] = flags
		binary.LittleEndian.PutUint32(l[4:], mask)
		lines = append(lines, l)
	}
	changed := false
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return err
		}
		raw := unsafe.Slice((*byte)(unsafe.Pointer(ace)), ace.Header.AceSize)
		flags, mask := ace.Header.AceFlags, uint32(ace.Mask)
		if ace.Header.AceType != 0 || !keys[(*windows.SID)(unsafe.Pointer(&ace.SidStart)).String()] {
			line(raw, flags, mask)
			continue
		}
		switch {
		case locked != "":
			line(raw, flags, mask&fileGenericRead)
			changed = changed || mask&^fileGenericRead != 0
		case flags&inheritOnly != 0 || mask&moving == 0:
			line(raw, flags, mask)
		default:
			changed = true
			line(raw, flags&^inheritable, mask&^moving)
			if flags&inheritable != 0 {
				line(raw, flags|inheritOnly, mask)
			}
		}
	}
	if !changed {
		return nil
	}
	if locked != "" {
		key, err := unlockKey(locked)
		if err != nil {
			return err
		}
		sid := (*windows.SID)(unsafe.Pointer(key))
		own := make([]byte, 8, 8+sid.Len())
		own = append(own, unsafe.Slice((*byte)(unsafe.Pointer(sid)), sid.Len())...)
		binary.LittleEndian.PutUint16(own[2:], uint16(len(own)))
		binary.LittleEndian.PutUint32(own[4:], fileAllAccess)
		if info, err := os.Lstat(path); err == nil && info.IsDir() {
			own[1] = inheritable
		}
		lines = append([][]byte{own}, lines...)
	}
	return setLines(path, old, lines)
}

// setLines writes path's list, and only path's: SetNamedSecurityInfo would
// walk through every file below.
func setLines(path string, old *windows.SECURITY_DESCRIPTOR, lines [][]byte) error {
	acl := make([]byte, 8)
	acl[0] = 2 // the revision every file list has
	for _, l := range lines {
		acl = append(acl, l...)
	}
	binary.LittleEndian.PutUint16(acl[2:], uint16(len(acl)))
	binary.LittleEndian.PutUint16(acl[4:], uint16(len(lines)))
	sd, err := windows.NewSecurityDescriptor()
	if err != nil {
		return err
	}
	if err := sd.SetDACL((*windows.ACL)(unsafe.Pointer(&acl[0])), true, false); err != nil {
		return err
	}
	control, _, err := old.Control()
	if err != nil {
		return err
	}
	const inherited = windows.SE_DACL_PROTECTED | windows.SE_DACL_AUTO_INHERITED
	if err := sd.SetControl(inherited|windows.SE_DACL_AUTO_INHERIT_REQ, control&inherited|windows.SE_DACL_AUTO_INHERIT_REQ); err != nil {
		return err
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	if ok, _, err := procSetFileSecurityW.Call(uintptr(unsafe.Pointer(p)), daclSecurityInformation, uintptr(unsafe.Pointer(sd))); ok == 0 {
		return err
	}
	return nil
}
