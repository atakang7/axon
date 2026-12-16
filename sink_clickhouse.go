package axon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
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
}

// clickHousePassword is the writer's password: AXON_CLICKHOUSE_PASSWORD, or
// the AILog collectors' COLLECTOR_PASSWORD.
func clickHousePassword() string {
	for _, k := range []string{"AXON_CLICKHOUSE_PASSWORD", "COLLECTOR_PASSWORD"} {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

var chClient = &http.Client{Timeout: 60 * time.Second}

func (s ClickHouseSink) query(ctx context.Context, q string, params map[string]string, body []byte) ([]byte, error) {
	v := url.Values{"query": {q}}
	for k, p := range params {
		v.Set("param_"+k, p)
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
	resp, err := chClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("clickhouse %d: %s", resp.StatusCode, strings.TrimSpace(string(out)))
	}
	return out, nil
}

// row splits a sink name into its ailog.raw source and id.
func chRow(name string) (source, id string) {
	parts := strings.SplitN(strings.Trim(name, "/"), "/", 3)
	if len(parts) < 3 {
		return AppName() + "-other", strings.TrimSuffix(name, ".json")
	}
	kind, app, rest := parts[0], parts[1], strings.TrimSuffix(parts[2], ".json")
	if kind == "sessions" {
		return app, rest
	}
	return app + "-" + kind, rest
}

func chName(source, id string) string {
	app, kind, ok := strings.Cut(source, "-")
	if !ok {
		return "sessions/" + source + "/" + id + ".json"
	}
	if kind == "records" {
		return kind + "/" + app + "/" + id + ".json"
	}
	return kind + "/" + app + "/" + id
}

func (s ClickHouseSink) Put(ctx context.Context, name string, data []byte) error {
	return s.PutAll(ctx, map[string][]byte{name: data})
}

// PutAll inserts every file in one request, and the pictures sessions show.
func (s ClickHouseSink) PutAll(ctx context.Context, files map[string][]byte) error {
	if s.Password == "" {
		return errors.New("clickhouse: no password (AXON_CLICKHOUSE_PASSWORD)")
	}
	var rows bytes.Buffer
	enc := json.NewEncoder(&rows)
	var imgs []chImage
	for name, data := range files {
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
	source, id := chRow(name)
	out, err := s.query(ctx, "SELECT body FROM ailog.raw FINAL WHERE source = {s:String} AND id = {i:String} LIMIT 1 FORMAT RawBLOB",
		map[string]string{"s": source, "i": id}, nil)
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, os.ErrNotExist
	}
	return out, nil
}

func (s ClickHouseSink) List(ctx context.Context, prefix string) ([]string, error) {
	// The prefix names a kind and app ("live/", "records/axon/"): list that source.
	parts := strings.SplitN(strings.Trim(prefix, "/"), "/", 3)
	var sources []string
	switch {
	case len(parts) >= 2:
		src, _ := chRow(parts[0] + "/" + parts[1] + "/x")
		sources = []string{src}
	case parts[0] == "sessions":
		sources = []string{AppName()}
	default:
		sources = []string{AppName() + "-" + parts[0]}
	}
	var names []string
	for _, src := range sources {
		out, err := s.query(ctx, "SELECT DISTINCT id FROM ailog.raw WHERE source = {s:String} FORMAT TabSeparatedRaw",
			map[string]string{"s": src}, nil)
		if err != nil {
			return nil, err
		}
		for _, id := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if n := chName(src, id); id != "" && strings.HasPrefix(n, prefix) {
				names = append(names, n)
			}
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

// sentImages remembers what this process already stored, so a session pushed
// every 20 s sends each picture once.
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
	enc := json.NewEncoder(&rows)
	for _, im := range imgs {
		if _, done := sentImages.Load(im.path); done {
			continue
		}
		raw, err := os.ReadFile(im.path)
		if err != nil || len(raw) == 0 || len(raw) > 32<<20 {
			continue
		}
		body, mime := shrink(raw)
		sum := sha256.Sum256(body)
		if err := enc.Encode(map[string]string{"sha": hex.EncodeToString(sum[:]), "source": im.source, "session": im.session, "path": im.path, "mime": mime, "body": string(body)}); err != nil {
			return err
		}
		sentImages.Store(im.path, true)
	}
	if rows.Len() == 0 {
		return nil
	}
	_, err := s.query(ctx, "INSERT INTO ailog.images (sha, source, session, path, mime, body) FORMAT JSONEachRow", nil, rows.Bytes())
	return err
}
