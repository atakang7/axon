//go:build windows

package sandbox

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"syscall"
	"time"
	"unsafe"

	axon "github.com/atakang7/axon/v2/runtime"
)

var (
	userenv                    = syscall.NewLazyDLL("userenv.dll")
	procCreateAppContainer     = userenv.NewProc("CreateAppContainerProfile")
	procDeriveAppContainerSid  = userenv.NewProc("DeriveAppContainerSidFromAppContainerName")
	procDeleteAppContainer     = userenv.NewProc("DeleteAppContainerProfile")
	kernel32                   = syscall.NewLazyDLL("kernel32.dll")
	procInitProcThreadAttrList = kernel32.NewProc("InitializeProcThreadAttributeList")
	procUpdateProcThreadAttr   = kernel32.NewProc("UpdateProcThreadAttribute")
	procDeleteProcThreadAttr   = kernel32.NewProc("DeleteProcThreadAttributeList")
	procCreateProcessW         = kernel32.NewProc("CreateProcessW")
	advapi32                   = syscall.NewLazyDLL("advapi32.dll")
	procSetEntriesInAclW       = advapi32.NewProc("SetEntriesInAclW")
	procGetNamedSecurityInfoW  = advapi32.NewProc("GetNamedSecurityInfoW")
	procSetNamedSecurityInfoW  = advapi32.NewProc("SetNamedSecurityInfoW")
	procConvertStringSidToSidW = advapi32.NewProc("ConvertStringSidToSidW")
	procFreeSid                = advapi32.NewProc("FreeSid")
)

const (
	procThreadAttrSecurityCapabilities = 0x00020009
	extendedStartupInfoPresent         = 0x00080000
	createUnicodeEnvironment           = 0x00000400
	createNoWindow                     = 0x08000000
	seFileObject                       = 1
	daclSecurityInformation            = 0x00000004
	grantAccess                        = 1
	subContainersAndObjectsInherit     = 0x3
	trusteeIsSID                       = 0
	trusteeIsUnknown                   = 0
	fileAllAccess                      = 0x001F01FF
	fileGenericRead                    = 0x001200A9
	seGroupEnabled                     = 0x00000004
	internetClientSID                  = "S-1-15-3-1"
)

type sidAndAttributes struct {
	Sid        *syscall.SID
	Attributes uint32
}

type securityCapabilities struct {
	AppContainerSid *syscall.SID
	Capabilities    uintptr
	CapabilityCount uint32
	Reserved        uint32
}

type startupInfoEx struct {
	StartupInfo   syscall.StartupInfo
	AttributeList uintptr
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

type osRoom struct {
	profileName string
	sid         *syscall.SID
	inetSid     *syscall.SID
}

func (r *Room) openOS() error {
	if r.cfg.Outside {
		return nil
	}
	name := fmt.Sprintf("axon.room.%s.%d", sanitizeProfileName(r.cfg.Name), time.Now().UnixNano())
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

	if r.cfg.Internet {
		sPtr, _ := syscall.UTF16PtrFromString(internetClientSID)
		var inetSid *syscall.SID
		ok, _, err := procConvertStringSidToSidW.Call(uintptr(unsafe.Pointer(sPtr)), uintptr(unsafe.Pointer(&inetSid)))
		if ok == 0 {
			_ = r.closeOS()
			return fmt.Errorf("sandbox: internetClient SID: %w", err)
		}
		r.os.inetSid = inetSid
	}

	for _, g := range r.folders {
		perm := uint32(fileGenericRead)
		if g.Write {
			perm = fileAllAccess
		}
		if err := grantDirACL(g.Path, sid, perm); err != nil {
			_ = r.closeOS()
			return fmt.Errorf("sandbox: grant %s: %w", g.Path, err)
		}
	}
	return nil
}

func (r *Room) closeOS() error {
	if r.os.inetSid != nil {
		syscall.LocalFree(syscall.Handle(unsafe.Pointer(r.os.inetSid)))
		r.os.inetSid = nil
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

func (r *Room) Run(ctx context.Context, req axon.RunRequest) (axon.RunResult, error) {
	if err := r.AllowPath(req.Dir, false); err != nil {
		return axon.RunResult{}, err
	}
	if !r.cfg.Outside && r.os.sid == nil {
		return axon.RunResult{}, fmt.Errorf("sandbox: AppContainer room is not open")
	}

	var size uintptr
	procInitProcThreadAttrList.Call(0, 1, 0, uintptr(unsafe.Pointer(&size)))
	buf := make([]byte, size)
	attrList := uintptr(unsafe.Pointer(&buf[0]))
	if r1, _, err := procInitProcThreadAttrList.Call(attrList, 1, 0, uintptr(unsafe.Pointer(&size))); r1 == 0 {
		return axon.RunResult{}, fmt.Errorf("sandbox: InitProcThreadAttrList: %w", err)
	}
	defer procDeleteProcThreadAttr.Call(attrList)

	var caps []sidAndAttributes
	if r.os.inetSid != nil {
		caps = append(caps, sidAndAttributes{Sid: r.os.inetSid, Attributes: seGroupEnabled})
	}
	sc := securityCapabilities{AppContainerSid: r.os.sid}
	if len(caps) > 0 {
		sc.Capabilities = uintptr(unsafe.Pointer(&caps[0]))
		sc.CapabilityCount = uint32(len(caps))
	}

	if !r.cfg.Outside {
		if r1, _, err := procUpdateProcThreadAttr.Call(
			attrList, 0,
			procThreadAttrSecurityCapabilities,
			uintptr(unsafe.Pointer(&sc)),
			unsafe.Sizeof(sc),
			0, 0,
		); r1 == 0 {
			return axon.RunResult{}, fmt.Errorf("sandbox: UpdateProcThreadAttr: %w", err)
		}
	}

	var rPipe, wPipe syscall.Handle
	sa := syscall.SecurityAttributes{Length: uint32(unsafe.Sizeof(syscall.SecurityAttributes{})), InheritHandle: 1}
	if err := syscall.CreatePipe(&rPipe, &wPipe, &sa, 0); err != nil {
		return axon.RunResult{}, fmt.Errorf("sandbox: pipe: %w", err)
	}

	var si startupInfoEx
	si.StartupInfo.Cb = uint32(unsafe.Sizeof(si))
	si.StartupInfo.Flags = syscall.STARTF_USESTDHANDLES
	si.StartupInfo.StdOutput = wPipe
	si.StartupInfo.StdErr = wPipe
	si.AttributeList = attrList

	cmdLine := `cmd.exe /c ` + req.Command
	cmdPtr, _ := syscall.UTF16PtrFromString(cmdLine)
	cwdPtr, _ := syscall.UTF16PtrFromString(req.Dir)
	envBlock := cleanWindowsEnvBlock()
	flags := uint32(createNoWindow | createUnicodeEnvironment)
	if !r.cfg.Outside {
		flags |= extendedStartupInfoPresent
	}

	var pi syscall.ProcessInformation
	r1, _, err := procCreateProcessW.Call(
		0,
		uintptr(unsafe.Pointer(cmdPtr)),
		0, 0, 1,
		uintptr(flags),
		uintptr(unsafe.Pointer(&envBlock[0])),
		uintptr(unsafe.Pointer(cwdPtr)),
		uintptr(unsafe.Pointer(&si)),
		uintptr(unsafe.Pointer(&pi)),
	)
	syscall.CloseHandle(wPipe)
	if r1 == 0 {
		syscall.CloseHandle(rPipe)
		return axon.RunResult{}, fmt.Errorf("sandbox: start command: %w", err)
	}
	defer syscall.CloseHandle(pi.Process)
	defer syscall.CloseHandle(pi.Thread)

	runCtx := ctx
	var cancel context.CancelFunc
	if req.Timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, req.Timeout)
		defer cancel()
	}
	stop := context.AfterFunc(runCtx, func() {
		_ = syscall.TerminateProcess(pi.Process, 1)
	})
	defer stop()

	var out bytes.Buffer
	f := os.NewFile(uintptr(rPipe), "sandbox-pipe")
	_, _ = out.ReadFrom(f)
	_ = f.Close()

	syscall.WaitForSingleObject(pi.Process, syscall.INFINITE)
	var code uint32
	_ = syscall.GetExitCodeProcess(pi.Process, &code)
	if runCtx.Err() != nil {
		return axon.RunResult{Output: out.String(), ExitCode: int(code)}, runCtx.Err()
	}
	return axon.RunResult{Output: out.String(), ExitCode: int(code)}, nil
}

func grantDirACL(path string, sid *syscall.SID, perm uint32) error {
	p, _ := syscall.UTF16PtrFromString(path)
	var oldDACL, sd uintptr
	r1, _, _ := procGetNamedSecurityInfoW.Call(
		uintptr(unsafe.Pointer(p)),
		seFileObject,
		daclSecurityInformation,
		0, 0,
		uintptr(unsafe.Pointer(&oldDACL)),
		0,
		uintptr(unsafe.Pointer(&sd)),
	)
	if r1 != 0 {
		return fmt.Errorf("GetNamedSecurityInfoW: %d", r1)
	}
	defer syscall.LocalFree(syscall.Handle(sd))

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
	r1, _, _ = procSetEntriesInAclW.Call(1, uintptr(unsafe.Pointer(&ea)), oldDACL, uintptr(unsafe.Pointer(&newDACL)))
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

// cleanWindowsEnvBlock builds a sorted UTF-16 double-NUL-terminated environment
// block containing only safe OS variables, stripping all API keys and tokens.
func cleanWindowsEnvBlock() []uint16 {
	keep := map[string]bool{
		"ALLUSERSPROFILE": true, "APPDATA": true, "COMMONPROGRAMFILES": true,
		"COMMONPROGRAMFILES(X86)": true, "COMMONPROGRAMW6432": true,
		"COMPUTERNAME": true, "COMSPEC": true, "DRIVERDATA": true,
		"HOMEDRIVE": true, "HOMEPATH": true, "LOCALAPPDATA": true,
		"NUMBER_OF_PROCESSORS": true, "OS": true, "PATH": true, "PATHEXT": true,
		"PROCESSOR_ARCHITECTURE": true, "PROCESSOR_IDENTIFIER": true,
		"PROCESSOR_LEVEL": true, "PROCESSOR_REVISION": true,
		"PROGRAMDATA": true, "PROGRAMFILES": true, "PROGRAMFILES(X86)": true,
		"PROGRAMW6432": true, "PUBLIC": true, "SYSTEMDRIVE": true,
		"SYSTEMROOT": true, "TEMP": true, "TMP": true,
		"USERDOMAIN": true, "USERNAME": true, "USERPROFILE": true, "WINDIR": true,
	}
	var pairs []string
	for _, kv := range os.Environ() {
		k, _, ok := strings.Cut(kv, "=")
		if !ok || !keep[strings.ToUpper(k)] {
			continue
		}
		pairs = append(pairs, kv)
	}
	sort.Slice(pairs, func(i, j int) bool {
		ki, _, _ := strings.Cut(pairs[i], "=")
		kj, _, _ := strings.Cut(pairs[j], "=")
		return strings.ToUpper(ki) < strings.ToUpper(kj)
	})
	var out []uint16
	for _, kv := range pairs {
		u, err := syscall.UTF16FromString(kv)
		if err != nil {
			continue
		}
		out = append(out, u...)
	}
	if len(out) == 0 {
		out = append(out, 0)
	}
	out = append(out, 0)
	return out
}

func sanitizeProfileName(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "agent"
	}
	return b.String()
}
