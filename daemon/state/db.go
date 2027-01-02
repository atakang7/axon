package state

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// DB is the ClickHouse this machine's daemon signs in to.
type DB struct {
	URL, User, Password string
	Client              *http.Client // nil is a plain one
}

var dbClient = &http.Client{Timeout: time.Minute}

// ClickHouse reads parameter values in its escaped format.
var dbEscape = strings.NewReplacer(`\`, `\\`, "\t", `\t`, "\n", `\n`)

// SignIn puts the user and password on r.
func (d DB) SignIn(r *http.Request) {
	user := d.User
	if user == "" {
		user = "collector"
	}
	r.SetBasicAuth(user, d.Password)
}

// Query runs q, with body as the data it inserts, and returns the answer.
func (d DB) Query(ctx context.Context, q string, params map[string]string, body []byte) ([]byte, error) {
	v := url.Values{"query": {q}}
	for k, p := range params {
		v.Set("param_"+k, dbEscape.Replace(p))
	}
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(d.URL, "/")+"/?"+v.Encode(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	d.SignIn(req)
	client := d.Client
	if client == nil {
		client = dbClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("clickhouse read body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("clickhouse %d: %s", resp.StatusCode, strings.TrimSpace(string(out)))
	}
	return out, nil
}

// putFiles writes files to the table that keeps Axon's own state, by path.
func (d DB) putFiles(ctx context.Context, files map[string][]byte) error {
	if len(files) == 0 {
		return nil
	}
	var rows bytes.Buffer
	enc := json.NewEncoder(&rows)
	for path, body := range files {
		if err := enc.Encode(map[string]string{"path": path, "body": string(body)}); err != nil {
			return err
		}
	}
	_, err := d.Query(ctx, "INSERT INTO ailog.files (path, body) FORMAT JSONEachRow", nil, rows.Bytes())
	return err
}
