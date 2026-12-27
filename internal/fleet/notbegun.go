package fleet

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// NotBegun tells the user, until ctx ends, about each message that a window
// here took but closed before starting on: they were told it had arrived. told
// is to be called once they heard, and the message is kept until then.
func (sb *SessionBridge) NotBegun(ctx context.Context, every time.Duration, tell func(line string, told func())) {
	var telling sync.Map // files whose line is on its way
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		files, _ := filepath.Glob(filepath.Join(sb.VoiceDir, "*.*.json"))
		for _, f := range files {
			id, kind, _ := strings.Cut(filepath.Base(f), ".")
			pid, err := strconv.Atoi(id)
			if err != nil || kind != "in.json" && !strings.HasPrefix(kind, "said-") || sb.open(pid) {
				continue
			}
			if _, on := telling.Load(f); on {
				continue
			}
			st, err := os.Stat(f)
			if err != nil {
				continue
			}
			if time.Since(st.ModTime()) > 24*time.Hour { // no longer news
				os.Remove(f)
				continue
			}
			b, err := os.ReadFile(f)
			if err != nil {
				continue // held; next time
			}
			var m struct{ Text, Cwd string }
			if json.Unmarshal(b, &m) != nil || m.Text == "" {
				os.Remove(f)
				continue
			}
			where := ""
			if m.Cwd != "" {
				where = " in " + filepath.Base(m.Cwd)
			}
			telling.Store(f, true)
			tell(fmt.Sprintf("The window%s closed before it got to “%s”, so that is not done. Say it again if you still want it.", where, clip(strings.Join(strings.Fields(m.Text), " "), 120)), func() {
				if os.Remove(f) == nil {
					telling.Delete(f)
				}
			})
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// open tells whether the window pid still runs. One whose own file is gone has
// closed, even if another program has its number by now.
func (sb *SessionBridge) open(pid int) bool {
	if sb.Alive != nil && !sb.Alive(pid) {
		return false
	}
	_, err := os.Stat(filepath.Join(sb.VoiceDir, strconv.Itoa(pid)+".json"))
	return !os.IsNotExist(err)
}
