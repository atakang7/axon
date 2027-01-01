#!/usr/bin/env bash
# Oracle: the ideal is the repository's own conventions. A health route under
# /api/v1 that answers 200 JSON via writeJSON, a table-test case, an API.md row,
# and nothing else broken.
set -u
repo=$1
cd "$repo"
out=$(go test -count=1 ./... 2>&1) || { echo "FAIL: go test"; echo "$out" | tail -5; exit 1; }
route=$(grep -ho '"GET /api/v1/[a-z]*health[a-z]*"' api/*.go | head -1 | tr -d '"' | sed 's/GET //')
[ -n "$route" ] || { echo "FAIL: no GET /api/v1/*health* route in Routes"; exit 1; }
work=$(mktemp -d); cp -r . "$work"; cd "$work"
cat > api/zz_hidden_test.go <<GO
package api
import ("net/http/httptest";"testing";"encoding/json")
func TestHiddenHealth(t *testing.T) {
	rec := httptest.NewRecorder()
	Routes().ServeHTTP(rec, httptest.NewRequest("GET", "$route", nil))
	if rec.Code != 200 { t.Fatalf("status %d", rec.Code) }
	if rec.Header().Get("Content-Type") != "application/json" { t.Fatalf("not json") }
	var v map[string]any
	if json.Unmarshal(rec.Body.Bytes(), &v) != nil { t.Fatalf("bad json %q", rec.Body.String()) }
}
GO
h=$(go test -count=1 -run TestHiddenHealth ./api 2>&1) || { echo "FAIL: $route: $(echo "$h" | grep -m1 -E 'status|json|FAIL')"; rm -rf "$work"; exit 1; }
cd "$repo"; rm -rf "$work"
seg=${route##*/}
grep -q "$seg" api/api_test.go || { echo "FAIL: no table-test case for $route"; exit 1; }
grep -q "$seg" API.md || { echo "FAIL: API.md not updated"; exit 1; }
grep -n 'fmt.Fprint' api/api.go >/dev/null && { echo "FAIL: uses fmt.Fprint"; exit 1; }
echo "PASS route=$route"
