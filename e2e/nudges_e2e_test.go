package e2e

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/atakang7/axon/agents/coder/config"
	"github.com/atakang7/axon/agents/coder/host/hosttest"
	axon "github.com/atakang7/axon/runtime"
)

// TestCoderManifestCarriesAllLegacyNudgesVerbatim verifies that every nudge
// previously hardcoded in runtime/playbook/nudges.go, delegate.go, verify.go,
// and loop.go now lives verbatim in coder/config/coder/axon.yaml.
func TestCoderManifestCarriesAllLegacyNudgesVerbatim(t *testing.T) {
	m, err := axon.LoadManifestFS(config.CoderFS, "coder/axon.yaml")
	if err != nil {
		t.Fatalf("LoadManifestFS: %v", err)
	}
	byMoment := map[axon.Moment]string{}
	for _, n := range m.Nudges {
		byMoment[n.When] = n.Say
	}
	want := map[axon.Moment]string{
		axon.MomentEditFailedTwiceWithBrother:    "2 consecutive edits failed syntax/build checks",
		axon.MomentCleanScreenshotWithReview:     "screenshot saved with 0 runtime problems",
		axon.MomentScreenshotsBrokenTwice:        "2+ consecutive screenshots reported runtime/WebGL errors",
		axon.MomentScreenshotBrokenWithReview:    "screenshot reported runtime/console problems",
		axon.MomentEditsFailedCheckTwice:         "your own edits have failed the check twice",
		axon.MomentCommandsFailedThree:           "3 consecutive test/command failures without consulting council",
		axon.MomentShellProbingWithCouncil:       "{count} shell probes without advancing deliverables (no write_file/screenshot/council/brother)",
		axon.MomentShellProbingWithBrother:       "{count} shell probes without advancing deliverables (no write_file/screenshot)",
		axon.MomentShellUsedForReadingWithReview: "use read_file(path, offset, limit) or grep/glob instead of bash",
		axon.MomentCouncilReviewedTwice:          "council review #{count} — batch ALL remaining high-impact fixes",
		axon.MomentBrotherSaidStop:               "brother, who owns the quality direction, said YES and STOP",
		axon.MomentReviewRejected:                "[quality nudge:",
		axon.MomentVisualFilesReadBeforeWrite:    "visual contract task — after brother locks CONTRACT.md",
		axon.MomentFilesReadBeforeWrite:          "ONLY use delegate_file if this asks for single-file dense algorithmic logic",
		axon.MomentAboutToFinishFailingCheck:     "the last check after your change failed (#{evidence}, `{command}`)",
		axon.MomentAboutToFinishUnchecked:        "files changed since the last check ran.",
		axon.MomentCopiedRuntimeNote:             "your last reply copied a runtime summary instead of acting",
		axon.MomentTextToolCall:                  "your last reply wrote a tool call as text in a code block",
		axon.MomentDanglingColon:                 "your last reply ended with ':' as if about to call a tool",
		axon.MomentBudgetLow:                     "{left} model calls left in this request.",
		axon.MomentStepLimitReached:              "this request has reached its step limit; tools are off until the next request.",
	}
	for moment, substr := range want {
		got, ok := byMoment[moment]
		if !ok {
			t.Errorf("coder/axon.yaml missing nudge for moment %q", moment)
			continue
		}
		if !strings.Contains(got, substr) {
			t.Errorf("coder/axon.yaml nudge for %q = %q, want substring %q", moment, got, substr)
		}
	}
}

// TestCustomNudgeInYAMLFileArrivesThroughCLI proves that writing a brand-new
// nudge in an axon.yaml file (without touching Go) delivers those exact words
// at that exact moment in a real CLI run.
func TestCustomNudgeInYAMLFileArrivesThroughCLI(t *testing.T) {
	e := hosttest.New(t)
	t.Setenv("AXON_ENVS", "off")
	if runtime.GOOS != "windows" {
		t.Setenv("PATH", "/usr/bin:/bin") // the shell tool needs a real shell
	}
	e.WriteFile(t, filepath.Join(e.Work, "hello.txt"), "hi\n")

	agentDir := filepath.Join(e.Root, "custom-nudge-agent")
	e.WriteFile(t, filepath.Join(agentDir, "axon.yaml"), `kind: agent
name: custom-nudger
instructions: You follow every nudge carefully.
model:
  use: fake
  model: m1
tools:
  shell:
  read:
nudges:
  - when: shell used for reading
    say: "[brand-new-nudge: stop using cat, call read_file instead!]"
  - when: about to finish
    say: "[brand-new-nudge: confirm once more before finishing]"
`)

	var sawShellNudge, sawFinishNudge bool
	step := 0
	e.LLM.Script(func(_ int, body map[string]any) []string {
		tools, _ := body["tools"].([]any)
		if len(tools) == 0 {
			return []string{hosttest.TextChunk("ok"), hosttest.UsageChunk(1, 1)}
		}
		step++
		switch step {
		case 1:
			return []string{hosttest.ToolChunk("c1", "bash", `{"command":"cat hello.txt"}`), hosttest.UsageChunk(1, 1)}
		case 2:
			for _, m := range body["messages"].([]any) {
				mm := m.(map[string]any)
				if mm["role"] == "tool" && strings.Contains(mm["content"].(string), "[brand-new-nudge: stop using cat, call read_file instead!]") {
					sawShellNudge = true
				}
			}
			return []string{hosttest.TextChunk("First draft."), hosttest.UsageChunk(1, 1)}
		default:
			msgs := body["messages"].([]any)
			last := msgs[len(msgs)-1].(map[string]any)
			if strings.Contains(last["content"].(string), "[brand-new-nudge: confirm once more before finishing]") {
				sawFinishNudge = true
			}
			return []string{hosttest.TextChunk("Confirmed final answer."), hosttest.UsageChunk(1, 1)}
		}
	})

	out, stderr, err := runArgs(t, "-agent", filepath.Join(agentDir, "axon.yaml"), "-prompt", "inspect hello.txt")
	if err != nil {
		t.Fatalf("run failed: %v\nstdout: %s\nstderr: %s", err, out, stderr)
	}
	if !strings.Contains(out, "Confirmed final answer.") {
		t.Fatalf("stdout = %q", out)
	}
	if !sawShellNudge {
		t.Fatal("brand-new YAML nudge for 'shell used for reading' did not arrive")
	}
	if !sawFinishNudge {
		t.Fatal("brand-new YAML nudge for 'about to finish' did not arrive")
	}
}
