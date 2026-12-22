package fleet

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/cycle"
	"github.com/atakang7/axon/v2/internal/feedback"
)

// ToolDef is an OpenAI/OpenRouter function tool schema.
type ToolDef struct {
	Name        string
	Description string
	Parameters  map[string]any
}

// PeerResolver maps a machine name (e.g. "zperson", "lab", "" for local) to its
// ControlPlane client.
type PeerResolver func(machine string) (control.ControlPlane, string)

// Coordinator exposes unified multi-machine Axon agent orchestration, /board
// WorkCard inspection & replies, and the Universal Code-Session Bridge.
type Coordinator struct {
	Local    control.ControlPlane
	Resolve  PeerResolver
	Sessions *SessionBridge
	Cycles   *cycle.Engine
	// Feedback finds the result the user's words are about and passes them on.
	Feedback interface {
		Say(ctx context.Context, w feedback.Words) (feedback.Receipt, error)
	}
}

// FocusedCard is the card open in Control Center right now, so "make that
// button green" is about what the user is looking at.
func (c *Coordinator) FocusedCard(ctx context.Context) (control.WorkCard, bool) {
	f, ok := c.Local.(interface {
		FocusedCard(context.Context) (control.WorkCard, bool)
	})
	if !ok {
		return control.WorkCard{}, false
	}
	ctx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	return f.FocusedCard(ctx)
}

func (c *Coordinator) planeFor(machine string) (control.ControlPlane, string) {
	if c.Resolve != nil {
		if cp, name := c.Resolve(machine); cp != nil {
			return cp, name
		}
	}
	return c.Local, "local"
}

// Definitions returns the 3 fleet/board/session tools offered to Voice.
func (c *Coordinator) Definitions() []ToolDef {
	return []ToolDef{
		{
			Name:        "fleet_agents",
			Description: "Manage background Axon coding workers across local and Tailscale machines: list, spawn (for multi-file engineering/coding builds), steer (immediate <1ms interrupt & pivot), queue, interrupt, configure live mid-run, or stop.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action":       map[string]any{"type": "string", "enum": []string{"list", "spawn", "steer", "queue", "interrupt", "configure", "stop"}},
					"agent_id":     map[string]any{"type": "string", "description": "Worker name, project or ID as listed. Leave out when the user names none: the one that is working is meant. 'all' for stop only if they said everything"},
					"name":         map[string]any{"type": "string", "description": "Short worker name on spawn (e.g. 'vlog', 'dad-music')"},
					"runner":       map[string]any{"type": "string", "enum": []string{"axon", "claude", "codex", "antigravity"}, "description": "Which coding agent runtime to spawn (default 'axon')"},
					"machine":      map[string]any{"type": "string", "description": "Target machine name (e.g. 'zperson', 'lab'; only if the user named one)"},
					"project":      map[string]any{"type": "string", "description": "Project name or folder path"},
					"new_project":  map[string]any{"type": "boolean", "description": "Set true on spawn when they want something that does not exist yet: it gets its own folder, named by project"},
					"cwd":          map[string]any{"type": "string", "description": "Explicit working directory path. Leave out when project names it: it is found on whichever machine has it"},
					"prompt":       map[string]any{"type": "string", "description": "Detailed engineering instruction for spawn/steer/queue"},
					"model":        map[string]any{"type": "string", "description": "Optional real model ID override"},
					"mode":         map[string]any{"type": "string", "enum": []string{"default", "agile"}},
					"no_reasoning": map[string]any{"type": "boolean", "description": "Disable reasoning tokens for faster execution"},
				},
				"required": []string{"action"},
			},
		},
		{
			Name:        "board_cards",
			Description: "Finished work: list the open results, pass on what the user says about one (action=reply), or see how often \"done\" turned out to be wrong (action=trust). Reply finds the right result by itself: the one they are looking at or heard about last.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action":       map[string]any{"type": "string", "enum": []string{"list", "reply", "trust"}},
					"open_only":    map[string]any{"type": "boolean", "description": "Default true: only list unresolved WorkCards"},
					"card_id":      map[string]any{"type": "string", "description": "Only for action=reply on a result you just listed. Leave out for \"this\", \"that\" or \"it\""},
					"project":      map[string]any{"type": "string", "description": "Project the user named for action=reply"},
					"reply_action": map[string]any{"type": "string", "enum": []string{"approve", "revise", "stop", "undo", "undo_anyway"}, "description": "undo takes back exactly what that result changed. undo_anyway only after the user heard that later changes are lost and agreed"},
					"reply_text":   map[string]any{"type": "string", "description": "The user's own words about the result"},
				},
				"required": []string{"action"},
			},
		},
		{
			Name:        "code_sessions",
			Description: "Discover, inspect (git status/diff/recent commits), or message other live coding sessions & active repositories on the PC (interactive Axon TUIs, Claude Code, Codex, git worktrees).",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action": map[string]any{"type": "string", "enum": []string{"list", "inspect", "message"}},
					"target": map[string]any{"type": "string", "description": "Session ID (e.g. 'tui-1234'), project name (e.g. 'vlog', 'axon'), or folder path"},
					"prompt": map[string]any{"type": "string", "description": "Message or coding instruction for action=message"},
					"driver": map[string]any{"type": "string", "enum": []string{"auto", "claude", "codex", "handoff"}, "description": "Optional delivery driver for external sessions"},
				},
				"required": []string{"action"},
			},
		},
		{
			Name:        "fleet_cycles",
			Description: "Create, list, or stop automated multi-agent Builder -> Verifier Cycles across any runners (axon, claude, codex, antigravity) and machines (e.g. Claude builds on lab -> Axon screenshots & verifies until clean).",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action":           map[string]any{"type": "string", "enum": []string{"start", "list", "stop"}},
					"cycle_id":         map[string]any{"type": "string", "description": "Cycle ID (e.g. 'cycle-1' or 'all') for action=stop"},
					"name":             map[string]any{"type": "string", "description": "Friendly cycle name"},
					"project":          map[string]any{"type": "string", "description": "Project name or folder"},
					"new_project":      map[string]any{"type": "boolean", "description": "Set true on start when the project does not exist yet: it gets its own folder"},
					"cwd":              map[string]any{"type": "string", "description": "Workspace path. Leave out when project names it"},
					"goal":             map[string]any{"type": "string", "description": "Complete engineering goal for the cycle"},
					"builder_runner":   map[string]any{"type": "string", "enum": []string{"axon", "claude", "codex", "antigravity"}},
					"builder_machine":  map[string]any{"type": "string", "description": "Machine for builder (e.g. 'zperson', 'lab')"},
					"verifier_runner":  map[string]any{"type": "string", "enum": []string{"axon", "claude", "codex", "antigravity"}},
					"verifier_machine": map[string]any{"type": "string", "description": "Machine for verifier"},
					"max_rounds":       map[string]any{"type": "integer", "description": "Max Builder->Verifier rounds (default 3)"},
				},
				"required": []string{"action"},
			},
		},
	}
}

// CanHandle reports whether toolName belongs to Coordinator.
func (c *Coordinator) CanHandle(toolName string) bool {
	switch toolName {
	case "fleet_agents", "board_cards", "code_sessions", "fleet_cycles":
		return true
	}
	return false
}

// Execute runs one fleet/board/session/cycle tool and returns (jsonResult, humanReceipt).
func (c *Coordinator) Execute(ctx context.Context, toolName, rawArgs string) (string, string) {
	switch toolName {
	case "fleet_agents":
		return c.execFleetAgents(ctx, rawArgs)
	case "board_cards":
		return c.execBoardCards(ctx, rawArgs)
	case "code_sessions":
		return c.execCodeSessions(ctx, rawArgs)
	case "fleet_cycles":
		return c.execFleetCycles(ctx, rawArgs)
	default:
		return `{"error":"unknown fleet tool"}`, "unknown fleet tool " + toolName
	}
}

func (c *Coordinator) execFleetAgents(ctx context.Context, rawArgs string) (string, string) {
	var in struct {
		Action      string  `json:"action"`
		AgentID     string  `json:"agent_id"`
		Name        string  `json:"name"`
		Runner      string  `json:"runner"`
		Machine     string  `json:"machine"`
		Project     string  `json:"project"`
		Cwd         string  `json:"cwd"`
		Prompt      string  `json:"prompt"`
		Model       *string `json:"model"`
		Mode        *string `json:"mode"`
		NoReasoning *bool   `json:"no_reasoning"`
		NewProject  bool    `json:"new_project"`
	}
	if err := json.Unmarshal([]byte(rawArgs), &in); err != nil {
		return errJSON(err), "fleet_agents bad args"
	}
	act := strings.ToLower(strings.TrimSpace(in.Action))
	switch act {
	case "list":
		all, err := c.overview(ctx, true)
		if err != nil {
			return errJSON(err), "fleet list FAILED: " + err.Error()
		}
		list := []control.AgentState{}
		for _, a := range all.Agents {
			if in.Machine == "" || strings.EqualFold(in.Machine, "local") || strings.EqualFold(machineOf(a), in.Machine) {
				list = append(list, a)
			}
		}
		b, _ := json.Marshal(brief(list))
		return string(b), fmt.Sprintf("listed %d fleet agent(s)", len(list))

	case "spawn":
		cp, mName, err := c.machine(ctx, in.Machine)
		if err != nil {
			return errJSON(err), "spawn FAILED: " + err.Error()
		}
		name := strings.TrimSpace(in.Name)
		if name == "" {
			name = strings.TrimSpace(in.Project)
		}
		modelStr := ""
		if in.Model != nil {
			modelStr = *in.Model
		}
		modeStr := ""
		if in.Mode != nil {
			modeStr = *in.Mode
		}
		noReason := true
		if in.NoReasoning != nil {
			noReason = *in.NoReasoning
		}
		if in.Cwd = strings.TrimSpace(in.Cwd); in.Cwd == "" {
			at, dir, err := c.place(ctx, in.Machine, in.Project, in.NewProject)
			if err != nil {
				return errJSON(err), "spawn FAILED: " + err.Error()
			}
			if in.Cwd = dir; at != "" {
				if cp, mName, err = c.machine(ctx, at); err != nil {
					return errJSON(err), "spawn FAILED: " + err.Error()
				}
			}
		}
		st, err := cp.Spawn(ctx, control.SpawnSpec{
			Name:          name,
			Runner:        strings.TrimSpace(in.Runner),
			Machine:       mName,
			Cwd:           in.Cwd,
			Project:       strings.TrimSpace(in.Project),
			Model:         control.NormalizeModel(modelStr),
			Mode:          modeStr,
			Fresh:         true,
			NoReasoning:   noReason,
			InitialPrompt: strings.TrimSpace(in.Prompt),
		})
		if err != nil {
			return errJSON(err), "spawn FAILED: " + err.Error()
		}
		b, _ := json.Marshal(st)
		return string(b), fmt.Sprintf("spawned %s on %s (status=%s)", st.ID, mName, st.Status)

	case "steer", "queue":
		cp, target, err := c.agent(ctx, in.Machine, in.AgentID)
		if err != nil {
			return errJSON(err), act + " FAILED: " + err.Error()
		}
		mode := control.ModeSteer
		if act == "queue" {
			mode = control.ModeQueue
		}
		res, err := cp.Send(ctx, target, control.SendRequest{
			Prompt: strings.TrimSpace(in.Prompt),
			Mode:   mode,
		})
		if err != nil {
			return errJSON(err), fmt.Sprintf("%s FAILED: %s", act, err.Error())
		}
		b, _ := json.Marshal(res)
		return string(b), fmt.Sprintf("sent (%s) to %s", res.Mode, res.AgentID)

	case "interrupt":
		cp, target, err := c.agent(ctx, in.Machine, in.AgentID)
		if err == nil {
			err = cp.Interrupt(ctx, target)
		}
		if err != nil {
			return errJSON(err), "interrupt FAILED: " + err.Error()
		}
		return `{"ok":true}`, "interrupted " + target

	case "configure":
		cp, target, err := c.agent(ctx, in.Machine, in.AgentID)
		if err != nil {
			return errJSON(err), "configure FAILED: " + err.Error()
		}
		st, err := cp.Configure(ctx, target, control.ConfigPatch{
			Model:       in.Model,
			Mode:        in.Mode,
			NoReasoning: in.NoReasoning,
		})
		if err != nil {
			return errJSON(err), "configure FAILED: " + err.Error()
		}
		b, _ := json.Marshal(st)
		return string(b), fmt.Sprintf("configured %s", st.ID)

	case "stop":
		if strings.EqualFold(strings.TrimSpace(in.AgentID), "all") {
			return c.stopAll(ctx, in.Machine)
		}
		cp, target, err := c.agent(ctx, in.Machine, in.AgentID)
		if err == nil {
			err = cp.Stop(ctx, target)
		}
		if err != nil {
			return errJSON(err), "stop FAILED: " + err.Error()
		}
		b, _ := json.Marshal(map[string]any{"ok": true, "stopped": target})
		return string(b), "stopped " + target

	default:
		return `{"error":"unknown fleet_agents action"}`, "unknown fleet_agents action"
	}
}

// stopAll stops everyone on one machine, and says who still runs elsewhere, so
// "I stopped everything" is never said when it is not so.
func (c *Coordinator) stopAll(ctx context.Context, machine string) (string, string) {
	cp, name, err := c.machine(ctx, machine)
	if err == nil {
		err = cp.Stop(ctx, "all")
	}
	if err != nil {
		return errJSON(err), "stop FAILED: " + err.Error()
	}
	left := []string{}
	if all, err := c.overview(ctx, true); err == nil {
		for _, a := range all.Agents {
			if a.Status == control.StatusWorking {
				left = append(left, callIt(a))
			}
		}
	}
	b, _ := json.Marshal(map[string]any{"ok": true, "stopped": "all on " + name, "still_working_elsewhere": left})
	return string(b), "stopped all on " + name
}

func (c *Coordinator) execBoardCards(ctx context.Context, rawArgs string) (string, string) {
	var in struct {
		Action      string `json:"action"`
		OpenOnly    *bool  `json:"open_only"`
		CardID      string `json:"card_id"`
		Project     string `json:"project"`
		ReplyAction string `json:"reply_action"`
		ReplyText   string `json:"reply_text"`
	}
	if err := json.Unmarshal([]byte(rawArgs), &in); err != nil {
		return errJSON(err), "board_cards bad args"
	}
	switch strings.ToLower(strings.TrimSpace(in.Action)) {
	case "list":
		openOnly := true
		if in.OpenOnly != nil {
			openOnly = *in.OpenOnly
		}
		all, err := c.overview(ctx, openOnly)
		if err != nil {
			return errJSON(err), "list cards FAILED: " + err.Error()
		}
		b, _ := json.Marshal(all.Cards)
		return string(b), fmt.Sprintf("listed %d WorkCard(s)", len(all.Cards))

	case "reply":
		if c.Feedback == nil {
			return `{"error":"replies are unavailable"}`, "reply FAILED: unavailable"
		}
		got, err := c.Feedback.Say(ctx, feedback.Words{
			Text:    in.ReplyText,
			Action:  in.ReplyAction,
			CardID:  strings.TrimSpace(in.CardID),
			Project: strings.TrimSpace(in.Project),
		})
		if err != nil {
			return errJSON(err), "reply FAILED: " + err.Error()
		}
		b, _ := json.Marshal(got)
		return string(b), fmt.Sprintf("passed on the user's words about %q", got.Card.Headline)

	case "trust":
		f, ok := c.Feedback.(interface {
			Trust(context.Context) (feedback.Trust, error)
		})
		if !ok {
			return `{"error":"nobody counted"}`, "trust unavailable"
		}
		got, err := f.Trust(ctx)
		if err != nil {
			return errJSON(err), "trust FAILED: " + err.Error()
		}
		b, _ := json.Marshal(got)
		return string(b), fmt.Sprintf("%d of %d results told as done were not", got.Wrong, got.Done)

	default:
		return `{"error":"unknown board_cards action"}`, "unknown board_cards action"
	}
}

func (c *Coordinator) execCodeSessions(ctx context.Context, rawArgs string) (string, string) {
	var in struct {
		Action string `json:"action"`
		Target string `json:"target"`
		Prompt string `json:"prompt"`
		Driver string `json:"driver"`
	}
	if err := json.Unmarshal([]byte(rawArgs), &in); err != nil {
		return errJSON(err), "code_sessions bad args"
	}
	if c.Sessions == nil {
		return `{"error":"session bridge unavailable"}`, "code_sessions unavailable"
	}
	switch strings.ToLower(strings.TrimSpace(in.Action)) {
	case "list":
		list := c.Sessions.List(ctx)
		b, _ := json.Marshal(list)
		return string(b), fmt.Sprintf("discovered %d code session(s)/repos", len(list))

	case "inspect":
		info, err := c.Sessions.Inspect(ctx, in.Target)
		if err != nil {
			return errJSON(err), "inspect session FAILED: " + err.Error()
		}
		b, _ := json.Marshal(info)
		return string(b), fmt.Sprintf("inspected repo/session %q (branch=%s)", info.Project, info.Branch)

	case "message":
		out, err := c.Sessions.Message(ctx, in.Target, in.Prompt, in.Driver)
		if err != nil {
			return errJSON(err), "message session FAILED: " + err.Error()
		}
		return out, fmt.Sprintf("messaged session %q", in.Target)

	default:
		return `{"error":"unknown code_sessions action"}`, "unknown code_sessions action"
	}
}

func errJSON(err error) string {
	b, _ := json.Marshal(map[string]string{"error": err.Error()})
	return string(b)
}

func (c *Coordinator) execFleetCycles(ctx context.Context, rawArgs string) (string, string) {
	var in struct {
		Action          string `json:"action"`
		CycleID         string `json:"cycle_id"`
		Name            string `json:"name"`
		Project         string `json:"project"`
		Cwd             string `json:"cwd"`
		NewProject      bool   `json:"new_project"`
		Goal            string `json:"goal"`
		BuilderRunner   string `json:"builder_runner"`
		BuilderMachine  string `json:"builder_machine"`
		VerifierRunner  string `json:"verifier_runner"`
		VerifierMachine string `json:"verifier_machine"`
		MaxRounds       int    `json:"max_rounds"`
	}
	if err := json.Unmarshal([]byte(rawArgs), &in); err != nil {
		return errJSON(err), "fleet_cycles bad args"
	}
	if strings.EqualFold(strings.TrimSpace(in.Action), "start") && strings.TrimSpace(in.Cwd) == "" && in.BuilderMachine == in.VerifierMachine {
		at, dir, err := c.place(ctx, in.BuilderMachine, in.Project, in.NewProject)
		if err != nil {
			return errJSON(err), "start cycle FAILED: " + err.Error()
		}
		if in.Cwd = dir; at != "" {
			in.BuilderMachine, in.VerifierMachine = at, at
		}
	}
	if c.Cycles == nil {
		// Fall back to HTTP /v1/cycles on the local ControlPlane HTTPClient when
		// Voice runs in a separate process from axon env!
		if hc, ok := c.Local.(*control.HTTPClient); ok && hc != nil {
			return execFleetCyclesHTTP(ctx, hc.BaseURL, in.Action, in.CycleID, cycle.Spec{
				Name:      in.Name,
				Project:   in.Project,
				Cwd:       in.Cwd,
				Goal:      in.Goal,
				Builder:   cycle.StageRunner{Runner: in.BuilderRunner, Machine: in.BuilderMachine},
				Verifier:  cycle.StageRunner{Runner: in.VerifierRunner, Machine: in.VerifierMachine},
				MaxRounds: in.MaxRounds,
			})
		}
		return `{"error":"cycle engine unavailable"}`, "fleet_cycles unavailable"
	}
	switch strings.ToLower(strings.TrimSpace(in.Action)) {
	case "list":
		list := c.Cycles.List()
		b, _ := json.Marshal(list)
		return string(b), fmt.Sprintf("listed %d cycle(s)", len(list))
	case "start":
		st, err := c.Cycles.Start(ctx, cycle.Spec{
			Name:      in.Name,
			Project:   in.Project,
			Cwd:       in.Cwd,
			Goal:      in.Goal,
			Builder:   cycle.StageRunner{Runner: in.BuilderRunner, Machine: in.BuilderMachine},
			Verifier:  cycle.StageRunner{Runner: in.VerifierRunner, Machine: in.VerifierMachine},
			MaxRounds: in.MaxRounds,
		})
		if err != nil {
			return errJSON(err), "start cycle FAILED: " + err.Error()
		}
		b, _ := json.Marshal(st)
		return string(b), fmt.Sprintf("started cycle %s (%s -> %s)", st.ID, st.Builder.Runner, st.Verifier.Runner)
	case "stop":
		if err := c.Cycles.Stop(ctx, in.CycleID); err != nil {
			return errJSON(err), "stop cycle FAILED: " + err.Error()
		}
		return `{"ok":true}`, "stopped cycle " + in.CycleID
	default:
		return `{"error":"unknown fleet_cycles action"}`, "unknown fleet_cycles action"
	}
}
