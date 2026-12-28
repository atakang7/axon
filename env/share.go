package env

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// The shared folder lives on one machine, the home of the projects. That
// machine offers it with Samba, the network folder server Linux already has,
// and every other machine opens it with its own built-in client.

const (
	shareName = "axon"
	// shareUser is a Samba account of its own, so nobody's existing password
	// changes. Files still belong to the folder's owner.
	shareUser = "axon-share"
	// markFile lets a machine prove that the folder it sees is the shared one,
	// and not an empty directory where it should have been.
	markFile = ".axon-share"

	sambaMain = "/etc/samba/smb.conf"
	sambaOurs = "/etc/samba/axon.conf"
)

// Share is what a machine needs to open the shared folder.
type Share struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	User     string `json:"user"`
	Password string `json:"password"`
	Folder   string `json:"folder,omitempty"` // only on the machine that has it
}

// runner runs one program of the operating system. Tests replace it.
type runner func(ctx context.Context, stdin, name string, args ...string) (string, error)

func run(ctx context.Context, stdin, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = strings.NewReader(stdin)
	// A server it starts may keep the output open; do not wait for that.
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.CombinedOutput()
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		return string(out), fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// asRoot runs programs with administrator rights. sudo asks for the password
// on the terminal when there is one to ask on; a daemon has none.
func asRoot(r runner, canAsk bool) runner {
	if os.Geteuid() == 0 {
		return r
	}
	return func(ctx context.Context, stdin, name string, args ...string) (string, error) {
		sudo := []string{"-n", name}
		if canAsk {
			sudo = []string{name}
		}
		return r(ctx, stdin, "sudo", append(sudo, args...)...)
	}
}

func sharePath(dir string) string { return filepath.Join(dir, "share.json") }

// loadShare returns the share this machine offers, or nil when it offers none.
func loadShare(dir string) (*Share, error) {
	b, err := os.ReadFile(sharePath(dir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var s Share
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("%s: %w", sharePath(dir), err)
	}
	return &s, nil
}

func saveShare(dir string, s Share) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "share-*") // created readable by its owner only
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(b)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), sharePath(dir))
}

// Offer makes folder the shared folder, on the machine that keeps it. It is
// run once by a person, because it needs administrator rights, and running it
// again repairs or moves the share. dir is where axon keeps its settings.
func Offer(ctx context.Context, dir, folder string) error {
	return offer(ctx, dir, folder, asRoot(run, true))
}

func offer(ctx context.Context, dir, folder string, root runner) error {
	if runtime.GOOS != "linux" {
		return fmt.Errorf("the shared folder can be offered from Linux only for now, not %s; other machines can still open it", runtime.GOOS)
	}
	folder, err := filepath.Abs(folder)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return err
	}
	if folder, err = filepath.EvalSymlinks(folder); err != nil {
		return err
	}
	if folder == "/" || strings.ContainsAny(folder, "\n\r%;#\"") {
		return fmt.Errorf("cannot share %q", folder)
	}
	owner, err := user.Current()
	if err != nil {
		return err
	}
	old, err := loadShare(dir)
	if err != nil {
		return err
	}
	s := Share{ID: randomHex(8), Name: shareName, User: shareUser, Password: randomHex(24)}
	if old != nil {
		s = *old
	}
	s.Folder = folder

	if _, err := exec.LookPath("smbd"); err != nil && !fileExists("/usr/sbin/smbd") {
		if _, err := exec.LookPath("apt-get"); err != nil {
			return errors.New("Samba is not installed; install it with this system's package manager and run this again")
		}
		if _, err := root(ctx, "", "apt-get", "install", "-y", "--no-install-recommends", "samba"); err != nil {
			return err
		}
	}
	if _, err := user.Lookup(shareUser); err != nil {
		if _, err := root(ctx, "", "useradd", "--system", "--no-create-home", "--shell", "/usr/sbin/nologin", shareUser); err != nil {
			return err
		}
	}
	if _, err := root(ctx, s.Password+"\n"+s.Password+"\n", "smbpasswd", "-s", "-a", shareUser); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(folder, markFile), []byte(s.ID+"\n"), 0o644); err != nil {
		return err
	}
	if err := writeSamba(ctx, root, sambaSection(folder, owner.Username)); err != nil {
		return err
	}
	return saveShare(dir, s)
}

// sambaSection is the share's part of Samba's configuration.
//
// No caching is granted to clients: a file changed on one machine, also by a
// program on this one that Samba knows nothing of, is seen by a command that
// starts on another right after. Only this machine and tailnet addresses may
// connect, and they need the password only the owner's devices get.
func sambaSection(folder, owner string) string {
	return fmt.Sprintf(`# Written by "axon env share". Running it again replaces this file.
[%s]
   comment = Axon projects
   path = %s
   valid users = %s
   force user = %s
   read only = no
   browseable = no
   guest ok = no
   hosts allow = 127.0.0.1 ::1 100.64.0.0/10 fd7a:115c:a1e0::/48
   create mask = 0644
   directory mask = 0755
   oplocks = no
   level2 oplocks = no
   csc policy = disable
`, shareName, folder, shareUser, owner)
}

// writeSamba adds the section as a file of its own, included once from
// Samba's main file, and undoes both when Samba does not accept the result.
func writeSamba(ctx context.Context, root runner, section string) error {
	main, err := os.ReadFile(sambaMain)
	if err != nil {
		return err
	}
	before, readErr := os.ReadFile(sambaOurs)
	if _, err := root(ctx, section, "tee", sambaOurs); err != nil {
		return err
	}
	include := "include = " + sambaOurs
	added := !strings.Contains(string(main), include)
	if added {
		if _, err := root(ctx, "\n# Added by \"axon env share\".\n"+include+"\n", "tee", "-a", sambaMain); err != nil {
			return err
		}
	}
	if _, err := root(ctx, "", "testparm", "-s", sambaMain); err != nil {
		if added {
			root(ctx, string(main), "tee", sambaMain)
		}
		if readErr == nil {
			root(ctx, string(before), "tee", sambaOurs)
		} else {
			root(ctx, "", "rm", "-f", sambaOurs)
		}
		return fmt.Errorf("Samba does not accept the share, nothing was changed: %w", err)
	}
	if fileExists("/run/systemd/system") {
		if _, err := root(ctx, "", "systemctl", "enable", "--now", "smbd"); err != nil {
			return err
		}
	} else if _, err := root(ctx, "", "smbcontrol", "smbd", "ping"); err != nil {
		if _, err := root(ctx, "", "smbd", "-D"); err != nil {
			return err
		}
		return nil
	}
	_, err = root(ctx, "", "smbcontrol", "smbd", "reload-config")
	return err
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b) // never fails
	return hex.EncodeToString(b)
}
