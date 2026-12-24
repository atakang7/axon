package feedback

import (
	"cmp"
	"context"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/atakang7/axon/v2/internal/control"
)

// plain is what was said without capitals, punctuation and politeness.
func plain(s string) string {
	s = strings.ToLower(strings.ReplaceAll(s, "İ", "i"))
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }), " ")
	for was := ""; was != s; {
		was = s
		for _, p := range []string{"please ", "can you ", "could you ", "would you ", "will you ", "no ", "ok ", "okay ", "hey ", "axon ", "wait ",
			"actually ", "just ", "hayır ", "lütfen "} {
			s = strings.TrimPrefix(s, p)
		}
		for _, p := range []string{" please", " now", " for me", " thanks", " thank you", " lütfen", " mısın"} {
			s = strings.TrimSuffix(s, p)
		}
	}
	return s
}

var (
	numbers = map[string]int{"two": 2, "three": 3, "four": 4, "five": 5, "iki": 2, "üç": 3, "dört": 4, "beş": 5,
		"2": 2, "3": 3, "4": 4, "5": 5, "6": 6, "7": 7, "8": 8, "9": 9}
	which = `((?:them |those |these )?both(?: of (?:them|those|these))?|(?:the|those|these) two|(?:the |your |those |these )?last (two|three|four|five|[2-9])` +
		`(?: things| changes| results| ones| of them)?|(?:all of )?(?:them|those|these)|them all)`
	severalEnglish = []*regexp.Regexp{
		regexp.MustCompile(`^(undo|revert|take back|roll back|redo|bring back|restore) ` + which + `$`),
		regexp.MustCompile(`^(take|roll|bring) ` + which + ` back$`),
	}
	severalTurkish = regexp.MustCompile(`^(?:(?:her )?ikisini(?: de)?|son (iki|üç|dört|beş|[2-9])(?:sini|ünü|dünü|şini| değişikliği| işi)) geri (al|getir)(?:ır|ir)?$`)
)

// severalWords recognises the wish to take back or bring back more than one
// result ("undo both"), and how many. 0 means that wasn't said ("undo them").
func severalWords(s string) (action string, n int) {
	s = plain(s)
	bare := strings.TrimPrefix(strings.TrimSuffix(s, " anyway"), "yine de ")
	var verb, count string
	n = 2
	if m := severalTurkish.FindStringSubmatch(bare); m != nil {
		count, verb = m[1], m[2]
	} else {
		for _, re := range severalEnglish {
			if m := re.FindStringSubmatch(bare); m != nil {
				verb, count = m[1], m[3]
				if count == "" && !strings.Contains(m[2], "both") && !strings.HasSuffix(m[2], " two") {
					n = 0
				}
			}
		}
	}
	if count != "" {
		n = numbers[count]
	}
	switch verb {
	case "":
		return "", 0
	case "redo", "bring", "bring back", "restore", "getir":
		action = "redo"
	default:
		action = "undo"
	}
	if bare != s {
		action += "_anyway"
	}
	return action, n
}

// several takes back, or brings back, the last n results the user heard of. It
// is safe to ask twice: what is undone already counts as one of them.
func (r *Router) several(ctx context.Context, w Words, action string, n int) (Receipt, error) {
	undo := strings.HasPrefix(action, "undo")
	verb, did := "undo", "Undone: "
	if !undo {
		verb, did = "bring back", "Back, just as before: "
	}
	if n == 0 {
		return Receipt{}, &control.UndoError{Text: "How many do you mean? Say \"" + verb + " the last two\", or which project. Nothing was changed."}
	}
	cards := r.lastTold(ctx, w, n)
	if len(cards) == 0 {
		return Receipt{}, &UnclearError{}
	}
	if len(cards) < n {
		return Receipt{}, &control.UndoError{Text: "I know of only " + []string{"none", "one", "two", "three", "four", "five", "six", "seven", "eight"}[len(cards)] + ": " + list(cards) + ". Nothing was changed. Say which one you mean."}
	}
	if !undo { // the older one has to be there before the newer one fits on it
		slices.Reverse(cards)
	}
	var out Receipt
	var done, left []control.WorkCard
	var lines []string
	var refused control.WorkCard
	for _, c := range cards {
		if r.willBeUndone(c) == undo {
			continue
		}
		if slices.ContainsFunc(left, func(l control.WorkCard) bool { return l.Machine == c.Machine && l.Cwd == c.Cwd }) {
			left = append(left, c) // it lies under the one that has to go first
			lines = append(lines, "So "+quoted(c)+" stays as it is too.")
			continue
		}
		one := Words{Action: action, CardID: c.ID, Machine: c.Machine, Heard: true}
		if w.Key != "" {
			one.Key = w.Key + "/" + c.ID
		}
		got, err := r.Say(ctx, one)
		switch {
		case err != nil:
			left, refused = append(left, c), c
			lines = append(lines, quoted(c)+" is not: "+err.Error())
		case got.Waiting:
			out = got
			lines = append(lines, quoted(c)+" has to wait: "+got.Line)
		default:
			out.Card, done = got.Card, append(done, c)
		}
	}
	if len(done) > 0 {
		lines = append([]string{did + list(done) + "."}, lines...)
	}
	if len(lines) == 0 {
		if undo {
			return Receipt{}, &control.UndoError{Text: "Those are undone already: " + list(cards) + "."}
		}
		return Receipt{}, &control.UndoError{Text: "Those are there already: " + list(cards) + "."}
	}
	if refused.ID != "" {
		r.show(refused) // "anyway" is about this one
	}
	line := strings.Join(lines, " ")
	if out.Card.ID == "" {
		return Receipt{}, &control.UndoError{Text: line}
	}
	if !w.Heard {
		r.remember("User", w.Text)
		r.remember("Axon Voice", line)
	}
	out.Line, out.Tell = line, true
	return out, nil
}

// lastTold are the last n results the user heard of that changed something,
// newest first.
func (r *Router) lastTold(ctx context.Context, w Words, n int) []control.WorkCard {
	cards := r.work.Cards(ctx)
	r.mu.Lock()
	for _, t := range r.news { // the machine of these may be away
		if t.card.ID != "" && r.claimed[t.ID] && !slices.ContainsFunc(cards, func(c control.WorkCard) bool {
			return c.ID == t.card.ID && strings.EqualFold(c.Machine, t.card.Machine)
		}) {
			cards = append(slices.Clone(cards), t.card)
		}
	}
	r.mu.Unlock()
	cards = slices.DeleteFunc(slices.Clone(cards), func(c control.WorkCard) bool {
		idle := c.Look || (c.Before != "" && c.Before == c.After) || (c.Before == "" && c.AgentID == "")
		return idle || !about(c, w) || !r.heard(News{card: c, CardID: c.ID, Machine: c.Machine, Line: line(c)}.key())
	})
	slices.SortStableFunc(cards, func(a, b control.WorkCard) int { return b.CreatedAt.Compare(a.CreatedAt) })
	return cards[:min(n, len(cards))]
}

func quoted(c control.WorkCard) string { return "\"" + cmp.Or(c.Headline, nameOf(c)) + "\"" }

func list(cards []control.WorkCard) string {
	var names []string
	for _, c := range cards {
		names = append(names, quoted(c))
	}
	if last := len(names) - 1; last > 0 {
		return strings.Join(names[:last], ", ") + " and " + names[last]
	}
	return strings.Join(names, "")
}
