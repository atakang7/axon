package voice

import (
	"encoding/json"
	"regexp"
	"strings"
)

// A model says "on it" as easily as it does it. The user hears no difference
// and waits for something nobody does, so words that promise something are
// held against what was really done, and it is made to do it.

const (
	doItNow = "[SYSTEM: The user has just heard you say that you are doing or did something, but nothing was done in this turn. " +
		"If they asked for it now, do it now with a tool; do not ask them to repeat it. If you spoke of something that really was done " +
		"earlier, or they asked for nothing to be done, answer only: " + meantBefore + "]"
	meantBefore = "NOTHING_TO_DO"
	notStarted  = "Sorry, that isn't true yet: nothing was started."
)

var promiseRe = regexp.MustCompile(`(?i)\bon it\b` +
	`|\b(?:spawned|spun up|started|launched|created|fired up|kicked off)\b[^.!?]{0,40}\b(?:agent|worker)\b` +
	`|\bi(?:['’]ve| have)?(?: just| already| now)? (?:started|spawned|launched|kicked|spun|fired|queued|sent|told|passed|set|put|added|fixed|built|made|created|asked|paused|stopped|opened|closed|changed|turned|undid|undone)\b` +
	`|\bi(?:['’]m| am)(?: just| now)? (?:starting|spawning|launching|kicking|spinning|queuing|queueing|sending|telling|passing|setting|putting|adding|fixing|building|making|creating|asking|pausing|stopping|opening|closing|changing|turning|undoing|working|getting|handling|doing)\b` +
	`|\bi(?:['’]ll| will)(?: just| now)? (?:start|spawn|launch|kick|spin|queue|send|pass|set|put|add|fix|build|make|create|ask|remind|pause|stop|open|close|change|turn|undo|get|have|handle|do|take care)\b` +
	`|\b(?:başlat(?:tım|ıyorum)|hallediyorum|hallederim|yapıyorum|[iİ]lgileniyorum|gönder(?:dim|iyorum)|[iİ]let(?:tim|iyorum)|kur(?:dum|uyorum)|hatırlat(?:ırım|acağım)|ekl(?:edim|iyorum)|düzelt(?:tim|iyorum)|aç(?:tım|ıyorum)|kapat(?:tım|ıyorum)|durdur(?:dum|uyorum)|değiştir(?:dim|iyorum))\b`)

// promises is whether these words tell the user that something is being done.
// Asking whether to do it does not.
func promises(said string) bool {
	return !strings.HasSuffix(strings.TrimSpace(said), "?") && promiseRe.MatchString(said)
}

// onlyLooks is whether a tool call changed nothing for the user.
func onlyLooks(tool, args string) bool {
	if tool == "recall_memory" {
		return true
	}
	var in struct {
		Action string `json:"action"`
	}
	_ = json.Unmarshal([]byte(args), &in)
	switch strings.ToLower(strings.TrimSpace(in.Action)) {
	case "list", "inspect", "machines", "trust":
		return true
	}
	return false
}
