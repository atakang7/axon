package fleet

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/feedback"
)

type stubWorker struct {
	mu      sync.Mutex
	prompts []string
}

func (s *stubWorker) PID() int { return 9901 }
func (s *stubWorker) Step(_ context.Context, prompt string, _ func(string)) (string, error) {
	s.mu.Lock()
	s.prompts = append(s.prompts, prompt)
	s.mu.Unlock()
	return "done: " + prompt, nil
}
func (s *stubWorker) Configure(control.ConfigPatch) error { return nil }
func (s *stubWorker) Close() error                        { return nil }

func TestCoordinator_FleetAgentsBoardCardsAndCodeSessions(t *testing.T) {
	var worker *stubWorker
	mgr := control.NewManager("zperson", func(_ context.Context, _ control.SpawnSpec, _ string) (control.WorkerHandle, error) {
		worker = &stubWorker{}
		return worker, nil
	})
	defer mgr.Stop(context.Background(), "all")

	voiceDir := t.TempDir()
	projRoot := t.TempDir()

	// Seed a real temporary git repo + an interactive Axon TUI presence file.
	repoDir := filepath.Join(projRoot, "standard-ui")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("git"); err == nil {
		cmd := exec.Command("git", "init", "-b", "main")
		cmd.Dir = repoDir
		_ = cmd.Run()
	} else {
		_ = os.MkdirAll(filepath.Join(repoDir, ".git"), 0o755)
		_ = os.WriteFile(filepath.Join(repoDir, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644)
	}
	_ = os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# Standard UI\n"), 0o644)
	_ = os.WriteFile(filepath.Join(voiceDir, "4242.json"), []byte(`{"pid":4242,"cwd":"`+strings.ReplaceAll(repoDir, `\`, `\\`)+`","topic":"Fixing nav bar","busy":false}`), 0o600)

	coord := &Coordinator{
		Local:    mgr,
		Feedback: feedback.New(feedback.Mesh{Manager: mgr}),
		Sessions: NewSessionBridge(voiceDir, func() []control.Project {
			return []control.Project{{Name: "standard-ui", Path: repoDir, Branch: "main", Updated: time.Now()}}
		}),
	}

	ctx := context.Background()

	// 1. Spawn a managed fleet worker, publish a WorkCard by worker NAME ("vlog"),
	// and reply to the WorkCard via Voice's board_cards tool (auto-selecting the sole open card!).
	outSpawn, recSpawn := coord.Execute(ctx, "fleet_agents", `{"action":"spawn","name":"vlog","project":"vlog","prompt":"Build Render-style blog"}`)
	if !strings.Contains(outSpawn, "zperson:w1") || !strings.Contains(recSpawn, "spawned zperson:w1") {
		t.Fatalf("spawn unexpected: out=%s rec=%s", outSpawn, recSpawn)
	}

	card, err := mgr.PublishCard(ctx, control.WorkCard{
		AgentID:  "vlog", // by name, matching real worker behavior!
		Project:  "vlog",
		Kind:     control.CardReview,
		Headline: "Blog ready on :4322",
		Question: "Approve accent color?",
	})
	if err != nil {
		t.Fatal(err)
	}

	outCards, _ := coord.Execute(ctx, "board_cards", `{"action":"list"}`)
	if !strings.Contains(outCards, card.ID) || !strings.Contains(outCards, "Blog ready on :4322") {
		t.Fatalf("board_cards list missing card: %s", outCards)
	}

	outReply, _ := coord.Execute(ctx, "board_cards", `{"action":"reply","reply_action":"revise","reply_text":"Switch accent to electric indigo"}`)
	if !strings.Contains(outReply, `"status":"resolved"`) {
		t.Fatalf("board_cards reply failed: %s", outReply)
	}

	// Verify the worker actually received the revision prompt!
	deadline := time.Now().Add(2 * time.Second)
	gotRevision := false
	for time.Now().Before(deadline) {
		worker.mu.Lock()
		for _, p := range worker.prompts {
			if strings.Contains(p, "Switch accent to electric indigo") {
				gotRevision = true
			}
		}
		worker.mu.Unlock()
		if gotRevision {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !gotRevision {
		t.Fatalf("worker did not receive WorkCard revision prompt: %+v", worker.prompts)
	}

	// 2. Discover & inspect external/TUI code sessions, message Axon TUI inbox, and write repo handoff.
	outSess, _ := coord.Execute(ctx, "code_sessions", `{"action":"list"}`)
	if !strings.Contains(outSess, "tui-4242") || !strings.Contains(outSess, "standard-ui") {
		t.Fatalf("code_sessions list missing TUI or repo: %s", outSess)
	}

	outInsp, _ := coord.Execute(ctx, "code_sessions", `{"action":"inspect","target":"standard-ui"}`)
	if !strings.Contains(outInsp, "standard-ui") {
		t.Fatalf("code_sessions inspect failed: %s", outInsp)
	}

	outMsgTUI, _ := coord.Execute(ctx, "code_sessions", `{"action":"message","target":"tui-4242","prompt":"Run tests now"}`)
	if !strings.Contains(outMsgTUI, "axon_tui_inbox") {
		t.Fatalf("TUI message failed: %s", outMsgTUI)
	}
	if b, err := os.ReadFile(filepath.Join(voiceDir, "4242.in.json")); err != nil || !strings.Contains(string(b), "Run tests now") {
		t.Fatalf("TUI inbox file not written: (%s, %v)", string(b), err)
	}

	// Nobody sits in the project itself, so a word to it is work like any other.
	outWork, _ := coord.Execute(ctx, "code_sessions", `{"action":"message","target":"repo:standard-ui","prompt":"Polish mobile drawer"}`)
	var st control.AgentState
	if err := json.Unmarshal([]byte(outWork), &st); err != nil || st.ID == "" || st.Cwd != repoDir {
		t.Fatalf("a message to a project did not become work there: %s", outWork)
	}
	if _, err := os.Stat(filepath.Join(repoDir, ".axon-handoff.md")); err == nil {
		t.Fatal("a note nobody reads was left in the project")
	}
}
