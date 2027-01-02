// Package sandbox puts an agent's tools inside an OS-enforced room while the
// runtime loop and model key stay outside. It implements axon.CommandRunner.
package sandbox

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/atakang7/axon/v2/acp/walls"
)

// Why the room refuses a path.
var (
	ErrOutsideRoom = walls.ErrOutside
	ErrReadOnly    = walls.ErrReadOnly
	ErrLocked      = walls.ErrLocked
)

// FolderGrant is one directory mounted into the room.
type FolderGrant = walls.Folder

// Config configures one sandbox room.
type Config struct {
	Name     string
	Folders  []FolderGrant
	Internet bool
	Outside  bool  // the whole PC: no walls at all
	Copy     *Copy // brought home when the room closes
	// Locked files and folders can be read but not changed, moved or deleted
	// from inside, also where the folder around them is writable. A file that
	// does not exist yet is refused to the file tools.
	Locked []string
}

// Room is an isolated execution room implementing axon.CommandRunner.
type Room struct {
	cfg     Config
	folders []FolderGrant
	locked  []string
	scratch string
	os      osRoom
}

// Open prepares the OS sandbox room and grants access only to cfg.Folders.
// If the OS sandbox cannot be prepared, Open returns an error and never falls
// back to unsandboxed execution.
func Open(cfg Config) (*Room, error) {
	if cfg.Name == "" {
		cfg.Name = "axon-room"
	}
	r := &Room{cfg: cfg}
	if cfg.Outside {
		return r, nil
	}
	for _, g := range cfg.Folders {
		if strings.TrimSpace(g.Path) == "" {
			continue
		}
		abs, err := realDir(g.Path)
		if err != nil {
			return nil, fmt.Errorf("sandbox: folder %q: %w", g.Path, err)
		}
		r.folders = append(r.folders, FolderGrant{Path: abs, Write: g.Write})
	}
	// The outer folder first: what is said about the inner one counts.
	sort.SliceStable(r.folders, func(i, j int) bool { return len(r.folders[i].Path) < len(r.folders[j].Path) })
	for _, g := range r.folders {
		if !g.Write {
			r.lock(g.Path)
		}
	}
	for _, p := range cfg.Locked {
		r.lock(p)
	}
	tmp, err := os.MkdirTemp("", "axon-room-")
	if err != nil {
		return nil, fmt.Errorf("sandbox: %w", err)
	}
	if r.scratch, err = realDir(tmp); err != nil {
		return nil, fmt.Errorf("sandbox: %w", err)
	}
	r.folders = append(r.folders, FolderGrant{Path: r.scratch, Write: true})
	err = r.openOS()
	if err == nil && cfg.Copy != nil {
		err = r.gitWorks()
	}
	if err != nil {
		_ = r.closeOS()
		_ = os.RemoveAll(r.scratch)
		return nil, err
	}
	return r, nil
}

// lock keeps path if it lies in a folder the room can write to.
func (r *Room) lock(path string) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return
	}
	abs = walls.Real(abs)
	for _, l := range r.locked {
		if l == abs {
			return
		}
	}
	for _, g := range r.folders {
		if g.Write && abs != g.Path && walls.Within(abs, g.Path) {
			r.locked = append(r.locked, abs)
			return
		}
	}
}

// above lists the folders between a locked path and the top of its writable
// folder. Moving one of them away would move the lock with it.
func (r *Room) above(locked string) []string {
	top := locked
	for _, g := range r.folders {
		if g.Write && walls.Within(locked, g.Path) && len(g.Path) < len(top) {
			top = g.Path
		}
	}
	var dirs []string
	for d := filepath.Dir(locked); walls.Within(d, top); d = filepath.Dir(d) {
		dirs = append([]string{d}, dirs...)
		if d == top {
			break
		}
	}
	return dirs
}

// ErrNoGit is returned when this system does not let Git run inside the room,
// as older versions of Windows do not.
var ErrNoGit = errors.New("sandbox: git cannot run in a room on this system")

// gitWorks asks before any work is done: without Git in the room, a copy could
// not be brought home.
func (r *Room) gitWorks() error {
	if _, err := git(r.scratch, r.Enclose, "version"); err != nil {
		return fmt.Errorf("%w, so turn sandbox.copy off: %w", ErrNoGit, err)
	}
	return nil
}

func realDir(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

// Close brings the agent's copy home, then takes the room down.
func (r *Room) Close() error {
	if r == nil || r.cfg.Outside {
		return nil
	}
	var err error
	if r.cfg.Copy != nil {
		err = r.cfg.Copy.finish(r.Enclose)
	}
	err = errors.Join(err, r.closeOS())
	if r.scratch != "" {
		_ = os.RemoveAll(r.scratch)
		r.scratch = ""
	}
	return err
}

// Enclose makes cmd start inside the room, with an environment that holds
// nothing of yours.
func (r *Room) Enclose(cmd *exec.Cmd) error {
	if r == nil || r.cfg.Outside {
		return nil
	}
	if r.scratch == "" {
		return errors.New("sandbox: the room is closed")
	}
	if cmd.Dir == "" {
		cmd.Dir = r.scratch
	}
	if err := r.AllowPath(cmd.Dir, false); err != nil {
		return err
	}
	// The room knows its folders by their real names. Windows cannot look up a
	// short one (RUNNER~1) from inside.
	cmd.Dir = walls.Real(cmd.Dir)
	cmd.Env = r.cleanEnv(cmd.Env)
	return r.encloseOS(cmd)
}

// Scratch is the room's own folder for temporary files and the home folder of
// the programs in it.
func (r *Room) Scratch() string {
	if r == nil {
		return ""
	}
	return r.scratch
}

// cleanEnv drops what a program would inherit from you, except the harmless
// names, and keeps what the tool itself set for it.
func (r *Room) cleanEnv(env []string) []string {
	inherited := map[string]int{}
	for _, kv := range os.Environ() {
		inherited[kv]++
	}
	if env == nil {
		env = os.Environ()
	}
	var out []string
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if inherited[kv] > 0 {
			inherited[kv]--
			if !keepEnv[envKey(name)] {
				continue
			}
		}
		out = append(out, kv)
	}
	for _, name := range homeEnv {
		out = append(out, name+"="+r.scratch)
	}
	return out
}

// AllowPath checks whether path is inside one of the room's allowed folders
// (with write permission if write is true). File tools call this so they see
// the exact same room as the shell.
func (r *Room) AllowPath(path string, write bool) error { return r.Walls().Allow(path, write) }

// Walls are the room's walls, for a program that keeps to them outside it. They
// are nil when the room has none.
func (r *Room) Walls() *walls.Walls {
	if r == nil || r.cfg.Outside {
		return nil
	}
	return &walls.Walls{Folders: r.folders, Locked: r.locked}
}
