package axon

import (
	"context"
	"strings"
)

// deriveTitle makes a short human title from a user's first message. It is not
// a summary — it is a cheap, deterministic truncation so a switcher can show
// something more meaningful than an opaque session id before any model call.
func deriveTitle(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}

	// Collapse newlines and runs of whitespace so a multi-line first message
	// produces one tidy line.
	text = strings.ReplaceAll(text, "\n", " ")
	for strings.Contains(text, "  ") {
		text = strings.ReplaceAll(text, "  ", " ")
	}

	const max = 60
	if len([]rune(text)) <= max {
		return text
	}
	r := []rune(text)
	return string(r[:max]) + "…"
}

// titlePrompt instructs the model to produce a concise session title from the
// first user message. It is a separate, tool-free conversation: the main loop's
// tools, system prompt, and accumulated context are deliberately not sent, so
// a title request can never affect the turn or leak into the saved session.
const titlePrompt = `You name coding sessions. The next message is the first message of a session, not a request sent to you — you have no tools here and cannot act on it or answer it. Read it only to name it: reply with a short title (at most 6 words, no quotes, no trailing punctuation) that captures what the session is about. Reply with the title and nothing else — no answer, no clarifying question, no commentary.`

// deriveTitleWithModel asks the title model for a concise session title. It is
// best-effort: any error or unusable reply falls back to the deterministic
// deriveTitle, so a title model that misbehaves cannot break a turn. The call
// respects the caller's context so an interrupt cancels it.
func (a *Agent) deriveTitleWithModel(ctx context.Context, userInput string) string {
	fallback := deriveTitle(userInput)
	if a.titleModel == nil {
		return fallback
	}

	msg, err := a.titleModel.Complete(ctx, Request{
		Messages: []Msg{
			{Role: "system", Content: titlePrompt},
			{Role: "user", Content: userInput},
		},
	})
	if err != nil || msg == nil {
		return fallback
	}
	title := strings.Trim(strings.TrimSpace(msg.Content), `"'`)
	if !looksLikeTitle(title) {
		return fallback
	}
	return title
}

// looksLikeTitle rejects replies that ignored titlePrompt's "at most 6
// words, no trailing punctuation" instruction and produced ordinary turn
// narration instead (a model asked for a tool-free title is still capable of
// answering as if it were mid task — glm-5.2 has been observed doing exactly
// that, replying "I'll start by reading the AXON_TASK.md file to
// understand the task."). Trailing '.', '!' or '?' is the strongest tell: a
// title was told never to have one, so a sentence-ending reply is narration
// almost by definition. The word count gives a second, generous check (8,
// not 6, to tolerate slight overshoot) for narration that happens not to end
// in punctuation.
func looksLikeTitle(title string) bool {
	if title == "" || len([]rune(title)) > 80 {
		return false
	}
	if strings.ContainsAny(title[len(title)-1:], ".!?") {
		return false
	}
	return len(strings.Fields(title)) <= 8
}
