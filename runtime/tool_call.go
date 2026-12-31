package axon

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

func (a *Agent) runTool(ctx context.Context, tc ToolCall) Msg {
	return a.runToolGroup(ctx, []ToolCall{tc})[0]
}

func (a *Agent) hasTool(name string) bool {
	for _, t := range a.tools {
		if t.Name == name {
			return true
		}
	}
	return false
}

// execTool runs one call without emitting events, so it is safe to call from
// several goroutines at once. A tool error comes back both as the failed
// result the model sees and as err for the caller to report.
func (a *Agent) execTool(ctx context.Context, tc ToolCall) (Msg, error) {
	for _, t := range a.tools {
		if t.Name != tc.Function.Name {
			continue
		}

		input := coerceArgs(t.Schema, json.RawMessage(tc.Function.Arguments))
		origInput := input
		input = a.attachContract(tc.Function.Name, input)
		routed := a.routeCouncil(tc.Function.Name, input)
		if string(routed) != string(origInput) && a.session != nil {
			// Persist auto-attached screenshot artifacts on the recorded tool call
			// so team_gate and reviewState recognize that the screenshot was sent.
			for i := len(a.session.Messages) - 1; i >= 0; i-- {
				if a.session.Messages[i].Role == "assistant" {
					for j := range a.session.Messages[i].ToolCalls {
						if a.session.Messages[i].ToolCalls[j].ID == tc.ID {
							a.session.Messages[i].ToolCalls[j].Function.Arguments = string(routed)
							break
						}
					}
					break
				}
			}
		}
		input = a.routeBrother(tc.Function.Name, routed)
		if isCouncilTool(tc.Function.Name) && a.councilCount() >= a.councilBudget() {
			return Msg{Role: "tool", ToolCallID: tc.ID, ToolName: tc.Function.Name, Content: fmt.Sprintf("council budget reached (%d reviews this run). Decide from what they already said, run the tests, and finish.", a.councilBudget()), ToolFailed: true}, nil
		}
		if isBrotherTool(tc.Function.Name) && !strings.HasPrefix(tc.ID, "memory-") && a.watch.brotherDown() {
			return Msg{Role: "tool", ToolCallID: tc.ID, ToolName: tc.Function.Name, Content: "brother is down this run (it failed after its own retries).", ToolFailed: true}, nil
		}
		// new_chat: one independent job in a chat of its own (a workflow's item,
		// batch or session). It is neither the run's bar nor a follow-up, so it
		// is not backgrounded, never answered with another call's reply, and
		// not counted against the coding budget.
		freshChat := isBrotherTool(tc.Function.Name) && newChatCall(input)
		if isBrotherTool(tc.Function.Name) && !freshChat && !strings.HasPrefix(tc.ID, "memory-") && a.judgeCount(isBrotherTool) >= a.brotherBudget() {
			return Msg{Role: "tool", ToolCallID: tc.ID, ToolName: tc.Function.Name, Content: fmt.Sprintf("brother budget reached (%d answers this run). You already have the user's bar: apply it yourself, let the tests be the done-check, and finish.", a.brotherBudget()), ToolFailed: true}, nil
		}
		if isBrotherTool(tc.Function.Name) && a.delegatePending() {
			return Msg{Role: "tool", ToolCallID: tc.ID, ToolName: tc.Function.Name, Content: "not sent: brother is busy writing your delegate_file in the background (one brother tab). Write the independent files now; ask brother after the delegate result lands." + a.resultNote, ToolFailed: true}, nil
		}
		if !freshChat && a.asyncBrother(tc.Function.Name, tc.ID) {
			return Msg{Role: "tool", ToolCallID: tc.ID, ToolName: tc.Function.Name, Content: a.startBrother(ctx, t, tc, input) + a.resultNote}, nil
		}
		if isBrotherTool(tc.Function.Name) && !freshChat && !strings.HasPrefix(tc.ID, "memory-") && !strings.HasPrefix(tc.ID, "ideal-") {
			if ans := a.brotherAnswer(ctx, true); ans != "" {
				return Msg{Role: "tool", ToolCallID: tc.ID, ToolName: tc.Function.Name, Content: strings.TrimSpace(ans) + a.resultNote}, nil
			}
		}
		if msg, stop := a.guardCall(tc, input); stop {
			return msg, nil
		}
		began := time.Now()
		out, err := t.Fn(a.toolContext(ctx, tc), input)
		a.noteEnvResult(tc.Function.Name, err)
		obsOut := out
		if err != nil && obsOut == "" {
			obsOut = err.Error()
		}
		a.watch.observe(tc.Function.Name, input, obsOut, err != nil, time.Since(began))
		if err != nil {
			a.repeats.record(tc.Function.Name, tc.Function.Arguments, "error: "+err.Error())
			return Msg{Role: "tool", ToolCallID: tc.ID, ToolName: tc.Function.Name, Content: err.Error() + a.brotherAnswer(ctx, false) + timeNote() + a.resultNote, ToolFailed: true}, err
		}
		if isWriteTool(tc.Function.Name) {
			// A file edit changes workspace state, so re-running tests or reads
			// after an edit must never be blocked as an identical repeat.
			a.repeats.reset()
		} else {
			a.repeats.record(tc.Function.Name, tc.Function.Arguments, out)
		}
		out, images := splitImageResult(out)
		shotNote := ""
		if tc.Function.Name == "screenshot" {
			if a.hasBrother() || a.hasCouncil() {
				if strings.Contains(out, `"problems":[]`) {
					shotNote = "\n[runtime note: screenshot saved with 0 runtime problems. Check it yourself first: did the fixes you were given land, and is anything plainly broken (blank or loading canvas, overlap, cut-off text, wrong framing)? Fix those yourself. Call brother (and council) with this PNG only when you believe it meets CONTRACT.md, or when you are stuck on a taste or direction call.]"
				} else if a.hasCouncil() && a.consecutiveBrokenShotCount()+1 >= 2 {
					shotNote = "\n[runtime note: 2+ consecutive screenshots reported runtime/WebGL errors without consulting council. Stop probing via headless Chrome — call council RIGHT NOW with the exact error and the relevant source file in artifacts so frontier reasoners diagnose the root cause immediately.]"
				} else {
					shotNote = "\n[runtime note: screenshot reported runtime/console problems — fix those errors first, then take a clean screenshot to send to council and brother.]"
				}
			}
		} else if tc.Function.Name == toolExec {
			if a.delegateDue(out) {
				shotNote = "\n[runtime note: your own edits have failed the check twice, so this logic is past your limit. Call delegate_file now for the file that holds it (or brother if the bug spans multiple files), with this failing output in notes. Do not try a third fix first.]"
			} else if a.hasCouncil() && strings.Contains(out, "exit_code:") && !strings.Contains(out, "exit_code: 0") && a.consecutiveBashFailCount()+1 >= 3 && a.councilCount() < a.councilBudget() {
				shotNote = "\n[runtime note: 3 consecutive test/command failures without consulting council. Stop guessing locally — call council RIGHT NOW with the exact failing error and the relevant source file in artifacts so frontier reasoners diagnose the root cause immediately.]"
			} else if n := a.consecutiveBashProbeCount() + 1; (n >= 3 && !a.session.verification().wrote) || (n >= 5 && n%3 == 2) {
				if a.hasCouncil() {
					shotNote = fmt.Sprintf("\n[runtime note: %d shell probes without advancing deliverables (no write_file/screenshot/council/brother). Stop probing — ask council for the exact fix if stuck, or call brother for research/spec and write the real deliverables now.]", n)
				} else {
					shotNote = fmt.Sprintf("\n[runtime note: %d shell probes without advancing deliverables (no write_file/screenshot). Stop probing and build/verify the remaining deliverables now.]", n)
				}
			} else if isShellFileRead(input) {
				shotNote = "\n[tip: use read_file(path, offset, limit) or grep/glob instead of bash for reading/searching files — instant and parallel, no cd needed.]"
			}
		} else if isWriteTool(tc.Function.Name) && tc.Function.Name != toolDelegate {
			if a.writeFailDue(out) {
				shotNote = "\n[runtime note: 2 consecutive edits failed syntax/build checks. Stop piecemeal guessing — either fix all mismatched symbols in one clean edit after reading the exact error, or call delegate_file (single file) / brother (multi-file) with the exact error.]"
			}
		} else if isCouncilTool(tc.Function.Name) || isBrotherTool(tc.Function.Name) {
			if isCouncilTool(tc.Function.Name) {
				if n := a.councilCount() + 1; n >= 2 {
					shotNote = fmt.Sprintf("\n[runtime note: council review #%d — batch ALL remaining high-impact fixes into ONE final edit round, take ONE verification screenshot, get final sign-off, and finish cleanly.]", n)
				}
			}
			if isBrotherTool(tc.Function.Name) && brotherStopRe.MatchString(out) && !strings.Contains(out, "NOT YET") {
				shotNote += "\n[runtime: " + brotherStopNote + "]"
			} else if (strings.Contains(out, "NOT YET") || strings.Contains(out, "FAIL")) &&
				a.hasTool(toolDelegate) && !a.watch.brotherDown() &&
				a.judgeCount(func(n string) bool { return n == toolDelegate }) < delegateBudget {
				shotNote += "\n[quality nudge: if the 3D geometry is already built and this rejection is CSS/HUD overlap, camera angle/framing, lighting/shadows, tabletop texture, or material roughness/color -> fix ALL of them in ONE batched edit reply (~10s) and re-screenshot (do NOT rewrite a >300-line file whole via delegate_file or it may time out); ONLY call delegate_file if the rejection cites fundamentally broken or missing 3D geometry.]"
			}
		}

		if !a.hasBrother() && !a.hasCouncil() {
			// Solo mode: no dictations or probe counters — let the model decide.
			shotNote = ""
		}
		return Msg{Role: "tool", ToolCallID: tc.ID, ToolName: tc.Function.Name, Content: out + shotNote + a.watch.liveNote() + a.brotherAnswer(ctx, false) + timeNote() + a.resultNote, Images: images}, nil
	}

	return Msg{Role: "tool", ToolCallID: tc.ID, ToolName: tc.Function.Name, Content: "tool not found", ToolFailed: true}, nil
}
