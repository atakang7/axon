package records

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"
)

// DefaultRecordsClickHouse is the lab's ClickHouse HTTP API: sessions land in
// ailog.raw (the table the AILog mappings read), their pictures in ailog.images.
const DefaultRecordsClickHouse = "https://lab.atakangul.com/clickhouse/"

// ClickHouseSink keeps axon's records as rows: one per name, a newer row
// replaces the older one (ailog.raw is a ReplacingMergeTree).
//
//	sessions/<app>/<host>/<file>.json -> source <app>,          id <host>/<file>
//	records/... and live/...          -> source <app>-records / <app>-live, id the rest
type ClickHouseSink struct {
	URL, User, Password string
	// Client overrides the default HTTP client when non-nil (mTLS, proxy, tests).
	Client *http.Client
}

func (s ClickHouseSink) httpClient() *http.Client {
	if s.Client != nil {
		return s.Client
	}
	return chClient
}

// clickHousePassword is empty by default: the lab ClickHouse is reachable only
// on the tailnet, and its collector user has no password.
func clickHousePassword() string {
	return strings.TrimSpace(os.Getenv("AXON_CLICKHOUSE_PASSWORD"))
}

var chEscape = strings.NewReplacer(`\`, `\\`, "\t", `\t`, "\n", `\n`)

var chClient = &http.Client{Timeout: 60 * time.Second}

func (s ClickHouseSink) query(ctx context.Context, q string, params map[string]string, body []byte) ([]byte, error) {
	v := url.Values{"query": {q}}
	for k, p := range params {
		// Parameter values are read in ClickHouse's escaped format: a Windows
		// path's backslashes would otherwise start escape sequences.
		v.Set("param_"+k, chEscape.Replace(p))
	}
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(s.URL, "/")+"/?"+v.Encode(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	user := s.User
	if user == "" {
		user = "collector"
	}
	req.SetBasicAuth(user, s.Password)
	resp, err := s.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	out, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("clickhouse read body: %w", readErr)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, refusedError{resp.StatusCode, strings.TrimSpace(string(out))}
	}
	return out, nil
}

// refusedError is the database's own no, unlike one that was not reached.
type refusedError struct {
	code int
	text string
}

func (e refusedError) Error() string { return fmt.Sprintf("clickhouse %d: %s", e.code, e.text) }

// aboutTheFile is true when the file sent is the trouble, not the database.
func (e refusedError) aboutTheFile() bool {
	return e.code == http.StatusBadRequest || e.code == http.StatusRequestEntityTooLarge
}

// savedAt is when the database last got this chat; zero when it has none.
// Nothing but chats is written by more than one machine.
func (s ClickHouseSink) savedAt(ctx context.Context, name string) (time.Time, error) {
	if !isChat(name) {
		return time.Time{}, nil
	}
	source, id := chRow(name)
	out, err := s.query(ctx, "SELECT toUnixTimestamp64Milli(max(collected_at)) FROM ailog.raw WHERE source = {s:String} AND id = {i:String} FORMAT TabSeparatedRaw",
		map[string]string{"s": source, "i": id}, nil)
	if err != nil {
		return time.Time{}, err
	}
	ms, _ := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	return time.UnixMilli(ms), nil
}

// isChat is true for a chat session; only chats go to ailog.raw.
func isChat(name string) bool { return strings.HasPrefix(strings.TrimLeft(name, "/"), "sessions/") }

// chRow gives a chat its ailog.raw source and id: always source "axon". A session
// of this app keeps its plain id; another app's (standard-ui) keeps its path behind "@".
func chRow(name string) (source, id string) {
	name = strings.Trim(name, "/")
	if rest, ok := strings.CutPrefix(name, "sessions/axon/"); ok {
		return "axon", strings.TrimSuffix(rest, ".json")
	}
	return "axon", "@" + name
}

func chName(source, id string) string {
	if path, ok := strings.CutPrefix(id, "@"); ok {
		return path
	}
	return "sessions/" + source + "/" + id + ".json"
}

func (s ClickHouseSink) Put(ctx context.Context, name string, data []byte) error {
	return s.PutAll(ctx, map[string][]byte{name: data})
}

// PutAll inserts every file in one request, and the pictures sessions show.
func (s ClickHouseSink) PutAll(ctx context.Context, files map[string][]byte) error {
	var rows bytes.Buffer
	enc := json.NewEncoder(&rows)
	var imgs []chImage
	var state bytes.Buffer
	stateEnc := json.NewEncoder(&state)
	for name, data := range files {
		if !isChat(name) {
			// axon's own state (live locks, run records) is not a chat: it has its own table.
			if err := stateEnc.Encode(map[string]string{"path": strings.Trim(name, "/"), "body": string(data)}); err != nil {
				return err
			}
			continue
		}
		source, id := chRow(name)
		var head struct {
			StartedAt string `json:"started_at"`
		}
		_ = json.Unmarshal(data, &head)
		started := time.Now().UTC()
		if t, err := time.Parse(time.RFC3339Nano, head.StartedAt); err == nil {
			started = t.UTC()
		}
		if err := enc.Encode(map[string]string{"source": source, "id": id, "started": started.Format("2006-01-02 15:04:05.000"), "body": string(data)}); err != nil {
			return err
		}
		if strings.HasPrefix(name, "sessions/") {
			imgs = append(imgs, sessionImages(source, id, data)...)
		}
	}
	if state.Len() > 0 {
		if _, err := s.query(ctx, "INSERT INTO ailog.files (path, body) FORMAT JSONEachRow", nil, state.Bytes()); err != nil {
			return err
		}
	}
	if rows.Len() == 0 {
		return nil
	}
	if _, err := s.query(ctx, "INSERT INTO ailog.raw (source, id, started, body) FORMAT JSONEachRow", nil, rows.Bytes()); err != nil {
		return err
	}
	if len(imgs) > 0 {
		// A session is kept even when its pictures are not.
		_ = s.putImages(ctx, imgs)
	}
	return nil
}

func (s ClickHouseSink) Get(ctx context.Context, name string) ([]byte, error) {
	var out []byte
	var err error
	if isChat(name) {
		source, id := chRow(name)
		out, err = s.query(ctx, "SELECT body FROM ailog.raw FINAL WHERE source = {s:String} AND id = {i:String} LIMIT 1 FORMAT RawBLOB",
			map[string]string{"s": source, "i": id}, nil)
	} else {
		out, err = s.query(ctx, "SELECT body FROM ailog.files FINAL WHERE path = {p:String} LIMIT 1 FORMAT RawBLOB",
			map[string]string{"p": strings.Trim(name, "/")}, nil)
	}
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, os.ErrNotExist
	}
	return out, nil
}

func (s ClickHouseSink) List(ctx context.Context, prefix string) ([]string, error) {
	var out []byte
	var err error
	if isChat(prefix) {
		out, err = s.query(ctx, "SELECT DISTINCT id FROM ailog.raw WHERE source = 'axon' FORMAT TabSeparatedRaw", nil, nil)
	} else {
		out, err = s.query(ctx, "SELECT DISTINCT path FROM ailog.files WHERE startsWith(path, {p:String}) FORMAT TabSeparatedRaw",
			map[string]string{"p": strings.TrimLeft(prefix, "/")}, nil)
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		n := line
		if isChat(prefix) {
			n = chName("axon", line)
		}
		if strings.HasPrefix(n, strings.TrimLeft(prefix, "/")) {
			names = append(names, n)
		}
	}
	return names, nil
}

// --- pictures ---

type chImage struct {
	source, session, path string
}

// Paths a session shows: user attachments and the files tools say they saved.
var savedImageRe = regexp.MustCompile(`(?i)(?:saved to|screenshot[^\s]*:?)\s+([^\s\]"']+\.(?:png|jpe?g|webp))`)

func sessionImages(source, id string, data []byte) []chImage {
	var sess struct {
		Messages []struct {
			Images  []string `json:"images"`
			Content string   `json:"content"`
		} `json:"messages"`
	}
	if json.Unmarshal(data, &sess) != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []chImage
	add := func(p string) {
		if p != "" && !seen[p] {
			seen[p] = true
			out = append(out, chImage{source, id, p})
		}
	}
	for _, m := range sess.Messages {
		for _, p := range m.Images {
			add(p)
		}
		for _, g := range savedImageRe.FindAllStringSubmatch(m.Content, -1) {
			add(g[1])
		}
	}
	return out
}

// sentImages remembers which version of each picture this process already
// stored, so a session pushed every 20 s sends it once.
var sentImages sync.Map

const maxImageSide = 1280

// shrink re-encodes a picture as a JPEG no wider or taller than maxImageSide.
func shrink(raw []byte) ([]byte, string) {
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return raw, "application/octet-stream"
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if m := max(w, h); m > maxImageSide {
		nw, nh := w*maxImageSide/m, h*maxImageSide/m
		dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
		for y := 0; y < nh; y++ {
			for x := 0; x < nw; x++ {
				dst.Set(x, y, img.At(b.Min.X+x*w/nw, b.Min.Y+y*h/nh))
			}
		}
		img = dst
	}
	var out bytes.Buffer
	if jpeg.Encode(&out, img, &jpeg.Options{Quality: 75}) != nil {
		return raw, "application/octet-stream"
	}
	return out.Bytes(), "image/jpeg"
}

func (s ClickHouseSink) putImages(ctx context.Context, imgs []chImage) error {
	var rows bytes.Buffer
	sending := map[string]string{}
	for _, im := range imgs {
		fi, err := os.Stat(im.path)
		if err != nil {
			continue
		}
		version := fmt.Sprint(fi.ModTime().UnixNano(), fi.Size())
		if v, _ := sentImages.Load(im.path); v == version || sending[im.path] == version {
			continue
		}
		raw, err := os.ReadFile(im.path)
		if err != nil || len(raw) == 0 || len(raw) > 32<<20 {
			continue
		}
		body, mime := shrink(raw)
		sum := sha256.Sum256(body)
		// RowBinary: the pixels go as they are (JSON text would mangle them).
		for _, f := range []string{hex.EncodeToString(sum[:]), im.source, im.session, im.path, mime, string(body)} {
			rows.Write(binary.AppendUvarint(nil, uint64(len(f))))
			rows.WriteString(f)
		}
		sending[im.path] = version
	}
	if rows.Len() == 0 {
		return nil
	}
	_, err := s.query(ctx, "INSERT INTO ailog.images (sha, source, session, path, mime, body) FORMAT RowBinary", nil, rows.Bytes())
	if err == nil {
		for path, version := range sending {
			sentImages.Store(path, version)
		}
	}
	return err
}

// SessionSinkName is a session file's name in the sink: the same name on every
// machine, so any axon can continue any session.
func SessionSinkName(path string) string {
	return "sessions/" + sessionSource + "/" + filepath.Base(path)
}

// sessionSource is the one ailog.raw source every axon's sessions share,
// whatever the process is called (a lab pod names itself after its namespace).
const sessionSource = "axon"

// PullSessions is the other half of the sync: every session in the sink that
// is missing from dir or newer there is written into dir, with its pictures
// under dir/../images. The open session (skip) is left alone.
//
// A local watermark file (.pull_watermark) records the newest collected_at
// already synced into dir, so subsequent pulls query only rows newer than the
// watermark instead of scanning existing data in ClickHouse. If another Axon
// process sharing dir already pulled within pullCooldown, this call is a no-op.
//
// The watermark is always the sink's own clock, never this machine's, and
// never moves past a newer copy that was not taken.
var pullCooldown = 60 * time.Second

// pullOverlap is how far behind the watermark a pull looks again: a big
// session gets its time when its upload starts and can be seen only after a
// small one that came later.
const pullOverlap = time.Minute

func readPullWatermark(dir string) (sinceMs int64, lastPull time.Time) {
	p := filepath.Join(dir, ".pull_watermark")
	fi, err := os.Stat(p)
	if err != nil {
		return 0, time.Time{}
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return 0, fi.ModTime()
	}
	ms, _ := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	return ms, fi.ModTime()
}

func writePullWatermark(dir string, ms int64) {
	p := filepath.Join(dir, ".pull_watermark")
	_ = atomicfile.Write(p, []byte(strconv.FormatInt(ms, 10)), 0o600)
}

func PullSessions(ctx context.Context, s Sink, dir, skip string) (int, error) {
	ch, ok := findClickHouse(s)
	if !ok {
		return 0, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, err
	}
	sinceMs, lastPull := readPullWatermark(dir)
	if pullCooldown > 0 && !lastPull.IsZero() && time.Since(lastPull) < pullCooldown {
		return 0, nil
	}
	q := "SELECT splitByChar('/', id)[-1] AS name, toUnixTimestamp64Milli(max(collected_at)), 0, argMax(id, collected_at) FROM ailog.raw WHERE source = {s:String} GROUP BY name FORMAT TabSeparatedRaw"
	params := map[string]string{"s": sessionSource}
	if sinceMs > 0 {
		q = "SELECT splitByChar('/', id)[-1] AS name, toUnixTimestamp64Milli(max(collected_at)), 0, argMax(id, collected_at) FROM ailog.raw WHERE source = {s:String} AND collected_at > fromUnixTimestamp64Milli({since:Int64}) GROUP BY name FORMAT TabSeparatedRaw"
		params["since"] = strconv.FormatInt(sinceMs-pullOverlap.Milliseconds(), 10)
	}
	out, err := ch.query(ctx, q, params, nil)
	if err != nil {
		return 0, err
	}
	n := 0
	maxMs, heldMs := sinceMs, int64(0)
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 4 || f[0] == "" || strings.ContainsAny(f[0], `/\:`) {
			continue
		}
		ms, _ := strconv.ParseInt(f[1], 10, 64)
		size, _ := strconv.ParseInt(f[2], 10, 64)
		if ms > maxMs {
			maxMs = ms
		}
		stamp := time.UnixMilli(ms)
		local := filepath.Join(dir, f[0]+".json")
		if fi, err := os.Stat(local); err == nil && ((size > 0 && fi.Size() == size) || !stamp.After(fi.ModTime().Add(time.Second))) {
			continue
		}
		if samePath(local, skip) {
			// Open here and newer elsewhere: it comes once it is closed here.
			heldMs = ms
			continue
		}
		body, err := ch.query(ctx, "SELECT body FROM ailog.raw FINAL WHERE source = {s:String} AND id = {i:String} LIMIT 1 FORMAT RawBLOB",
			map[string]string{"s": sessionSource, "i": f[3]}, nil)
		if err != nil {
			return n, err
		}
		body = ch.localImages(ctx, body, filepath.Join(filepath.Dir(dir), "images"))
		tmp := local + ".pull"
		if err := os.WriteFile(tmp, body, 0o600); err != nil {
			return n, err
		}
		_ = os.Chtimes(tmp, stamp, stamp)
		if err := atomicfile.Replace(tmp, local); err != nil {
			os.Remove(tmp)
			return n, err
		}
		n++
	}
	if heldMs > 0 && heldMs <= maxMs {
		maxMs = heldMs - 1
	}
	writePullWatermark(dir, maxMs)
	return n, nil
}

// localImages points every picture a pulled session shows that this machine
// lacks at a local copy taken from ailog.images.
func (s ClickHouseSink) localImages(ctx context.Context, body []byte, dir string) []byte {
	var sess map[string]any
	if json.Unmarshal(body, &sess) != nil {
		return body
	}
	msgs, _ := sess["messages"].([]any)
	changed := false
	got := map[string]string{}
	local := func(path string) string {
		if path == "" {
			return ""
		}
		if l, ok := got[path]; ok {
			return l
		}
		l := ""
		if _, err := os.Stat(path); err != nil {
			l = s.fetchImage(ctx, path, dir)
		}
		got[path] = l
		return l
	}
	for _, m := range msgs {
		msg, _ := m.(map[string]any)
		imgs, _ := msg["images"].([]any)
		for i, p := range imgs {
			path, _ := p.(string)
			if l := local(path); l != "" {
				imgs[i], changed = l, true
			}
		}
	}
	if !changed {
		return body
	}
	if out, err := json.MarshalIndent(sess, "", "  "); err == nil {
		return out
	}
	return body
}

func (s ClickHouseSink) fetchImage(ctx context.Context, path, dir string) string {
	out, err := s.query(ctx, "SELECT sha, body FROM ailog.images WHERE path = {p:String} ORDER BY collected_at DESC LIMIT 1 FORMAT RowBinary",
		map[string]string{"p": path}, nil)
	if err != nil {
		return ""
	}
	sha, rest, ok := readRowBinaryString(out)
	if !ok {
		return ""
	}
	data, _, ok := readRowBinaryString(rest)
	if !ok || sha == "" {
		return ""
	}
	// Pixels sent as JSON text before v2.17.136 were mangled: a copy that
	// does not match its hash is never used.
	if sum := sha256.Sum256([]byte(data)); hex.EncodeToString(sum[:]) != sha {
		return ""
	}
	local := filepath.Join(dir, sha+".jpg")
	if old, err := os.ReadFile(local); err == nil {
		if sum := sha256.Sum256(old); hex.EncodeToString(sum[:]) == sha {
			return local
		}
	}
	if os.MkdirAll(dir, 0o755) != nil || os.WriteFile(local, []byte(data), 0o644) != nil {
		return ""
	}
	sentImages.Store(local, true) // already in the sink
	return local
}

// readRowBinaryString reads one RowBinary String (uvarint length, bytes).
func readRowBinaryString(b []byte) (string, []byte, bool) {
	n, k := binary.Uvarint(b)
	if k <= 0 || uint64(len(b)-k) < n {
		return "", nil, false
	}
	return string(b[k : k+int(n)]), b[k+int(n):], true
}

func samePath(a, b string) bool {
	if b == "" {
		return false
	}
	x, err1 := filepath.Abs(a)
	y, err2 := filepath.Abs(b)
	return err1 == nil && err2 == nil && strings.EqualFold(x, y)
}

// findClickHouse looks through the wrappers NewSink adds.
func findClickHouse(s Sink) (ClickHouseSink, bool) {
	switch v := s.(type) {
	case ClickHouseSink:
		return v, true
	case fallbackSink:
		return findClickHouse(v.remote)
	case prefixSink:
		return findClickHouse(v.in)
	}
	return ClickHouseSink{}, false
}
