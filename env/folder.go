package env

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// marked reports whether dir is the shared folder id. A network folder whose
// server went away can hang, so it is given a limited time.
func marked(dir, id string) bool {
	got := make(chan bool, 1)
	go func() {
		b, err := os.ReadFile(filepath.Join(dir, markFile))
		got <- err == nil && strings.TrimSpace(string(b)) == id
	}()
	select {
	case ok := <-got:
		return ok
	case <-time.After(5 * time.Second):
		return false
	}
}

// connector opens the shared folder of another machine with what the
// operating system has built in.
type connector struct {
	os   string
	dir  string // axon's settings
	home string
	run  runner // as the user
	root runner // as administrator
}

func newConnector(dir string, canAsk bool) (connector, error) {
	home, err := os.UserHomeDir()
	return connector{os: runtime.GOOS, dir: dir, home: home, run: run, root: asRoot(run, canAsk)}, err
}

// connect returns where the share of the machine at addr is on this machine,
// opening it when it is not open yet.
func (c connector) connect(ctx context.Context, addr string, s Share) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if c.os == "windows" {
		return c.connectWindows(ctx, addr, s)
	}
	at := filepath.Join(c.home, "axon-share")
	if marked(at, s.ID) {
		return at, nil
	}
	// A mount whose server went away is still there; it has to go first.
	if out, err := c.run(ctx, "", "mount"); err == nil && strings.Contains(out, " on "+at+" ") {
		if c.os == "darwin" {
			c.run(ctx, "", "umount", "-f", at)
		} else {
			c.root(ctx, "", "umount", "-l", at)
		}
	}
	if err := os.MkdirAll(at, 0o755); err != nil {
		return "", err
	}
	if left, err := os.ReadDir(at); err != nil {
		return "", err
	} else if len(left) > 0 {
		return "", fmt.Errorf("%s has files of its own; move them so the shared folder can be there", at)
	}
	var err error
	if c.os == "darwin" {
		src := (&url.URL{User: url.UserPassword(s.User, s.Password), Host: hostOf(addr), Path: "/" + s.Name}).String()
		_, err = c.run(ctx, "", "mount_smbfs", "-o", "nobrowse", src, at)
	} else {
		err = c.mountLinux(ctx, addr, at, s)
	}
	if err != nil {
		return "", err
	}
	if !marked(at, s.ID) {
		return "", fmt.Errorf("%s was opened but is not the shared folder", at)
	}
	return at, nil
}

func (c connector) mountLinux(ctx context.Context, addr, at string, s Share) error {
	// The password goes in a file: arguments are visible to everyone here.
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(c.dir, "mount-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = fmt.Fprintf(f, "username=%s\npassword=%s\n", s.User, s.Password)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	// actimeo=0 asks the server about a file each time instead of trusting
	// what was true a second ago.
	opts := fmt.Sprintf("credentials=%s,uid=%d,gid=%d,file_mode=0755,dir_mode=0755,vers=3.1.1,cache=strict,actimeo=0,soft,nosuid,nodev",
		f.Name(), os.Getuid(), os.Getgid())
	_, err = c.root(ctx, "", "mount", "-t", "cifs", "//"+addr+"/"+s.Name, at, "-o", opts)
	return err
}

// connectWindows gives the share a drive letter: many programs, cmd among
// them, cannot work in a \\machine\folder path.
func (c connector) connectWindows(ctx context.Context, addr string, s Share) (string, error) {
	free := ""
	for l := 'Z'; l >= 'H'; l-- {
		drive := string(l) + `:\`
		if marked(drive, s.ID) {
			return drive, nil
		}
		if _, err := os.Stat(drive); free == "" && errors.Is(err, os.ErrNotExist) {
			free = string(l) + ":"
		}
	}
	if free == "" {
		return "", errors.New("no free drive letter for the shared folder")
	}
	// A letter that was lost with its server is still taken in Windows' list.
	c.run(ctx, "", "net", "use", free, "/delete", "/y")
	if _, err := c.run(ctx, "", "net", "use", free, `\\`+windowsHost(addr)+`\`+s.Name, s.Password, "/user:"+s.User, "/persistent:no"); err != nil {
		return "", errors.New(strings.ReplaceAll(err.Error(), s.Password, "***"))
	}
	if !marked(free+`\`, s.ID) {
		return "", fmt.Errorf("%s was opened but is not the shared folder", free)
	}
	return free + `\`, nil
}

func hostOf(addr string) string {
	if strings.Contains(addr, ":") {
		return "[" + addr + "]"
	}
	return addr
}

// windowsHost writes an IPv6 address the way a Windows path can hold it.
func windowsHost(addr string) string {
	if strings.Contains(addr, ":") {
		return strings.ReplaceAll(addr, ":", "-") + ".ipv6-literal.net"
	}
	return addr
}

// projectIn is the folder of a project by name. A name is one folder of the
// shared folder, never a path out of it.
func projectIn(shared, name string) (string, error) {
	if name == "" || strings.HasPrefix(name, ".") || strings.ContainsAny(name, `/\:`) {
		return "", fmt.Errorf("%q is not a project name", name)
	}
	p := filepath.Join(shared, name)
	if st, err := os.Stat(p); err != nil || !st.IsDir() {
		return "", fmt.Errorf("no project %q in the shared folder %s", name, shared)
	}
	return p, nil
}

// folderIn is a folder anywhere in the shared folder, never out of it.
func folderIn(shared, rel string) (string, error) {
	local := filepath.FromSlash(rel)
	if !filepath.IsLocal(local) || strings.Contains(rel, `\`) {
		return "", fmt.Errorf("%q is not in the shared folder", rel)
	}
	p := filepath.Join(shared, local)
	if st, err := os.Stat(p); err != nil || !st.IsDir() {
		return "", fmt.Errorf("no folder %q in the shared folder %s", rel, shared)
	}
	return p, nil
}
