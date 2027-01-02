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

	"github.com/atakang7/axon/v2/agents/voice/desk"
	"github.com/atakang7/axon/v2/agents/voice/persona"
	"github.com/atakang7/axon/v2/agents/voice/tools"
	axon "github.com/atakang7/axon/v2/runtime"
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
//   - tools.Coordinator         (multi-machine Axon workers, external code sessions)
type Brain struct {
	Model   StreamModel
	Memory  *CompanionMemory
	Persona *persona.Engine
	Desk    *desk.Toolset
	Fleet   *tools.Coordinator

	// Agent is the agent behind the window, asked for on every turn; nil is the
	// built-in one.
	Agent func() *axon.Manifest

	GetPrefs      func() VoicePrefs
	SavePrefs     func(VoicePrefs)
	OnFoldReady   func()               // optional hook to kick async memory folding
	TraceSettings func() axon.Settings // optional settings supplying trace storage (e.g. ClickHouse)
}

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

func toolSpec(name, desc string, params map[string]any) ToolSpec {
	t := ToolSpec{Type: "function"}
	t.Function.Name, t.Function.Description, t.Function.Parameters = name, desc, params
	return t
}

// Tools assembles the complete native tool suite across Persona, Desk, Fleet, and Prefs.
func (b *Brain) Tools() []ToolSpec {
	mk := toolSpec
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

	// 3. The agents on every machine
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
	sess := axon.NewMemorySession()
	sess.Append(axon.Msg{Role: "system", Content: b.systemPrompt(now)})
	if b.Memory != nil {
		for _, m := range b.recentMessages() {
			sess.Append(axon.Msg{Role: m.Role, Content: m.Content})
		}
		b.Memory.Record(now, "User", said)
	}

	t := &spokenTurn{brain: b, onToken: onToken, onTool: onTool}
	if err := t.run(ctx, sess, said); err != nil {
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

// systemPrompt joins the agent's instructions and everything the brain knows
// right now.
func (b *Brain) systemPrompt(now time.Time) string {
	prefs := VoicePrefs{}
	if b.GetPrefs != nil {
		prefs = b.GetPrefs()
	}
	var sys strings.Builder
	sys.WriteString(strings.TrimSpace(b.agent().Instructions))
	if style := strings.TrimSpace(prefs.Style); style != "" {
		sys.WriteString("\n- Pinned vibe: " + style)
	}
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
