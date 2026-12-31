// Package voice is the assistant behind `axon voice`: the brain that answers and
// acts, and its memory of the conversation.
package brain

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/env/fleet"
	"github.com/atakang7/axon/v2/voice/desk"
	"github.com/atakang7/axon/v2/voice/persona"
)

// StreamModel is the narrow streaming LLM port used by Brain.
// Whenever the model streams spoken assistant text (with 0 tool calls on that
// round), it delivers raw token deltas to onTextDelta in real time so
// SentenceTTSPipeline can synthesize Clause 1 while Clause 2 is still generating.
type StreamModel interface {
	StreamComplete(ctx context.Context, messages []ChatMessage, tools []ToolSpec, onTextDelta func(delta string)) (ChatMessage, error)
}

// Brain is the distilled, specialized Axon Voice personal assistant.
// It composes four strictly decoupled domains through narrow interfaces:
//   - CompanionMemory + Persona (exact voice, tone, emotional wave, hot window)
//   - persona.Engine            (evergreen UserDossier, EpisodicJournal, ProjectMap)
//   - desk.Toolset              (direct PC audio/WASAPI peak, windows, Chrome media, vision, timers, web)
//   - fleet.Coordinator         (multi-machine Axon workers, /board WorkCards, external code sessions)
type Brain struct {
	Model   StreamModel
	Memory  *CompanionMemory
	Persona *persona.Engine
	Desk    *desk.Toolset
	Fleet   *fleet.Coordinator

	StylePrompt func(VoicePrefs) string
	GetPrefs    func() VoicePrefs
	SavePrefs   func(VoicePrefs)
	OnFoldReady func() // optional hook to kick async memory folding
}

const operatorGuidance = `[How You Operate as Their Distilled Personal Assistant]
- OUTPUT PLAIN SPOKEN VOICE ONLY: Speak directly in natural spoken sentences. Save vocal tags ([chuckles], [sighs], [softly]) strictly for genuinely emotional or funny moments — never put [pause], [breath], or [softly] on practical tasks, status checks, or normal answers. NEVER wrap your speech in JSON or markdown code blocks.
- DO FAST TASKS YOURSELF (0.2s–5s): You have your own hands and eyes on this PC.
  * Music, volume, media, checking if sound is actually playing -> call pc_audio and/or browser_act directly, and check is_playing_audio / paused so you KNOW it's really playing before saying so.
  * Opening apps/URLs, focusing/closing windows, clipboard, timers ("chill for 10 minutes" -> pc_check set_timer) -> call pc_apps / pc_check directly.
  * Checking what's on screen -> call inspect_visual.
  * Answering technical/research questions (TV bootloaders, Linux, docs, facts) -> call web_lookup directly instead of spawning a coding worker.
- KNOW THEM DEEPLY: Whenever you learn or refine a durable detail about them (identity, preferences, family/people, devices, rituals, active goals), call update_dossier immediately. Use recall_memory to search past conversations.
- DELEGATE HEAVY CODING (>15s multi-file builds/refactors): Use fleet_agents (spawn / steer / queue / configure / stop), board_cards (their finished work: when they react to a result, pass on their words with action=reply, no questions first), and code_sessions (inspect or message other repos, interactive Axon TUIs, Claude Code, Codex).
- NEVER CLAIM AN ACTION YOU DIDN'T EXECUTE: Only say you started, changed, played, or stopped something after its tool call returned.`

var (
	brainFakeClaimRe  = regexp.MustCompile(`(?i)\b(spawned|spun up|started|launched|created|fired up|kicked off)\b[^.!?]{0,40}\b(agent|worker)\b`)
	actionTagLineRe   = regexp.MustCompile(`(?im)^\s*\[ACTION[^\]]*\][^\n]*\n?`)
	inlineActionTagRe = regexp.MustCompile(`(?i)\[ACTION[^\]]*\]`)
)

func stripActionTags(s string) string {
	s = actionTagLineRe.ReplaceAllString(s, "")
	s = inlineActionTagRe.ReplaceAllString(s, "")
	return strings.TrimSpace(s)
}

// Tools assembles the complete native tool suite across Persona, Desk, Fleet, and Prefs.
func (b *Brain) Tools() []ToolSpec {
	mk := func(name, desc string, params map[string]any) ToolSpec {
		var t ToolSpec
		t.Type = "function"
		t.Function.Name = name
		t.Function.Description = desc
		t.Function.Parameters = params
		return t
	}
	var out []ToolSpec

	// 1. Personal Knowledge Tools (internal/persona)
	out = append(out,
		mk("update_dossier", "Save or update an evergreen personal fact about the user (never evicted).", map[string]any{
			"type": "object",
			"properties": map[string]any{
				"category": map[string]any{"type": "string", "enum": []string{"identity", "people", "devices_and_rituals", "preferences_and_rules", "emotional_care", "active_arcs"}},
				"key":      map[string]any{"type": "string", "description": "Short snake_case key (e.g. 'chill_music', 'tv_setup', 'final_exam')"},
				"value":    map[string]any{"type": "string", "description": "Clear, concise fact or preference (empty string with remove=true to delete)"},
				"remove":   map[string]any{"type": "boolean", "description": "Set true to delete a completed active_arc or outdated key"},
			},
			"required": []string{"category", "key"},
		}),
		mk("recall_memory", "Search long-term episodic conversation history and discovered local projects.", map[string]any{
			"type": "object",
			"properties": map[string]any{
				"query":            map[string]any{"type": "string", "description": "Keywords or topic to recall"},
				"include_projects": map[string]any{"type": "boolean", "description": "Also return full list of local ~/projects repositories"},
			},
		}),
	)

	// 2. Direct PC, Audio, Browser, Vision, Timer & Web Tools (internal/desk)
	if b.Desk != nil {
		for _, d := range b.Desk.Definitions() {
			out = append(out, mk(d.Name, d.Description, d.Parameters))
		}
	}

	// 3. Fleet Workers, /board WorkCards & Code Sessions (internal/fleet)
	if b.Fleet != nil {
		for _, f := range b.Fleet.Definitions() {
			out = append(out, mk(f.Name, f.Description, f.Parameters))
		}
	}

	// 4. Companion Preferences (mute/unmute notifications, pin/reset vibe style)
	out = append(out, mk("voice_prefs", "Mute/unmute proactive agent alerts or pin/reset your spoken vibe style.", map[string]any{
		"type": "object",
		"properties": map[string]any{
			"mute":  map[string]any{"type": "boolean"},
			"style": map[string]any{"type": "string", "description": "Pinned style (e.g. 'flirty', 'playful') or 'default' to reset"},
		},
	}))

	return out
}

// HandleStream executes a full agentic voice turn:
//   - Pure conversation (0 tool calls): streams tokens directly into onToken as
//     they arrive from the LLM so TTS begins on Sentence 1 immediately.
//   - Action/inspection turns (1+ tool calls): executes real tools across
//     Persona/Desk/Fleet, feeds verified results back, and streams the grounded
//     spoken answer into onToken.
func (b *Brain) HandleStream(ctx context.Context, said string, onToken func(delta string), onTool func(toolName string)) (TurnResult, error) {
	said = strings.TrimSpace(said)
	if said == "" {
		return TurnResult{}, nil
	}

	now := time.Now()
	msgs := []ChatMessage{{Role: "system", Content: b.systemPrompt(ctx, now)}}
	if b.Memory != nil {
		msgs = append(msgs, b.recentMessages()...)
		b.Memory.Record(now, "User", said)
	}
	msgs = append(msgs, ChatMessage{Role: "user", Content: said})

	t := &spokenTurn{brain: b, msgs: msgs, onToken: onToken, onTool: onTool}
	if err := t.run(ctx); err != nil {
		return t.res, err
	}
	res := t.res
	res.Spoken = strings.TrimSpace(t.spoken.String())

	// Zero-lie safety net: if 0 tools ran, block unexecuted worker spawn hallucinations.
	if len(res.ToolsUsed) == 0 && brainFakeClaimRe.MatchString(res.Spoken) {
		res.Spoken = "Hold on — I didn't actually launch a worker yet. Tell me what you want it to build and I'll spin it up for real."
	}
	b.remember(res)
	if b.OnFoldReady != nil {
		b.OnFoldReady()
	}
	return res, nil
}

// systemPrompt joins the style, the operator rules and everything the brain
// knows right now.
func (b *Brain) systemPrompt(ctx context.Context, now time.Time) string {
	prefs := VoicePrefs{}
	if b.GetPrefs != nil {
		prefs = b.GetPrefs()
	}
	var sys strings.Builder
	if b.StylePrompt != nil {
		sys.WriteString(b.StylePrompt(prefs))
	}
	sys.WriteString("\n\n")
	sys.WriteString(operatorGuidance)
	sys.WriteString("\n\n")

	if b.Persona != nil {
		sys.WriteString(b.Persona.FormatKnowledgeBlock())
	}
	if b.Memory != nil {
		sys.WriteString(b.Memory.FormatContext(now))
	}
	if prefs.NotificationsMuted {
		sys.WriteString("Notifications: muted\n")
	} else {
		sys.WriteString("Notifications: on\n")
	}
	if b.Fleet != nil {
		if card, ok := b.Fleet.FocusedCard(ctx); ok {
			fmt.Fprintf(&sys, "The user is looking at this WorkCard right now: %s on %s, project %s: %s. \"This\", \"that\" and \"it\" about work mean this card; answer it with board_cards action=reply and no card_id.\n",
				card.ID, card.Machine, card.Project, card.Headline)
		}
	}
	return sys.String()
}

// recentMessages is the remembered conversation as chat messages. It leaves out
// "[ACTION EXECUTED]" receipts: shown as assistant speech, they teach the model
// to write them in plain text instead of making real tool calls.
func (b *Brain) recentMessages() []ChatMessage {
	var msgs []ChatMessage
	for _, t := range b.Memory.RecentTurns() {
		if t.Speaker == "Axon" || strings.HasPrefix(strings.TrimSpace(t.Text), "[ACTION") {
			continue
		}
		text := stripActionTags(t.Text)
		if text == "" {
			continue
		}
		role := "assistant"
		if t.Speaker == "User" {
			role = "user"
		}
		msgs = append(msgs, ChatMessage{Role: role, Content: text})
	}
	return msgs
}

// remember records what the turn did and said, and moves the mood with it.
func (b *Brain) remember(res TurnResult) {
	if b.Memory == nil {
		return
	}
	if len(res.Receipts) > 0 {
		b.Memory.Record(time.Now(), "Axon", "[ACTION EXECUTED] "+strings.Join(res.Receipts, "; "))
	}
	if res.Spoken == "" {
		return
	}
	mood, energy := inferOrganicMood(res.Spoken)
	if mood == "" || len(res.ToolsUsed) > 0 {
		b.Memory.CoolMood(time.Now())
	} else {
		b.Memory.UpdateMood(time.Now(), mood, energy, 0)
	}
	b.Memory.Record(time.Now(), "Axon Voice", res.Spoken)
}

// maxRounds caps the model calls in one spoken turn.
const maxRounds = 6

// spokenTurn is one utterance being answered: model rounds and the tools they call.
type spokenTurn struct {
	brain    *Brain
	msgs     []ChatMessage
	onToken  func(delta string)
	onTool   func(toolName string)
	res      TurnResult
	spoken   strings.Builder
	repaired bool // the one correction for a narrated action was used
}

func (t *spokenTurn) run(ctx context.Context) error {
	tools := t.brain.Tools()
	for range maxRounds {
		gate := &speechGate{out: t.say}
		reply, err := t.brain.Model.StreamComplete(ctx, t.msgs, tools, gate.write)
		if err != nil {
			return err
		}
		gate.flush()
		if reply.Content == "" {
			reply.Content = gate.text.String()
		}
		if t.repairFakeAction(reply) {
			continue
		}

		reply.Content = stripActionTags(reply.Content)
		t.msgs = append(t.msgs, reply)
		spoken := strings.TrimSpace(reply.Content)
		t.addSpoken(spoken)

		if len(reply.ToolCalls) == 0 {
			if spoken != "" && (gate.text.Len() == 0 || gate.fake) {
				t.say(reply.Content) // none of it was streamed out yet
			}
			return nil
		}
		if spoken != "" {
			t.say(" ")
		}
		t.runTools(ctx, reply.ToolCalls)
	}
	return nil
}

func (t *spokenTurn) say(delta string) {
	if delta != "" && t.onToken != nil {
		t.onToken(delta)
	}
}

func (t *spokenTurn) addSpoken(s string) {
	if s == "" {
		return
	}
	if t.spoken.Len() > 0 {
		t.spoken.WriteByte(' ')
	}
	t.spoken.WriteString(s)
}

// repairFakeAction asks once for a real tool call when the model only narrated
// "[ACTION ...]" in text.
func (t *spokenTurn) repairFakeAction(reply ChatMessage) bool {
	if len(reply.ToolCalls) > 0 || t.repaired || !inlineActionTagRe.MatchString(reply.Content) {
		return false
	}
	t.repaired = true
	t.msgs = append(t.msgs, reply, ChatMessage{
		Role:    "user",
		Content: "[SYSTEM CORRECTION: You wrote [ACTION ...] in text instead of invoking a real function tool. Nothing actually ran. Call the real tool function now, then answer naturally without writing [ACTION ...].]",
	})
	return true
}

func (t *spokenTurn) runTools(ctx context.Context, calls []ToolCall) {
	for _, tc := range calls {
		t.res.ToolsUsed = append(t.res.ToolsUsed, tc.Function.Name)
		if t.onTool != nil {
			t.onTool(tc.Function.Name)
		}
		out, receipt := t.brain.execTool(ctx, tc.Function.Name, tc.Function.Arguments)
		if receipt != "" {
			t.res.Receipts = append(t.res.Receipts, receipt)
		}
		t.msgs = append(t.msgs, ChatMessage{Role: "tool", ToolCallID: tc.ID, Content: out})
	}
	if t.onTool != nil {
		t.onTool("")
	}
}

// speechGate passes one round's streamed text on to be spoken. It holds the
// first characters back until they cannot be a fake "[ACTION ...]" receipt; a
// fake one is never spoken.
type speechGate struct {
	out  func(delta string)
	text strings.Builder // everything the model streamed
	held strings.Builder
	open bool
	fake bool
}

func (g *speechGate) write(delta string) {
	if delta == "" {
		return
	}
	g.text.WriteString(delta)
	if g.fake {
		return
	}
	if g.open {
		g.out(delta)
		return
	}
	g.held.WriteString(delta)
	start := strings.ToUpper(strings.TrimLeft(g.held.String(), " \t\r\n"))
	if strings.HasPrefix(start, "[ACTION") {
		g.fake = true
		return
	}
	if len(start) >= 10 || (start != "" && !strings.HasPrefix("[ACTION", start)) {
		g.open = true
		g.out(g.held.String())
	}
}

// flush lets out a reply too short to have opened the gate.
func (g *speechGate) flush() {
	if !g.open && !g.fake {
		g.out(g.held.String())
	}
}

func (b *Brain) execTool(ctx context.Context, name, rawArgs string) (string, string) {
	switch name {
	case "update_dossier":
		var in struct {
			Category string `json:"category"`
			Key      string `json:"key"`
			Value    string `json:"value"`
			Remove   bool   `json:"remove"`
		}
		if err := json.Unmarshal([]byte(rawArgs), &in); err != nil {
			return errJSON(err), "update_dossier bad args"
		}
		if b.Persona == nil || b.Persona.Dossier == nil {
			return `{"error":"dossier unavailable"}`, "update_dossier unavailable"
		}
		if in.Remove {
			ok := b.Persona.Dossier.Remove(in.Category, in.Key)
			return fmt.Sprintf(`{"ok":true,"removed":%v}`, ok), fmt.Sprintf("removed dossier %s/%s", in.Category, in.Key)
		}
		b.Persona.Dossier.Upsert(in.Category, in.Key, in.Value)
		return `{"ok":true}`, fmt.Sprintf("saved dossier %s/%s", in.Category, in.Key)

	case "recall_memory":
		var in struct {
			Query           string `json:"query"`
			IncludeProjects bool   `json:"include_projects"`
		}
		_ = json.Unmarshal([]byte(rawArgs), &in)
		resp := map[string]any{}
		count := 0
		if b.Persona != nil && b.Persona.Journal != nil {
			hits := b.Persona.Journal.Search(in.Query, 6)
			resp["episodes"] = hits
			count = len(hits)
		}
		if in.IncludeProjects && b.Persona != nil && b.Persona.Projects != nil {
			resp["projects"] = b.Persona.Projects.List()
		}
		raw, _ := json.Marshal(resp)
		return string(raw), fmt.Sprintf("recalled %d episode(s) for %q", count, in.Query)

	case "voice_prefs":
		var in struct {
			Mute  *bool   `json:"mute"`
			Style *string `json:"style"`
		}
		_ = json.Unmarshal([]byte(rawArgs), &in)
		p := VoicePrefs{}
		if b.GetPrefs != nil {
			p = b.GetPrefs()
		}
		if in.Mute != nil {
			p.NotificationsMuted = *in.Mute
		}
		if in.Style != nil {
			s := strings.TrimSpace(*in.Style)
			if strings.EqualFold(s, "default") || strings.EqualFold(s, "reset") {
				p.Style = ""
			} else {
				p.Style = s
			}
		}
		if b.SavePrefs != nil {
			b.SavePrefs(p)
		}
		raw, _ := json.Marshal(p)
		return string(raw), fmt.Sprintf("updated voice_prefs (muted=%v style=%q)", p.NotificationsMuted, p.Style)
	}

	if b.Desk != nil && b.Desk.CanHandle(name) {
		return b.Desk.Execute(ctx, name, rawArgs)
	}
	if b.Fleet != nil && b.Fleet.CanHandle(name) {
		return b.Fleet.Execute(ctx, name, rawArgs)
	}
	return `{"error":"unknown tool"}`, "unknown tool " + name
}

// inferOrganicMood derives lightweight organic mood/energy continuity from the
// vocal cues the model naturally chose in her speech, with zero extra LLM call.
func inferOrganicMood(spoken string) (mood, energy string) {
	low := strings.ToLower(spoken)
	switch {
	case strings.Contains(low, "[laughs]") || strings.Contains(low, "[giggles]") || strings.Contains(low, "[chuckles]"):
		return "playful", "high"
	case strings.Contains(low, "[whispers]") || strings.Contains(low, "[breathless]"):
		return "tender", "low"
	case strings.Contains(low, "[angry]"):
		return "sharp", "high"
	case strings.Contains(low, "[sighs]") || strings.Contains(low, "[softly]"):
		return "warm", "low"
	default:
		return "", ""
	}
}
