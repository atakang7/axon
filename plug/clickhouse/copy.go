package clickhouse

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"
	"github.com/atakang7/axon/v2/internal/filelock"
	"github.com/atakang7/axon/v2/internal/records"
)

// copier moves sessions between files and the database, one at a time per
// folder whatever the number of processes.
type copier struct {
	db records.ClickHouseSink
}

func lock(ctx context.Context, dir string) (func(), error) {
	notes := filepath.Join(dir, ".sync")
	if err := os.MkdirAll(notes, 0o755); err != nil {
		return nil, err
	}
	return filelock.Lock(ctx, filepath.Join(notes, ".lock"))
}

func rowName(name string) string { return records.SessionSinkName(name + ".json") }

// after counts the copies of a session that reached the database after since,
// and says when the last one did.
func (c *copier) after(ctx context.Context, name string, since int64) (n int, last int64, err error) {
	out, err := c.db.Query(ctx, "SELECT toUnixTimestamp64Milli(collected_at) FROM ailog.raw WHERE source = {s:String} AND id = {i:String} FORMAT TabSeparatedRaw",
		map[string]string{"s": records.SessionSource, "i": name}, nil)
	if err != nil {
		return 0, 0, err
	}
	last = since
	for _, line := range strings.Fields(string(out)) {
		if at, _ := strconv.ParseInt(line, 10, 64); at > since {
			n, last = n+1, max(last, at)
		}
	}
	return n, last, nil
}

// push copies the file at path to the database if it changed since the last
// copy. When another machine has written there meanwhile this file gets a name
// of its own, so both are kept.
func (c *copier) push(path string) error {
	ctx, cancel := timeout(copyWait)
	defer cancel()
	unlock, err := lock(ctx, filepath.Dir(path))
	if err != nil {
		return err
	}
	defer unlock()

	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	data, err := atomicfile.Read(path)
	if err != nil {
		return err
	}
	mine, ok := headOf(data)
	if !ok {
		return nil // not a session any more
	}
	sum := sumOf(data)
	n, ok := readNote(path)
	if !ok {
		n = note{Name: baseName(path)}
	}
	settle := func(at int64) error {
		writeNote(path, note{Name: n.Name, Stamp: at, Sum: sum, Apart: n.Apart}, info.ModTime())
		return nil
	}
	if n.Sum == sum {
		return settle(n.Stamp)
	}

	last, apart := int64(0), 0
	for {
		var news int
		if news, last, err = c.after(ctx, n.Name, n.Stamp); err != nil {
			return err
		}
		if news == 0 {
			break
		}
		body, err := c.db.Get(ctx, rowName(n.Name))
		if err != nil {
			return err
		}
		there := sumOf(body)
		if there == sum {
			return settle(last)
		}
		other, _ := headOf(body)
		if there == n.Trying || n.Sum == "" && other.ID == mine.ID && other.Turn <= mine.Turn {
			break // our own: its answer got lost, or it is from before there were notes
		}
		name := baseName(path) + "-" + mine.ID
		if other.ID == mine.ID {
			host, _ := os.Hostname()
			name += "-" + host
			if apart++; apart > 1 {
				name += fmt.Sprintf("-%d", apart)
			}
		}
		n = note{Name: name, Apart: n.Apart || apart > 0}
	}

	n.Trying = sum
	writeNote(path, n, time.Time{})
	if err := c.db.PutAll(ctx, map[string][]byte{rowName(n.Name): data}); err != nil {
		return err
	}
	news, at, err := c.after(ctx, n.Name, last)
	if err != nil {
		return err
	}
	if news != 1 {
		// Somebody else wrote in the same moment.
		if body, err := c.db.Get(ctx, rowName(n.Name)); err != nil || sumOf(body) != sum {
			return fmt.Errorf("session %s was written by another machine at the same time", n.Name)
		}
	}
	return settle(at)
}

// newest brings in the session at path if another machine went on with it.
func (c *copier) newest(path string) {
	ask, cancel := timeout(askWait)
	defer cancel()
	n, ok := readNote(path)
	if !ok {
		n = note{Name: baseName(path)}
	}
	news, last, err := c.after(ask, n.Name, n.Stamp)
	if err != nil || news == 0 {
		return
	}
	ctx, cancel := timeout(copyWait)
	defer cancel()
	unlock, err := lock(ctx, filepath.Dir(path))
	if err != nil {
		return
	}
	defer unlock()
	_ = c.take(ctx, path, n.Name, n.Name, last)
}

// take writes the database's copy id over the file at path, unless that file
// holds something the copy does not. at is when the copy got there.
func (c *copier) take(ctx context.Context, path, name, id string, at int64) error {
	n, noted := readNote(path)
	info, err := os.Stat(path)
	exists := err == nil
	switch {
	case !exists:
	case held(path), noted && at <= n.Stamp, !noted && at <= info.ModTime().UnixMilli()+1000:
		return nil
	}
	var mine head
	if exists {
		data, err := atomicfile.Read(path)
		if err != nil || noted && sumOf(data) != n.Sum {
			return err // changed here too: push sorts it out
		}
		mine, _ = headOf(data)
	}
	out, err := c.db.Query(ctx, "SELECT body FROM ailog.raw FINAL WHERE source = {s:String} AND id = {i:String} LIMIT 1 FORMAT RawBLOB",
		map[string]string{"s": records.SessionSource, "i": id}, nil)
	if err != nil {
		return err
	}
	theirs, ok := headOf(out)
	if !ok {
		return nil
	}
	if exists && !noted && (theirs.ID != mine.ID || theirs.Turn < mine.Turn) {
		return nil
	}
	dir := filepath.Dir(path)
	body := c.db.LocalImages(ctx, out, filepath.Join(filepath.Dir(dir), "images"))
	tmp, stamp := path+".pull", time.UnixMilli(at)
	if err := os.WriteFile(tmp, body, 0o600); err != nil {
		return err
	}
	_ = os.Chtimes(tmp, stamp, stamp)
	if err := atomicfile.Replace(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	writeNote(path, note{Name: name, Stamp: at, Sum: sumOf(body)}, stamp)
	return nil
}

// held says whether an axon has the session open: its file must not change
// under it.
func held(path string) bool {
	info, err := os.Stat(path + ".lock")
	return err == nil && time.Since(info.ModTime()) < 2*time.Minute // older: left by a crash
}

// pullCooldown keeps many processes that share a folder from asking for the
// same news.
var pullCooldown = 60 * time.Second

// pull brings in every session other machines wrote since the last pull. A
// mark in the folder says when that was, for all processes that share it.
func (c *copier) pull(dir string, open func() string) error {
	ctx, cancel := timeout(copyWait)
	defer cancel()
	unlock, err := lock(ctx, dir)
	if err != nil {
		return err
	}
	defer unlock()
	mark := filepath.Join(dir, ".pull_watermark")
	since := int64(0)
	if fi, err := os.Stat(mark); err == nil {
		if time.Since(fi.ModTime()) < pullCooldown {
			return nil
		}
		raw, _ := os.ReadFile(mark)
		since, _ = strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	}
	where, params := "", map[string]string{"s": records.SessionSource}
	if since > 0 {
		where, params["since"] = " AND collected_at > fromUnixTimestamp64Milli({since:Int64})", strconv.FormatInt(since, 10)
	}
	out, err := c.db.Query(ctx, "SELECT splitByChar('/', id)[-1] AS name, toUnixTimestamp64Milli(max(collected_at)), 0, argMax(id, collected_at) FROM ailog.raw WHERE source = {s:String}"+where+" GROUP BY name FORMAT TabSeparatedRaw", params, nil)
	if err != nil {
		return err
	}
	var files map[string]string // by name in the database
	last := since
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 4 || f[0] == "" || strings.ContainsAny(f[0], `/\:`) {
			continue
		}
		at, _ := strconv.ParseInt(f[1], 10, 64)
		last = max(last, at)
		path := filepath.Join(dir, f[0]+".json")
		if n, noted := readNote(path); !noted || n.Name != f[0] {
			if files == nil {
				files = filesByName(dir)
			}
			if have := files[f[0]]; have != "" {
				path = have
			} else if noted {
				path = filepath.Join(dir, f[0]+"-from-elsewhere.json")
			}
		}
		if samePath(path, open()) {
			continue
		}
		if err := c.take(ctx, path, f[0], f[3], at); err != nil {
			return err
		}
	}
	if last == 0 {
		last = time.Now().UnixMilli()
	}
	return atomicfile.Write(mark, []byte(strconv.FormatInt(last, 10)), 0o600)
}

// filesByName finds the file of every session in dir by its name in the database.
func filesByName(dir string) map[string]string {
	files := map[string]string{}
	notes, _ := os.ReadDir(filepath.Join(dir, ".sync"))
	for _, e := range notes {
		path := filepath.Join(dir, e.Name())
		if n, ok := readNote(path); ok {
			files[n.Name] = path
		}
	}
	return files
}

func samePath(a, b string) bool {
	x, err1 := filepath.Abs(a)
	y, err2 := filepath.Abs(b)
	return b != "" && err1 == nil && err2 == nil && strings.EqualFold(x, y)
}
