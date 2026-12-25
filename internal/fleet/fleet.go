package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/feedback"
	"github.com/atakang7/axon/v2/internal/timers"
	"github.com/atakang7/axon/v2/internal/tool"
)

// PeerResolver maps a machine name (e.g. "zperson", "lab", "" for local) to its
// ControlPlane client.
type PeerResolver func(machine string) (control.ControlPlane, string)

// Coordinator exposes unified multi-machine Axon agent orchestration, /board
// WorkCard inspection & replies, and the Universal Code-Session Bridge.
type Coordinator struct {
	Local    control.ControlPlane
	Resolve  PeerResolver
	Sessions *SessionBridge
	// Elsewhere does a tool at another of the user's machines; false when that
	// is this one.
	Elsewhere func(ctx context.Context, machine, toolName, rawArgs string) (result, receipt string, there bool)
	// Feedback finds the result the user's words are about and passes them on.
	Feedback interface {
		Say(ctx context.Context, w feedback.Words) (feedback.Receipt, error)
	}
	terminals sync.Map // the terminals listed so far, by ID: where each one worked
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

// Agree passes on a plain yes to what the user was just asked, and returns what
// to tell them. Anything else needs thought, and gets false.
func (c *Coordinator) Agree(ctx context.Context, asked, said string) (string, bool) {
	if c.Feedback == nil || !control.PlainYes(said) {
		return "", false
	}
	got, err := c.Feedback.Say(ctx, feedback.Words{Text: said, Asked: asked, Heard: true})
	return got.Line, err == nil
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
func (c *Coordinator) Definitions() []tool.Def {
	return []tool.Def{
		{
			Name:        "fleet_agents",
			Description: "Everything under way for the user, on all their machines: coding workers and timers. list, machines (which of their computers are on, which one this is, and what each does), remind (a timer or reminder), spawn (for multi-file engineering/coding builds; if its machine is off it waits, status waiting, and starts when that is back; if somebody works in that project already it waits its turn, see current_step), move (what waits for its time, a reminder or work, to another time: at or seconds from now, neither for now after all), steer (immediate <1ms interrupt & pivot), queue, interrupt, configure live mid-run, or stop (a worker or a timer).",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action":       map[string]any{"type": "string", "enum": []string{"list", "machines", "remind", "spawn", "move", "steer", "queue", "interrupt", "configure", "stop"}},
					"agent_id":     map[string]any{"type": "string", "description": "Worker name, project or ID as listed. Leave out when the user names none: the one that is working is meant. For stop also a timer's name or ID, or 'timers' for all of them. A stop or interrupt that waits for a computer that is off is listed too: stop its ID if they want the work to go on after all. 'all' for stop only if they said everything: it stops the workers on every machine, unless one is named, and leaves timers"},
					"name":         map[string]any{"type": "string", "description": "Short worker name on spawn (e.g. 'vlog', 'dad-music'), or what remind is for (e.g. 'pasta')"},
					"seconds":      map[string]any{"type": "integer", "description": "For remind and move: how long from now (600 for 10 minutes). For spawn only if they want it done later (in an hour): how long until it starts. When they name a time or a day, give at instead"},
					"at":           map[string]any{"type": "string", "description": "Instead of seconds, when they name a time (at 9, tonight, tomorrow morning): the user's clock as 24-hour HH:MM for the next time it is that late, or YYYY-MM-DD HH:MM for another day. Don't count it out yourself"},
					"every":        map[string]any{"type": "string", "description": "With seconds or at, on remind and spawn, only if they want it again and again: " + timers.Often + ". Every morning is day, every Monday is week, the first of the month is month; seconds or at is then the first time. Several days or times (Monday and Thursday, 9 and 21) are one call each"},
					"runner":       map[string]any{"type": "string", "description": "Which coding agent, by the name the user gave it. Only if the user named one. Otherwise leave it out: Axon picks by what each has done so far"},
					"want":         map[string]any{"type": "string", "enum": []string{"fast", "cheap"}, "description": "On spawn, only if the user said they want it quick or cheap"},
					"machine":      map[string]any{"type": "string", "description": "Target machine name (e.g. 'zperson', 'lab'; only if the user named one, or what they mean is on it)"},
					"project":      map[string]any{"type": "string", "description": "Project name or folder path"},
					"new_project":  map[string]any{"type": "boolean", "description": "Set true on spawn when they want something that does not exist yet: it gets its own folder, named by project"},
					"cwd":          map[string]any{"type": "string", "description": "Explicit working directory path. Leave out when project names it: it is found on whichever machine has it"},
					"prompt":       map[string]any{"type": "string", "description": "Detailed engineering instruction for spawn/steer/queue"},
					"just_look":    map[string]any{"type": "boolean", "description": "On spawn/steer/queue, true when they only ask something about a project (how does it work, why is it slow, what is left) and want nothing changed. It is answered at once, also while somebody works there, and can't change anything. Leave it out as soon as they want something done"},
					"checked_by":   map[string]any{"type": "string", "description": "On spawn: a second coding agent checks the work and sends it back until it is right. Use it when they want it checked, verified or perfect. Say 'anyone', and Axon picks who; a name only if the user named one for this"},
					"checked_on":   map[string]any{"type": "string", "description": "Machine for checked_by, only if the user named another one for it"},
					"max_rounds":   map[string]any{"type": "integer", "description": "How often checked_by may send it back (default 3)"},
					"model":        map[string]any{"type": "string", "description": "Optional real model ID override"},
					"mode":         map[string]any{"type": "string", "enum": []string{"default", "agile"}},
					"no_reasoning": map[string]any{"type": "boolean", "description": "Disable reasoning tokens for faster execution"},
				},
				"required": []string{"action"},
			},
		},
		{
			Name:        "board_cards",
			Description: "Finished work: list the open results, pass on what the user says about one (action=reply), or see how often \"done\" turned out to be wrong and how good, quick and dear each coding agent has been (action=trust). Reply finds the right result by itself: the one they are looking at or heard about last.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action":       map[string]any{"type": "string", "enum": []string{"list", "reply", "trust"}},
					"open_only":    map[string]any{"type": "boolean", "description": "Default true: only list unresolved WorkCards"},
					"card_id":      map[string]any{"type": "string", "description": "Only for action=reply on a result you just listed. Leave out for \"this\", \"that\" or \"it\""},
					"project":      map[string]any{"type": "string", "description": "Project the user named for action=reply"},
					"reply_action": map[string]any{"type": "string", "enum": []string{"approve", "revise", "stop", "undo", "undo_anyway", "redo", "redo_anyway"}, "description": "undo takes back exactly what that result changed. redo brings an undone result back exactly as it was. undo_anyway and redo_anyway only after the user heard that later changes are lost and agreed. For several results (\"undo both\", \"undo the last two\") make one call with those words as reply_text and no card_id"},
					"reply_text":   map[string]any{"type": "string", "description": "The user's own words about the result"},
				},
				"required": []string{"action"},
			},
		},
		{
			Name:        "code_sessions",
			Description: "Discover, inspect (git status/diff/recent commits), or message other live coding sessions & active repositories on all their machines (open Axon terminals, git worktrees). A message for a project with no open Axon terminal becomes work for a coding worker there, and its result comes back like any other.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action": map[string]any{"type": "string", "enum": []string{"list", "inspect", "message"}},
					"target": map[string]any{"type": "string", "description": "Session ID as listed (e.g. 'tui-1234', 'lab:tui-1234'), project name (e.g. 'vlog', 'axon'), or folder path"},
					"prompt": map[string]any{"type": "string", "description": "Message or coding instruction for action=message"},
				},
				"required": []string{"action"},
			},
		},
	}
}

// CanHandle reports whether toolName belongs to Coordinator.
func (c *Coordinator) CanHandle(toolName string) bool {
	switch toolName {
	case "fleet_agents", "board_cards", "code_sessions":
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
		Want        string  `json:"want"`
		Machine     string  `json:"machine"`
		Project     string  `json:"project"`
		Cwd         string  `json:"cwd"`
		Prompt      string  `json:"prompt"`
		Model       *string `json:"model"`
		Mode        *string `json:"mode"`
		NoReasoning *bool   `json:"no_reasoning"`
		NewProject  bool    `json:"new_project"`
		CheckedBy   string  `json:"checked_by"`
		JustLook    bool    `json:"just_look"`
		CheckedOn   string  `json:"checked_on"`
		MaxRounds   int     `json:"max_rounds"`
		Seconds     int     `json:"seconds"`
		At          string  `json:"at"`
		Every       string  `json:"every"`
	}
	if err := json.Unmarshal([]byte(rawArgs), &in); err != nil {
		return errJSON(err), "fleet_agents bad args"
	}
	in.Machine = c.called(ctx, in.Machine)
	act := strings.ToLower(strings.TrimSpace(in.Action))
	if in.At != "" {
		left, err := timers.Until(in.At, time.Now(), in.Every)
		if err != nil {
			return errJSON(err), act + " FAILED: " + err.Error()
		}
		in.Seconds = left
	}
	switch act {
	case "list":
		all, err := c.overview(ctx, true)
		if err != nil {
			return errJSON(err), "fleet list FAILED: " + err.Error()
		}
		list := []any{}
		for _, a := range all.Agents {
			if in.Machine == "" || strings.EqualFold(in.Machine, "local") || strings.EqualFold(machineOf(a), in.Machine) {
				list = append(list, brief(a))
			}
		}
		b, _ := json.Marshal(list)
		return string(b), fmt.Sprintf("listed %d under way", len(list))

	case "machines":
		all, err := c.overview(ctx, true)
		if err != nil {
			return errJSON(err), "machines FAILED: " + err.Error()
		}
		type machine struct {
			Name string   `json:"name"`
			This bool     `json:"this_one,omitempty"`
			OS   string   `json:"os,omitempty"`
			Does []string `json:"does,omitempty"`
			Work []string `json:"under_way,omitempty"`
		}
		on := []machine{}
		for _, p := range all.Peers {
			if !p.Online {
				continue
			}
			m := machine{Name: p.Name, This: p.Local, OS: p.OS, Does: p.Does}
			for _, a := range all.Agents {
				if a.Kind != control.KindTimer && a.Kind != control.KindLater && strings.EqualFold(machineOf(a), p.Name) {
					m.Work = append(m.Work, callIt(a))
				}
			}
			on = append(on, m)
		}
		b, _ := json.Marshal(map[string]any{"on": on, "note": "any other computer of theirs is off, asleep or without Axon"})
		return string(b), fmt.Sprintf("%d computer(s) on", len(on))

	case "remind":
		if c.Local == nil {
			return `{"error":"Axon is not running in the background on this computer"}`, "remind FAILED: no daemon"
		}
		t, err := c.Local.Spawn(ctx, control.SpawnSpec{Kind: control.KindTimer, Name: in.Name, Seconds: in.Seconds, Every: in.Every})
		if err == nil && (t.Kind != control.KindTimer || (t.Every == "") != (in.Every == "")) {
			_ = c.Local.Stop(ctx, t.ID)
			err = errors.New("no timer was set: the Axon running in the background is an older one")
		}
		if err != nil {
			return errJSON(err), "remind FAILED: " + err.Error()
		}
		b, _ := json.Marshal(t)
		return string(b), fmt.Sprintf("set timer %q: %s", t.Name, t.CurrentStep)

	case "spawn":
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
		var check *control.Check
		if in.CheckedBy != "" || in.CheckedOn != "" {
			check = &control.Check{Runner: named(in.CheckedBy), Machine: strings.TrimSpace(in.CheckedOn), Rounds: in.MaxRounds}
		}
		spec := control.SpawnSpec{
			Check:         check,
			Seconds:       in.Seconds,
			Every:         in.Every,
			Name:          name,
			Runner:        named(in.Runner),
			Want:          in.Want,
			Machine:       strings.TrimSpace(in.Machine),
			Cwd:           strings.TrimSpace(in.Cwd),
			Project:       strings.TrimSpace(in.Project),
			Model:         control.NormalizeModel(modelStr),
			Mode:          modeStr,
			Fresh:         true,
			NoReasoning:   noReason,
			Look:          in.JustLook,
			InitialPrompt: strings.TrimSpace(in.Prompt),
		}
		st, mName, err := c.spawn(ctx, spec, in.NewProject)
		if err != nil {
			return errJSON(err), "spawn FAILED: " + err.Error()
		}
		b, _ := json.Marshal(st)
		if st.Kind == control.KindLater {
			return string(b), fmt.Sprintf("nothing runs yet: %s %s", st.Name, st.CurrentStep)
		}
		return string(b), fmt.Sprintf("spawned %s on %s (status=%s)", st.ID, mName, st.Status)

	case "steer", "queue":
		cp, target, err := c.agent(ctx, in.Machine, in.AgentID, true)
		words := control.SpawnSpec{Key: control.NewKey(), Tell: control.SendMode(act), InitialPrompt: strings.TrimSpace(in.Prompt), Look: in.JustLook}
		wait := func(who string) (string, string, bool) {
			kept, ok := c.whenBack(ctx, words, in.Machine, who)
			b, _ := json.Marshal(kept)
			return string(b), fmt.Sprintf("nobody was told yet: %s %s", kept.Name, kept.CurrentStep), ok
		}
		var none *nobody
		if errors.As(err, &none) && strings.TrimSpace(in.Prompt) != "" {
			// Whoever worked there is gone; the wish is still about what they made.
			if card, ok := c.lastOf(ctx, in.Machine, in.AgentID); ok && !in.JustLook {
				got, err := c.Feedback.Say(ctx, feedback.Words{Text: in.Prompt, CardID: card.ID, Machine: card.Machine, Heard: true})
				if err != nil {
					return errJSON(err), act + " FAILED: " + err.Error()
				}
				b, _ := json.Marshal(got)
				return string(b), passedOn(got)
			}
			// They may be on a machine that is off: the words wait for it.
			if out, receipt, ok := wait(in.AgentID); ok {
				return out, receipt
			}
			// Without a result it is new work in the project.
			if _, dir, _ := c.place(ctx, in.Machine, strings.TrimSpace(in.AgentID), false); dir != "" {
				b, _ := json.Marshal(map[string]any{"action": "spawn", "machine": in.Machine, "project": in.AgentID, "prompt": in.Prompt, "just_look": in.JustLook})
				return c.execFleetAgents(ctx, string(b))
			}
		}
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
			Look:   in.JustLook,
			Key:    words.Key, // the answer can get lost after they are heard
		})
		if control.Unanswered(err) { // it went off just now
			if out, receipt, ok := wait(target); ok {
				return out, receipt
			}
		}
		if err != nil {
			return errJSON(err), fmt.Sprintf("%s FAILED: %s", act, err.Error())
		}
		b, _ := json.Marshal(res)
		return string(b), fmt.Sprintf("sent (%s) to %s", res.Mode, res.AgentID)

	case "interrupt":
		cp, target, err := c.agent(ctx, in.Machine, in.AgentID, false)
		if err == nil {
			err = cp.Interrupt(ctx, target)
		}
		if err != nil {
			if out, receipt, ok := c.endLater(ctx, control.EndTurn, in.Machine, in.AgentID); ok {
				return out, receipt
			}
			return errJSON(err), "interrupt FAILED: " + err.Error()
		}
		return `{"ok":true}`, "interrupted " + target

	case "move":
		return c.move(ctx, in.Machine, in.AgentID, in.Seconds)

	case "configure":
		cp, target, err := c.agent(ctx, in.Machine, in.AgentID, false)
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
		cp, target, err := c.agent(ctx, in.Machine, in.AgentID, false)
		if err == nil {
			err = cp.Stop(ctx, target)
		} else if names := c.stopTimers(ctx, in.AgentID); names != "" {
			target, err = "timer "+names, nil
		}
		if err != nil {
			if out, receipt, ok := c.endLater(ctx, control.EndStop, in.Machine, in.AgentID); ok {
				return out, receipt
			}
			return errJSON(err), "stop FAILED: " + err.Error()
		}
		b, _ := json.Marshal(map[string]any{"ok": true, "stopped": target})
		return string(b), "stopped " + target

	default:
		return `{"error":"unknown fleet_agents action"}`, "unknown fleet_agents action"
	}
}

// endLater has work on a machine that is off end when it is back.
func (c *Coordinator) endLater(ctx context.Context, how, machine, said string) (string, string, bool) {
	kept, ok := c.whenBack(ctx, control.SpawnSpec{End: how}, machine, said)
	if !ok {
		return "", "", false
	}
	b, _ := json.Marshal(map[string]any{"ok": true, "nothing_ended_yet": kept.CurrentStep, "to_take_it_back": "stop " + kept.ID})
	return string(b), fmt.Sprintf("kept: %s", kept.CurrentStep), true
}

// whenBack keeps what is wanted of who works on a machine that is off until it
// is back: the wish is not lost because a computer sleeps. It is false when
// nothing is off.
func (c *Coordinator) whenBack(ctx context.Context, spec control.SpawnSpec, machine, said string) (kept control.AgentState, ok bool) {
	machine, said = strings.TrimSpace(machine), strings.TrimSpace(said)
	if c.Local == nil || machine == "" && said == "" {
		return kept, false
	}
	if on, _, ok := strings.Cut(said, ":"); ok && machine == "" { // an agent's ID
		machine = on
	}
	var err error
	if machine != "" {
		var cp control.ControlPlane
		if cp, _, err = c.machine(ctx, machine); err == nil {
			_, err = cp.List(ctx)
		}
	} else {
		_, _, err = c.place(ctx, "", said, false)
	}
	var gone *notThere
	if !errors.As(err, &gone) && !control.Unanswered(err) {
		return kept, false
	}
	spec.Kind, spec.Machine, spec.Project = control.KindLater, machine, said
	kept, err = c.Local.Spawn(ctx, spec)
	return kept, err == nil && kept.Kind == control.KindLater
}

// stopAll stops everyone: on the machine the user named, or wherever somebody
// works. It says who still runs, so "I stopped everything" is never said when
// it is not so.
func (c *Coordinator) stopAll(ctx context.Context, machine string) (string, string) {
	cp, name, err := c.machine(ctx, machine)
	if err != nil {
		if out, receipt, ok := c.endLater(ctx, control.EndStop, machine, ""); ok {
			return out, receipt
		}
		return errJSON(err), "stop FAILED: " + err.Error()
	}
	planes, away := map[string]control.ControlPlane{name: cp}, []string{}
	if all, err := c.overview(ctx, true); err == nil && strings.TrimSpace(machine) == "" && c.Resolve != nil {
		for _, p := range all.Peers {
			if p.Local {
				continue
			}
			if there, got := c.Resolve(p.Name); p.Online && there != nil && strings.EqualFold(got, p.Name) {
				planes[got] = there
			} else {
				away = append(away, p.Name)
			}
		}
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	var failed []error
	stopped := []string{}
	for on, there := range planes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := there.Stop(ctx, "all")
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				failed, away = append(failed, fmt.Errorf("%s: %w", on, err)), append(away, on)
				return
			}
			stopped = append(stopped, on)
		}()
	}
	wg.Wait()
	if len(stopped) == 0 {
		if out, receipt, ok := c.endLater(ctx, control.EndStop, machine, ""); ok {
			return out, receipt
		}
		err := errors.Join(failed...)
		return errJSON(err), "stop FAILED: " + err.Error()
	}
	sort.Strings(stopped)
	sort.Strings(away)
	waits := []string{}
	away = slices.DeleteFunc(away, func(on string) bool {
		_, _, ok := c.endLater(ctx, control.EndStop, on, "")
		if ok {
			waits = append(waits, on)
		}
		return ok
	})
	left, ringing := []string{}, []string{}
	if all, err := c.overview(ctx, true); err == nil {
		for _, a := range all.Agents {
			if a.Status == control.StatusWorking {
				left = append(left, callIt(a))
			}
			if a.Kind == control.KindTimer {
				ringing = append(ringing, a.Name)
			}
		}
	}
	b, _ := json.Marshal(map[string]any{"ok": true, "stopped_all_on": stopped, "not_reached": away, "off_now_stopped_when_back": waits, "still_working": left, "timers_still_running": ringing})
	return string(b), "stopped all on " + strings.Join(stopped, ", ")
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
			Heard:   true,
		})
		if err != nil {
			return errJSON(err), "reply FAILED: " + err.Error()
		}
		b, _ := json.Marshal(got)
		return string(b), passedOn(got)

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
		var workers []control.Standing
		if rec, ok := c.Local.(interface {
			Record(context.Context, string) ([]control.Standing, error)
		}); ok {
			workers, _ = rec.Record(ctx, "")
		}
		b, _ := json.Marshal(struct {
			feedback.Trust
			Workers []control.Standing `json:"workers,omitempty"`
		}{got, workers})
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
	}
	if err := json.Unmarshal([]byte(rawArgs), &in); err != nil {
		return errJSON(err), "code_sessions bad args"
	}
	if c.Sessions == nil {
		return `{"error":"session bridge unavailable"}`, "code_sessions unavailable"
	}
	act := strings.ToLower(strings.TrimSpace(in.Action))
	in.Target = strings.TrimSpace(in.Target)
	if act == "message" && strings.TrimSpace(in.Prompt) != "" {
		return c.tell(ctx, in.Target, in.Prompt)
	}
	if act == "inspect" {
		for _, o := range c.others(ctx) {
			if name, target, ok := strings.Cut(in.Target, ":"); ok && control.SameName(name, o.machine) {
				result, receipt, _ := o.do(ctx, act, target, "")
				return result, receipt
			}
		}
	}
	switch act {
	case "list":
		list := c.sessions(ctx)
		b, _ := json.Marshal(list)
		return string(b), fmt.Sprintf("discovered %d code session(s)/repos", len(list))

	case "inspect":
		info, err := c.Sessions.Inspect(ctx, in.Target)
		if err != nil {
			for _, o := range c.others(ctx) {
				if result, receipt, ok := o.do(ctx, act, in.Target, ""); ok {
					return result, receipt
				}
			}
			return errJSON(err), "inspect session FAILED: " + err.Error()
		}
		b, _ := json.Marshal(info)
		return string(b), fmt.Sprintf("inspected repo/session %q (branch=%s)", info.Project, info.Branch)

	case "message":
		return `{"error":"prompt is required"}`, "message session FAILED: nothing to say"

	default:
		return `{"error":"unknown code_sessions action"}`, "unknown code_sessions action"
	}
}

func passedOn(got feedback.Receipt) string {
	if got.Waiting {
		return fmt.Sprintf("the user's words about %q wait. Tell them: %s", got.Card.Headline, got.Line)
	}
	return fmt.Sprintf("passed on the user's words about %q", got.Card.Headline)
}

func errJSON(err error) string {
	b, _ := json.Marshal(map[string]string{"error": err.Error()})
	return string(b)
}

// named is the runner that was asked for, or "" when any will do.
func named(runner string) string {
	switch r := strings.ToLower(strings.TrimSpace(runner)); r {
	case "any", "anyone", "anybody", "someone", "somebody", "another", "auto", "default", "yes", "true":
		return ""
	default:
		return r
	}
}
