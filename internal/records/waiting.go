package records

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"
)

// waitingFor is how long a file that could not reach the remote is still sent
// on later; after that it stays in the local records only.
const waitingFor = 30 * 24 * time.Hour

var sendingOne sync.Mutex

// SendWaiting sends what s could only keep on this machine, because its remote
// was out of reach at the time. With nothing waiting it touches no network.
func SendWaiting(ctx context.Context, s Sink) error {
	switch v := s.(type) {
	case prefixSink:
		return SendWaiting(ctx, v.in)
	case fallbackSink:
		return v.sendWaiting(ctx)
	}
	return nil
}

// waitsAt is the empty file that says name is still to be sent: its content is
// in the local sink, its time is when it was kept there.
func (f fallbackSink) waitsAt(name string) string {
	return filepath.Join(f.waiting, url.QueryEscape(name))
}

func (f fallbackSink) wait(name string) error {
	// Who is running now is no news later.
	if f.waiting == "" || strings.Contains("/"+name, "/live/") {
		return nil
	}
	if err := os.MkdirAll(f.waiting, 0o700); err != nil {
		return err
	}
	return atomicfile.Write(f.waitsAt(name), nil, 0o600)
}

func (f fallbackSink) sendWaiting(ctx context.Context) error {
	if f.waiting == "" || !sendingOne.TryLock() {
		return nil
	}
	defer sendingOne.Unlock()
	entries, err := os.ReadDir(f.waiting)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	type item struct {
		name string
		at   time.Time
	}
	var items []item
	for _, e := range entries {
		name, err := url.QueryUnescape(e.Name())
		fi, statErr := e.Info()
		if err != nil || statErr != nil || strings.HasSuffix(e.Name(), ".tmp") {
			continue
		}
		items = append(items, item{name, fi.ModTime()})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].at.Before(items[j].at) })
	var failed error
	for _, it := range items {
		if time.Since(it.at) < waitingFor {
			if err := f.sendOne(ctx, it.name, it.at); err != nil {
				var no refusedError
				if !errors.As(err, &no) || !no.aboutTheFile() {
					return err
				}
				// Never welcome: it stays in the local records, the others go on.
				failed = err
			}
		}
		// Kept again meanwhile: that newer copy is still to be sent.
		if fi, err := os.Stat(f.waitsAt(it.name)); err == nil && fi.ModTime().Equal(it.at) {
			_ = os.Remove(f.waitsAt(it.name))
		}
	}
	return failed
}

func (f fallbackSink) sendOne(ctx context.Context, name string, at time.Time) error {
	if r, ok := f.remote.(interface {
		savedAt(context.Context, string) (time.Time, error)
	}); ok {
		there, err := r.savedAt(ctx, name)
		if err != nil {
			return err
		}
		if there.After(at) {
			return nil // continued on another machine since: the newer one stays
		}
	}
	data, err := f.local.Get(ctx, name)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	return f.remote.Put(ctx, name, data)
}
