//go:build windows

package sandbox

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var (
	userenv                    = syscall.NewLazyDLL("userenv.dll")
	procCreateAppContainer     = userenv.NewProc("CreateAppContainerProfile")
	procDeriveAppContainerSid  = userenv.NewProc("DeriveAppContainerSidFromAppContainerName")
	procDeleteAppContainer     = userenv.NewProc("DeleteAppContainerProfile")
	kernelbase                 = syscall.NewLazyDLL("kernelbase.dll")
	procCreateContainerToken   = kernelbase.NewProc("CreateAppContainerToken")
	advapi32                   = syscall.NewLazyDLL("advapi32.dll")
	procSetEntriesInAclW       = advapi32.NewProc("SetEntriesInAclW")
	procGetNamedSecurityInfoW  = advapi32.NewProc("GetNamedSecurityInfoW")
	procSetNamedSecurityInfoW  = advapi32.NewProc("SetNamedSecurityInfoW")
	procConvertStringSidToSidW = advapi32.NewProc("ConvertStringSidToSidW")
	procFreeSid                = advapi32.NewProc("FreeSid")
	procGetAce                 = advapi32.NewProc("GetAce")
	procDeriveCapability       = kernelbase.NewProc("DeriveCapabilitySidsFromName")
)

const (
	seFileObject                   = 1
	daclSecurityInformation        = 0x00000004
	grantAccess                    = 1
	subContainersAndObjectsInherit = 0x3
	trusteeIsSID                   = 0
	trusteeIsUnknown               = 0
	fileAllAccess                  = 0x001F01FF
	fileGenericRead                = 0x001200A9
	seGroupEnabled                 = 0x00000004
	internetClientSID              = "S-1-15-3-1"
)

type sidAndAttributes struct {
	Sid        *syscall.SID
	Attributes uint32
}

type securityCapabilities struct {
	AppContainerSid *syscall.SID
	Capabilities    *sidAndAttributes
	CapabilityCount uint32
	Reserved        uint32
}

type trusteeW struct {
	MultipleTrustee          uintptr
	MultipleTrusteeOperation uint32
	TrusteeForm              uint32
	TrusteeType              uint32
	Name                     uintptr
}

type explicitAccessW struct {
	AccessPermissions uint32
	AccessMode        uint32
	Inheritance       uint32
	Trustee           trusteeW
}

// osRoom is an AppContainer: an identity with no rights of its own. Programs
// start with its token and reach only the folders it carries a key to.
type osRoom struct {
	profileName string
	sid         *syscall.SID
	token       syscall.Token
}

func (r *Room) openOS() error {
	name := fmt.Sprintf("axon.room.%s.%d", sanitizeName(r.cfg.Name), time.Now().UnixNano())
	namePtr, _ := syscall.UTF16PtrFromString(name)
	dispPtr, _ := syscall.UTF16PtrFromString("Axon Sandbox Room")
	descPtr, _ := syscall.UTF16PtrFromString("Axon tool sandbox")

	var sid *syscall.SID
	r1, _, _ := procCreateAppContainer.Call(
		uintptr(unsafe.Pointer(namePtr)),
		uintptr(unsafe.Pointer(dispPtr)),
		uintptr(unsafe.Pointer(descPtr)),
		0, 0,
		uintptr(unsafe.Pointer(&sid)),
	)
	if r1 != 0 {
		r1, _, _ = procDeriveAppContainerSid.Call(uintptr(unsafe.Pointer(namePtr)), uintptr(unsafe.Pointer(&sid)))
		if r1 != 0 {
			return fmt.Errorf("sandbox: AppContainer setup failed (0x%x)", r1)
		}
	}
	r.os.profileName = name
	r.os.sid = sid

	var keys []sidAndAttributes
	if r.cfg.Internet {
		sPtr, _ := syscall.UTF16PtrFromString(internetClientSID)
		var inet *syscall.SID
		if ok, _, err := procConvertStringSidToSidW.Call(uintptr(unsafe.Pointer(sPtr)), uintptr(unsafe.Pointer(&inet))); ok == 0 {
			return fmt.Errorf("sandbox: internet permission: %w", err)
		}
		defer syscall.LocalFree(syscall.Handle(unsafe.Pointer(inet)))
		keys = append(keys, sidAndAttributes{Sid: inet, Attributes: seGroupEnabled})
	}
	for _, g := range r.folders {
		key, err := folderKey(g)
		if err != nil {
			return fmt.Errorf("sandbox: key for %s: %w", g.Path, err)
		}
		if err := fitLock(g, key); err != nil {
			return fmt.Errorf("sandbox: grant %s: %w", g.Path, err)
		}
		keys = append(keys, sidAndAttributes{Sid: key, Attributes: seGroupEnabled})
	}
	unlocked, err := r.lockOS()
	if err != nil {
		return err
	}
	for _, key := range unlocked {
		keys = append(keys, sidAndAttributes{Sid: key, Attributes: seGroupEnabled})
	}
	sc := securityCapabilities{AppContainerSid: sid, Capabilities: &keys[0], CapabilityCount: uint32(len(keys))}
	if err := procCreateContainerToken.Find(); err != nil {
		return fmt.Errorf("sandbox: this Windows is too old: %w", err)
	}
	if ok, _, err := procCreateContainerToken.Call(0, uintptr(unsafe.Pointer(&sc)), uintptr(unsafe.Pointer(&r.os.token))); ok == 0 {
		return fmt.Errorf("sandbox: CreateAppContainerToken: %w", err)
	}

	return nil
}

func (r *Room) closeOS() error {
	if r.os.token != 0 {
		_ = r.os.token.Close()
		r.os.token = 0
	}
	if r.os.sid != nil {
		procFreeSid.Call(uintptr(unsafe.Pointer(r.os.sid)))
		r.os.sid = nil
	}
	if r.os.profileName != "" {
		namePtr, _ := syscall.UTF16PtrFromString(r.os.profileName)
		procDeleteAppContainer.Call(uintptr(unsafe.Pointer(namePtr)))
		r.os.profileName = ""
	}
	return nil
}

func (r *Room) encloseOS(cmd *exec.Cmd) error {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	}
	cmd.SysProcAttr.Token = r.os.token
	return r.relock() // an editor that saves by replacing the file leaves the lock behind
}

// Shell is PowerShell: Git Bash cannot start in an AppContainer.
func (r *Room) Shell(command string) *exec.Cmd {
	if r == nil || r.cfg.Outside {
		return nil
	}
	return exec.Command("powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", roomBasics+r.drives()+"\n"+command)
}

// roomBasics loads the everyday commands straight from Windows' own folder.
// Otherwise PowerShell looks through every module on the machine for each one,
// and a new room has no saved list of them, so a full machine takes half a minute.
const roomBasics = `$env:PSModulePath = "$PSHOME\Modules"; ` +
	`foreach ($m in 'Management', 'Utility') { Import-Module "$PSHOME\Modules\Microsoft.PowerShell.$m\Microsoft.PowerShell.$m.psd1" }; `

// drives gives PowerShell the disks it cannot find by itself. It only accepts a
// disk whose top folder it may look at, and the top of C: is outside the room.
// So C: starts out pointing at a folder of the room and is then put right, and
// the work happens in a drive of its own, room:, whose top is that folder:
// PowerShell's cd looks at every folder above the one it enters, up to the top
// of the drive.
func (r *Room) drives() string {
	if len(r.folders) == 0 {
		return ""
	}
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	var b strings.Builder
	seen := map[string]bool{}
	var tops []string
	for _, g := range r.folders {
		tops = append(tops, quote(strings.TrimRight(g.Path, `\`)))
		letter, _, ok := strings.Cut(g.Path, ":")
		if letter = strings.ToUpper(letter); !ok || seen[letter] {
			continue
		}
		seen[letter] = true
		fmt.Fprintf(&b, "if (-not (Get-PSDrive %[1]s -ErrorAction Ignore)) { $d = New-PSDrive %[1]s FileSystem %[2]s -Scope Global; "+
			"$d.GetType().GetField('root', 'NonPublic,Instance').SetValue($d, '%[1]s:\\') }; ", letter, quote(g.Path))
	}
	fmt.Fprintf(&b, "$global:axonTops = @(%s); ", strings.Join(tops, ", "))
	b.WriteString(roomCd)
	return b.String()
}

// roomCd makes cd understand full paths, and pwd answer with one.
const roomCd = `function global:Set-RoomLocation([string]$Path) { ` +
	`$i = 0; foreach ($t in $axonTops) { if (($Path + '\').StartsWith($t + '\', 'OrdinalIgnoreCase')) { ` +
	`if (-not (Get-PSDrive "room$i" -ErrorAction Ignore)) { [void](New-PSDrive "room$i" FileSystem $t -Scope Global) }; ` +
	`$Path = "room${i}:\" + $Path.Substring($t.Length).TrimStart('\'); break }; $i++ }; ` +
	`Microsoft.PowerShell.Management\Set-Location $Path }; ` +
	`Set-Alias cd Set-RoomLocation -Scope Global -Option AllScope -Force; ` +
	`Set-Alias Set-Location Set-RoomLocation -Scope Global -Force; ` +
	`Remove-Item Alias:pwd -Force -ErrorAction Ignore; function global:pwd { (Get-Location).ProviderPath }; ` +
	roomRemove + roomMove + `$global:ProgressPreference = 'SilentlyContinue'; ` + // no screen to draw it on
	`Set-RoomLocation ([Environment]::CurrentDirectory); `

// roomMove stands in for Move-Item, for the same reason as roomRemove.
const roomMove = `function global:Move-Item { ` +
	`[CmdletBinding()] param([Parameter(Position=0, ValueFromPipeline, ValueFromPipelineByPropertyName)][Alias('FullName')][string[]]$Path, ` +
	`[Parameter(Position=1)][string]$Destination = '.', [Alias('PSPath')][string[]]$LiteralPath, [Alias('f')][switch]$Force) ` +
	`process { foreach ($p in @($Path) + @($LiteralPath)) { if (-not $p) { continue }; ` +
	`$found = if ($LiteralPath) { Get-Item -LiteralPath $p -Force } else { Get-Item $p -Force }; ` +
	`foreach ($i in $found) { try { ` +
	`$to = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($Destination); ` +
	`if (Test-Path -LiteralPath $to -PathType Container) { $to = [IO.Path]::Combine($to, $i.Name) }; ` +
	`if ($Force -and (Test-Path -LiteralPath $to -PathType Leaf)) { [IO.File]::Delete($to) }; ` +
	`$i.MoveTo($to) } catch { Write-Error $_ } } } } }; `

// roomRemove stands in for Remove-Item, which also looks above the room.
const roomRemove = `function global:Remove-Item { ` +
	`[CmdletBinding()] param([Parameter(Position=0, ValueFromPipeline, ValueFromPipelineByPropertyName)][Alias('FullName')][string[]]$Path, ` +
	`[Alias('PSPath')][string[]]$LiteralPath, [Alias('r','rf','fr')][switch]$Recurse, [Alias('f')][switch]$Force) ` +
	`process { foreach ($p in @($Path) + @($LiteralPath)) { if (-not $p) { continue }; ` +
	`if ($p -match '^(?!room)\w{2,}:') { Microsoft.PowerShell.Management\Remove-Item $p -Recurse:$Recurse -Force:$Force; continue }; ` +
	`$found = if ($LiteralPath) { Get-Item -LiteralPath $p -Force } else { Get-Item $p -Force }; ` +
	`foreach ($i in $found) { try { ` +
	`if ($i.PSIsContainer -and -not $Recurse -and $i.GetFileSystemInfos().Count) { throw "$($i.FullName) is not empty: use -Recurse" }; ` +
	`if ($Force) { $i.Attributes = 'Normal' }; ` +
	`if ($i.PSIsContainer -and -not ($i.Attributes -band 'ReparsePoint')) { ` +
	`if ($Force) { Get-ChildItem -LiteralPath $i.FullName -Recurse -Force -File | ForEach-Object { $_.IsReadOnly = $false } }; $i.Delete([bool]$Recurse) } ` +
	`else { $i.Delete() } } catch { Write-Error $_ } } } } }; `

func envKey(name string) string { return strings.ToUpper(name) }

var homeEnv = []string{"USERPROFILE", "HOME", "APPDATA", "LOCALAPPDATA", "TEMP", "TMP"}

var keepEnv = map[string]bool{
	"ALLUSERSPROFILE": true, "COMMONPROGRAMFILES": true,
	"COMMONPROGRAMFILES(X86)": true, "COMMONPROGRAMW6432": true,
	"COMPUTERNAME": true, "COMSPEC": true, "DRIVERDATA": true,
	"NUMBER_OF_PROCESSORS": true, "OS": true, "PATH": true, "PATHEXT": true,
	"PROCESSOR_ARCHITECTURE": true, "PROCESSOR_IDENTIFIER": true,
	"PROCESSOR_LEVEL": true, "PROCESSOR_REVISION": true,
	"PROGRAMDATA": true, "PROGRAMFILES": true, "PROGRAMFILES(X86)": true,
	"PROGRAMW6432": true, "PUBLIC": true, "SYSTEMDRIVE": true,
	"SYSTEMROOT": true, "USERDOMAIN": true, "USERNAME": true, "WINDIR": true,
}

// folderKey is the key to one folder, the same one every time: a capability,
// which opens nothing by itself and which only a room's token carries. Reading
// and writing have a key each.
func folderKey(g FolderGrant) (*syscall.SID, error) {
	name := "axon.folder.read."
	if g.Write {
		name = "axon.folder.write."
	}
	return capability(name + strings.ToLower(g.Path))
}

// capability is the same identity every time for the same name.
func capability(name string) (*syscall.SID, error) {
	n, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	var groups, sids **syscall.SID
	var ng, ns uint32
	if ok, _, err := procDeriveCapability.Call(uintptr(unsafe.Pointer(n)), uintptr(unsafe.Pointer(&groups)), uintptr(unsafe.Pointer(&ng)),
		uintptr(unsafe.Pointer(&sids)), uintptr(unsafe.Pointer(&ns))); ok == 0 {
		return nil, err
	}
	defer syscall.LocalFree(syscall.Handle(unsafe.Pointer(groups)))
	defer syscall.LocalFree(syscall.Handle(unsafe.Pointer(sids)))
	for _, s := range unsafe.Slice(groups, ng) {
		_, _ = syscall.LocalFree(syscall.Handle(unsafe.Pointer(s)))
	}
	s := unsafe.Slice(sids, ns)[0]
	defer syscall.LocalFree(syscall.Handle(unsafe.Pointer(s)))
	return s.Copy()
}

// fitLock lets g's key open g's folder. Windows writes that on every file
// inside, which takes most of a minute for a folder of 75,000, so the lock
// stays on and the next room finds it there. A note beside the cache says when
// the writing was cut short, and the next room then does it again.
func fitLock(g FolderGrant, key *syscall.SID) error {
	cache, err := os.UserCacheDir()
	if err != nil {
		return err
	}
	id, err := key.String()
	if err != nil {
		return err
	}
	unfinished := filepath.Join(cache, "axon", "locks", id)
	_, cut := os.Stat(unfinished)
	if cut != nil && hasLock(g.Path, id) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(unfinished), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(unfinished, []byte(g.Path), 0o600); err != nil {
		return err
	}
	perm := uint32(fileGenericRead)
	if g.Write {
		perm = fileAllAccess
	}
	if err := grant(g.Path, key, perm); err != nil {
		return err
	}
	if err := os.Remove(unfinished); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err // not there: another room finished the same folder
	}
	return nil
}

func readDACL(path string) (dacl uintptr, free func(), err error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, nil, err
	}
	var sd uintptr
	if r1, _, _ := procGetNamedSecurityInfoW.Call(uintptr(unsafe.Pointer(p)), seFileObject, daclSecurityInformation,
		0, 0, uintptr(unsafe.Pointer(&dacl)), 0, uintptr(unsafe.Pointer(&sd))); r1 != 0 {
		return 0, nil, fmt.Errorf("GetNamedSecurityInfoW: %d", r1)
	}
	return dacl, func() { _, _ = syscall.LocalFree(syscall.Handle(sd)) }, nil
}

func hasLock(path, key string) bool {
	dacl, free, err := readDACL(path)
	if err != nil {
		return false
	}
	defer free()
	for i := uintptr(0); ; i++ {
		var ace *struct {
			Type, Flags byte
			Size        uint16
			Mask        uint32
			Sid         syscall.SID
		}
		if ok, _, _ := procGetAce.Call(dacl, i, uintptr(unsafe.Pointer(&ace))); ok == 0 {
			return false
		}
		if ace.Type != 0 { // not a plain "allowed" line, so laid out differently
			continue
		}
		if s, err := ace.Sid.String(); err == nil && s == key {
			return true
		}
	}
}

func grant(path string, sid *syscall.SID, perm uint32) error {
	oldDACL, free, err := readDACL(path)
	if err != nil {
		return err
	}
	defer free()
	p, _ := syscall.UTF16PtrFromString(path)

	ea := explicitAccessW{
		AccessPermissions: perm,
		AccessMode:        grantAccess,
		Inheritance:       subContainersAndObjectsInherit,
		Trustee: trusteeW{
			TrusteeForm: trusteeIsSID,
			TrusteeType: trusteeIsUnknown,
			Name:        uintptr(unsafe.Pointer(sid)),
		},
	}
	var newDACL uintptr
	r1, _, _ := procSetEntriesInAclW.Call(1, uintptr(unsafe.Pointer(&ea)), oldDACL, uintptr(unsafe.Pointer(&newDACL)))
	if r1 != 0 {
		return fmt.Errorf("SetEntriesInAclW: %d", r1)
	}
	defer syscall.LocalFree(syscall.Handle(newDACL))

	r1, _, _ = procSetNamedSecurityInfoW.Call(
		uintptr(unsafe.Pointer(p)),
		seFileObject,
		daclSecurityInformation,
		0, 0, newDACL, 0,
	)
	if r1 != 0 {
		return fmt.Errorf("SetNamedSecurityInfoW: %d", r1)
	}
	return nil
}
