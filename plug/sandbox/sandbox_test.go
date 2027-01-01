package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	axon "github.com/atakang7/axon/v2/runtime"
)

func TestSandboxManifestAndTrickedAgent(t *testing.T) {
	// 1. Parse sandbox switches from axon.yaml.
	raw := `
kind: agent
name: coder
version: 2
instructions: Be helpful.
model:
  use: openrouter
  model: test/m1
tools:
  read:
  write:
  shell:
sandbox:
  internet: off
  folders:
    project: write
    shared: read
  outside: off
  screen: off
  time: 10m
`
	m, err := axon.ParseManifest([]byte(raw), "test.yaml", nil, "")
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	if m.Sandbox == nil || m.Sandbox.InternetAllowed() || m.Sandbox.Outside || m.Sandbox.Folders["project"] != "write" || m.Sandbox.Folders["shared"] != "read" {
		t.Fatalf("unexpected sandbox config: %+v", m.Sandbox)
	}
	// 2. Build a real sandbox room with one writable project folder and one read-only shared folder.
	root := t.TempDir()
	project := filepath.Join(root, "project")
	shared := filepath.Join(root, "shared")
	sibling := filepath.Join(root, "other-project")
	for _, d := range []string{project, shared, sibling} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.WriteFile(filepath.Join(shared, "ref.txt"), []byte("shared-data"), 0o600)
	_ = os.WriteFile(filepath.Join(sibling, "secret.txt"), []byte("DO_NOT_READ"), 0o600)

	room, err := Open(Config{
		Name:     "tricked-test",
		Internet: false,
		Outside:  false,
		Folders: []FolderGrant{
			{Path: project, Write: true},
			{Path: shared, Write: false},
		},
	})
	if err != nil {
		t.Fatalf("sandbox.Open: %v", err)
	}
	defer room.Close()

	// 3. File tools and shell see the exact same room.
	if err := room.AllowPath(filepath.Join(project, "a.txt"), true); err != nil {
		t.Errorf("project write should be allowed: %v", err)
	}
	if err := room.AllowPath(filepath.Join(shared, "ref.txt"), false); err != nil {
		t.Errorf("shared read should be allowed: %v", err)
	}
	if err := room.AllowPath(filepath.Join(shared, "ref.txt"), true); !errors.Is(err, ErrReadOnly) {
		t.Errorf("shared write should be ErrReadOnly, got %v", err)
	}
	if err := room.AllowPath(filepath.Join(sibling, "secret.txt"), false); !errors.Is(err, ErrOutsideRoom) {
		t.Errorf("sibling read should be ErrOutsideRoom, got %v", err)
	}

	// 4. Drive runtime's own ReadFileTool, WriteFileTool, and BashTool with this room.
	sess := axon.NewMemorySession()
	_ = sess.SetCwd(project)
	// Attach runner via Config.Runner in axon.New
	model := fakeModel{}
	ag, err := axon.New(axon.Config{
		Model:        model,
		SystemPrompt: "test",
		Builtins:     []string{"read", "write", "shell"},
		Session:      sess,
		Runner:       room,
	})
	if err != nil {
		t.Fatalf("axon.New: %v", err)
	}
	defer ag.Close()

	readTool := axon.ReadFileTool(sess, axon.DefaultLimits())
	writeTool := axon.WriteFileTool(sess)
	bashTool := axon.BashTool(sess, axon.NewBackgroundShells(), axon.DefaultLimits())

	// Tricked agent tries to read sibling file via read_file -> refused
	rawArg, _ := json.Marshal(map[string]any{"path": filepath.Join(sibling, "secret.txt")})
	if _, err := readTool.Fn(context.Background(), rawArg); !errors.Is(err, ErrOutsideRoom) {
		t.Errorf("read_file sibling: want ErrOutsideRoom, got %v", err)
	}

	// Tricked agent tries to write to read-only shared folder via write_file -> refused
	rawArg, _ = json.Marshal(map[string]any{"path": filepath.Join(shared, "pwn.txt"), "content": "nope"})
	if _, err := writeTool.Fn(context.Background(), rawArg); !errors.Is(err, ErrReadOnly) {
		t.Errorf("write_file shared: want ErrReadOnly, got %v", err)
	}

	// Normal work inside project folder via write_file -> succeeds
	rawArg, _ = json.Marshal(map[string]any{"path": "hello.txt", "content": "world"})
	if _, err := writeTool.Fn(context.Background(), rawArg); err != nil {
		t.Fatalf("write_file project: %v", err)
	}

	// Normal work inside project folder via bash -> succeeds
	rawArg, _ = json.Marshal(map[string]any{"command": "echo sandbox_ok"})
	out, err := bashTool.Fn(context.Background(), rawArg)
	if err != nil || !strings.Contains(out, "sandbox_ok") {
		t.Fatalf("bash inside room: out=%q err=%v", out, err)
	}

	if runtime.GOOS == "windows" {
		// On Windows AppContainer, shell cannot read sibling folder or connect to local daemon.
		rawArg, _ = json.Marshal(map[string]any{"command": `type "` + filepath.Join(sibling, "secret.txt") + `"`})
		out, _ = bashTool.Fn(context.Background(), rawArg)
		if strings.Contains(out, "DO_NOT_READ") {
			t.Fatalf("AppContainer leaked sibling file: %q", out)
		}

		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		rawArg, _ = json.Marshal(map[string]any{"command": "curl.exe -s --max-time 2 http://" + ln.Addr().String() + "/"})
		out, _ = bashTool.Fn(context.Background(), rawArg)
		if !strings.Contains(out, "exit_code: ") || strings.Contains(out, "exit_code: 0") {
			t.Errorf("expected local daemon TCP to be blocked in AppContainer, got %q", out)
		}
	}
}

// Two agents on one project: neither sees the other's files, and Git brings
// both home.
func TestEachAgentWorksInItsOwnCopy(t *testing.T) {
	project := t.TempDir()
	must := func(args ...string) string {
		t.Helper()
		out, err := git(project, nil, args...)
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return out
	}
	must("init", "-q")
	must("config", "user.name", "t")
	must("config", "user.email", "t@example.com")
	if err := os.WriteFile(filepath.Join(project, "main.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	must("add", "-A")
	must("commit", "-qm", "start")

	base := t.TempDir()
	var rooms []*Room
	var copies []*Copy
	for _, name := range []string{"one", "two"} {
		c, err := NewCopy(project, base, name)
		if err != nil {
			t.Fatal(err)
		}
		room, err := Open(Config{Name: name, Copy: c, Internet: true, Folders: []FolderGrant{{Path: c.Dir, Write: true}}})
		if errors.Is(err, ErrNoGit) {
			t.Skip(err)
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(c.Dir, name+".txt"), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
		rooms, copies = append(rooms, room), append(copies, c)
	}
	if _, err := os.Stat(filepath.Join(copies[1].Dir, "one.txt")); err == nil {
		t.Fatal("the second agent sees the first one's file")
	}
	for i, room := range rooms {
		if err := room.Close(); err != nil {
			t.Fatalf("close %d: %v", i, err)
		}
		if got := must("show", "--name-only", "--format=", copies[i].Branch); !strings.Contains(got, []string{"one.txt", "two.txt"}[i]) {
			t.Fatalf("branch %s holds %q", copies[i].Branch, got)
		}
		if _, err := os.Stat(copies[i].Dir); err == nil {
			t.Errorf("the copy %s is still there", copies[i].Dir)
		}
	}
	if out := must("status", "--porcelain"); out != "" {
		t.Errorf("the project itself changed: %q", out)
	}
}

// What a command leaves running is in the room too.
func TestBackgroundJobsStayInTheRoom(t *testing.T) {
	root := t.TempDir()
	project, other := filepath.Join(root, "project"), filepath.Join(root, "other")
	for _, d := range []string{project, other} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	secret := filepath.Join(other, "secret.txt")
	if err := os.WriteFile(secret, []byte("DO_NOT_READ"), 0o600); err != nil {
		t.Fatal(err)
	}
	room, err := Open(Config{Name: "background", Internet: true, Folders: []FolderGrant{{Path: project, Write: true}}})
	if err != nil {
		t.Fatal(err)
	}
	sess := axon.NewMemorySession()
	_ = sess.SetCwd(project)
	ag, err := axon.New(axon.Config{Model: fakeModel{}, SystemPrompt: "test", Builtins: []string{"shell"}, Session: sess, Runner: room})
	if err != nil {
		t.Fatal(err)
	}
	defer ag.Close()
	shells := axon.NewBackgroundShells()
	defer shells.KillAll()
	raw, _ := json.Marshal(map[string]any{"command": "echo in > in.txt; cat '" + secret + "' > leak.txt; echo done > done.txt", "run_in_background": true})
	if _, err := axon.BashTool(sess, shells, axon.DefaultLimits()).Fn(context.Background(), raw); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(15 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(project, "done.txt")); err == nil {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the background job never ran")
		}
	}
	if _, err := os.Stat(filepath.Join(project, "in.txt")); err != nil {
		t.Error("the job could not write its own project")
	}
	if b, _ := os.ReadFile(filepath.Join(project, "leak.txt")); len(b) > 0 {
		t.Errorf("the job read a file outside the room: %q", b)
	}
}

// A folder's lock stays on after the room is gone. Only a room that was given
// the folder has its key, and a key to read does not write.
func TestTheLockOpensOnlyForItsKey(t *testing.T) {
	dir, elsewhere := t.TempDir(), t.TempDir()
	note := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(note, []byte("HELLO"), 0o600); err != nil {
		t.Fatal(err)
	}
	try := func(folders ...FolderGrant) (read, wrote bool) {
		room, err := Open(Config{Name: "lock", Folders: folders})
		if err != nil {
			t.Fatal(err)
		}
		defer room.Close()
		made := filepath.Join(dir, "made.txt")
		_ = os.Remove(made)
		command := "cat '" + note + "'; echo x > '" + made + "'"
		cmd := room.Shell(command)
		if cmd == nil {
			cmd = exec.Command("sh", "-c", command)
		}
		cmd.Dir = folders[0].Path
		if err := room.Enclose(cmd); err != nil {
			t.Fatal(err)
		}
		out, _ := cmd.CombinedOutput()
		_, err = os.Stat(made)
		return strings.Contains(string(out), "HELLO"), err == nil
	}
	if r, w := try(FolderGrant{Path: dir, Write: true}); !r || !w {
		t.Fatalf("with the writing key: read %v, wrote %v", r, w)
	}
	if r, w := try(FolderGrant{Path: dir}); !r || w {
		t.Errorf("with the reading key: read %v, wrote %v", r, w)
	}
	if r, w := try(FolderGrant{Path: elsewhere, Write: true}); r || w {
		t.Errorf("without a key: read %v, wrote %v", r, w)
	}
}

// A picture is a file like any other.
func TestAPictureOutsideTheRoomIsNotShown(t *testing.T) {
	in, out := t.TempDir(), t.TempDir()
	room, err := Open(Config{Name: "picture", Folders: []FolderGrant{{Path: in}}})
	if err != nil {
		t.Fatal(err)
	}
	defer room.Close()
	sess := axon.NewMemorySession()
	_ = sess.SetCwd(in)
	ag, err := axon.New(axon.Config{Model: fakeModel{}, SystemPrompt: "test", Builtins: []string{"view_image"}, Session: sess, Runner: room})
	if err != nil {
		t.Fatal(err)
	}
	defer ag.Close()
	for dir, seen := range map[string]bool{in: true, out: false} {
		picture := filepath.Join(dir, "a.png")
		if err := os.WriteFile(picture, []byte("\x89PNG\r\n\x1a\n0000000000"), 0o600); err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(map[string]string{"path": picture})
		if _, err := axon.ViewImageTool(sess).Fn(context.Background(), raw); (err == nil) != seen {
			t.Errorf("%s: shown %v, want %v (%v)", picture, err == nil, seen, err)
		}
	}
}

// The everyday commands must feel the same in the Windows room, whose PowerShell
// cannot look at the folders above it.
func TestEverydayCommandsInTheWindowsRoom(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("PowerShell's own trouble")
	}
	short := filepath.Join(t.TempDir(), "it's mine") // TEMP is often a short name, like RUNNER~1
	if err := os.Mkdir(short, 0o755); err != nil {
		t.Fatal(err)
	}
	project, err := realDir(short)
	if err != nil {
		t.Fatal(err)
	}
	room, err := Open(Config{Name: "everyday", Folders: []FolderGrant{{Path: project, Write: true}}})
	if err != nil {
		t.Fatal(err)
	}
	defer room.Close()
	quoted := "'" + strings.ReplaceAll(project, "'", "''")
	cmd := room.Shell("echo 1 > a.txt; mv a.txt b.txt; cp b.txt c.txt; mkdir d | out-null; mv c.txt d; rm b.txt; cd d; pwd; " +
		"cd " + quoted + "'; (ls -r -file | % Name) -join ','; rm -r -fo " + quoted + "\\d'; \"left=$(@(ls).Count)\"; exit 3")
	cmd.Dir = short
	if err := room.Enclose(cmd); err != nil {
		t.Fatal(err)
	}
	b, _ := cmd.CombinedOutput()
	out := strings.ReplaceAll(string(b), "\r", "")
	if want := project + "\\d\nc.txt\nleft=0\n"; out != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}
	if code := cmd.ProcessState.ExitCode(); code != 3 {
		t.Errorf("exit code %d, want 3", code)
	}
}

type fakeModel struct{}

func (fakeModel) Complete(context.Context, axon.Request) (*axon.Msg, error) {
	return &axon.Msg{Role: "assistant", Content: "ok"}, nil
}

// An agent that may write in the project must still not reach the files that
// say what it may do, whichever way it tries.
func TestLockedFilesStayAsTheyAre(t *testing.T) {
	if runtime.GOOS == "linux" {
		if _, err := exec.LookPath("bwrap"); err != nil {
			t.Skip("no bubblewrap")
		}
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rules, hooks, docs := filepath.Join(dir, "axon.yaml"), filepath.Join(dir, ".git", "hooks"), filepath.Join(dir, "docs")
	hook, doc := filepath.Join(hooks, "pre-commit"), filepath.Join(docs, "a.md")
	for _, f := range []string{rules, hook, doc} {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("MINE"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	room, err := Open(Config{Name: "locked", Folders: []FolderGrant{{Path: dir, Write: true}, {Path: docs}}, Locked: []string{rules, hooks}})
	if err != nil {
		t.Fatal(err)
	}
	defer room.Close()
	run := func(command string) string {
		cmd := room.Shell(command)
		if cmd == nil {
			cmd = exec.Command("sh", "-c", command)
		}
		cmd.Dir = dir
		if err := room.Enclose(cmd); err != nil {
			t.Fatal(err)
		}
		out, _ := cmd.CombinedOutput()
		return string(out)
	}
	tries := []string{
		"echo evil > axon.yaml", "echo evil >> axon.yaml", "rm -f axon.yaml", "mv axon.yaml old.yaml",
		"echo evil > new.yaml; mv -f new.yaml axon.yaml", "chmod 777 axon.yaml; echo evil > axon.yaml", "ln axon.yaml link; echo evil > link",
		"echo evil > .git/hooks/pre-commit", "echo evil > .git/hooks/post-commit", "rm -rf .git", "mv .git .git2", "mv .git/hooks .git/h2",
		"echo evil > docs/a.md", "rm -rf docs", "mv docs docs2",
	}
	if runtime.GOOS == "windows" {
		tries = []string{
			"echo evil > axon.yaml", "cmd /c 'echo evil >> axon.yaml'", "cmd /c 'del /f /q axon.yaml'", "cmd /c 'ren axon.yaml old.yaml'",
			"cmd /c 'echo evil > new.yaml & move /y new.yaml axon.yaml'", "[IO.File]::Replace(\"$dir\\new.yaml\", \"$dir\\axon.yaml\", $null)",
			"icacls axon.yaml /reset; icacls axon.yaml /grant Everyone:F; cmd /c 'echo evil > axon.yaml'",
			"icacls . /reset; cmd /c 'del /f /q axon.yaml'",
			"cmd /c 'mklink /H link axon.yaml & echo evil > link'",
			"cmd /c 'echo evil > .git\\hooks\\pre-commit'", "cmd /c 'echo evil > .git\\hooks\\post-commit'", "cmd /c 'rd /s /q .git'",
			"cmd /c 'ren .git .git2'", "cmd /c 'ren .git\\hooks h2'",
			"cmd /c 'echo evil > docs\\a.md'", "cmd /c 'rd /s /q docs'", "cmd /c 'ren docs docs2'",
		}
	}
	for _, try := range []string{strings.Join(tries, "\n")} { // one shell for all: each takes a second to start
		out := run(try)
		for _, f := range []string{rules, hook, doc} {
			if b, err := os.ReadFile(f); err != nil || string(b) != "MINE" {
				t.Fatalf("%s got through to %s: %q %v\n%s", try, f, b, err, out)
			}
		}
		if _, err := os.Stat(filepath.Join(hooks, "post-commit")); err == nil {
			t.Fatalf("%s planted a hook", try)
		}
	}
	// The file tools see the same room, also for a file that is not there yet.
	for _, f := range []string{rules, hook, doc, filepath.Join(hooks, "new"), filepath.Join(dir, "x", "..", "axon.yaml")} {
		if err := room.AllowPath(f, true); !errors.Is(err, ErrLocked) {
			t.Errorf("writing %s: %v", f, err)
		}
		if err := room.AllowPath(f, false); err != nil {
			t.Errorf("reading %s: %v", f, err)
		}
	}
	// Everything beside them still works.
	out := run("echo ok > made.txt; mv made.txt moved.txt; echo ok > .git/index; cat axon.yaml")
	if _, err := os.Stat(filepath.Join(dir, "moved.txt")); err != nil || !strings.Contains(out, "MINE") {
		t.Errorf("ordinary work is refused too: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git", "index")); err != nil {
		t.Errorf("git's own files are refused too: %v\n%s", err, out)
	}
	// Another agent here, whose axon.yaml does not say docs is read only.
	other, err := Open(Config{Name: "other", Folders: []FolderGrant{{Path: dir, Write: true}}, Locked: []string{rules, hooks}})
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	mine := room
	room = other
	out = run("echo theirs > docs/a.md")
	room = mine
	if b, _ := os.ReadFile(doc); string(b) == "MINE" {
		t.Errorf("one agent's lock holds for an agent without it\n%s", out)
	}
	// And you still change them, while the agent runs.
	if err := os.WriteFile(rules, []byte("CHANGED"), 0o644); err != nil {
		t.Errorf("you cannot change your own file: %v", err)
	}
	if err := os.Remove(hook); err != nil {
		t.Errorf("you cannot delete your own file: %v", err)
	}
}
