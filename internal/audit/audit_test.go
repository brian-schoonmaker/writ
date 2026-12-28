package audit_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brian-schoonmaker/writ/internal/audit"
)

func TestRedact(t *testing.T) {
	tests := []struct {
		name, in, want string
	}{
		{"plain args kept", `{"serviceId":"srv-1","limit":5}`, `{"limit":5,"serviceId":"srv-1"}`},
		{"secret-looking keys", `{"password":"p","apiKey":"k","api_key":"k","Authorization":"Bearer x","clientSecret":"s","privateKey":"pk"}`,
			`{"Authorization":"[REDACTED]","apiKey":"[REDACTED]","api_key":"[REDACTED]","clientSecret":"[REDACTED]","password":"[REDACTED]","privateKey":"[REDACTED]"}`},
		{"env var values but not keys", `{"envVars":[{"key":"DB_PASSWORD","value":"hunter2"}]}`,
			`{"envVars":[{"key":"DB_PASSWORD","value":"[REDACTED]"}]}`},
		{"nested tokens", `{"auth":{"token":"t","user":"u"}}`, `{"auth":{"token":"[REDACTED]","user":"u"}}`},
		{"more names", `{"connectionString":"x","cookie":"c","auth":"Basic x","pwd":"p","dsn":"d"}`,
			`{"auth":"[REDACTED]","connectionString":"[REDACTED]","cookie":"[REDACTED]","dsn":"[REDACTED]","pwd":"[REDACTED]"}`},
		{"password in a URL", `{"url":"postgres://u:hunter2@db/x"}`, `{"url":"postgres://u:[REDACTED]@db/x"}`},
		{"password in a query", `{"q":"host=db password='a b' user=u&token=abc"}`, `{"q":"host=db password=[REDACTED] user=u\u0026token=[REDACTED]"}`},
		{"a header", `{"headers":["X-Auth: Bearer abc123def456"]}`, `{"headers":["X-Auth: Bearer [REDACTED]"]}`},
		{"known tokens", `{"a":["ghp_0123456789abcdefghij","AKIAABCDEFGHIJKLMNOP","eyJhbGciOiJF.eyJzdWIiOiJh.c2ln","-----BEGIN PRIVATE KEY-----\nMC4\n-----END PRIVATE KEY-----\n"]}`,
			`{"a":["[REDACTED]","[REDACTED]","[REDACTED]","[REDACTED]\n"]}`},
		{"JSON in a string", `{"body":"{\"user\": \"u\", \"password\": \"hunter2\", \"n\": [{\"key\":\"K\",\"value\": {\"a\":1}}]}"}`,
			`{"body":"{\"user\": \"u\", \"password\": \"[REDACTED]\", \"n\": [{\"key\":\"K\",\"value\": \"[REDACTED]\"}]}"}`},
		{"JSON cut short", `{"body":"{\"password\": \"hunter2"}`, `{"body":"{\"password\": \"[REDACTED]\""}`},
		{"not secret", `{"a":"a basic understanding of bearer responsibilities","b":"https://example.com:8080/x@y","c":"[1, {x}]","d":"task-management-dashboard-page"}`,
			`{"a":"a basic understanding of bearer responsibilities","b":"https://example.com:8080/x@y","c":"[1, {x}]","d":"task-management-dashboard-page"}`},
		{"empty", ``, `{}`},
		{"invalid json not stored", `{"password":`, `{"_bytes":12,"_invalid":true}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := string(audit.Redact(json.RawMessage(tc.in))); got != tc.want {
				t.Errorf("Redact(%s)\n got  %s\n want %s", tc.in, got, tc.want)
			}
		})
	}
}

func TestRedactBounds(t *testing.T) {
	long := strings.Repeat("a", 2000)
	got := string(audit.Redact(json.RawMessage(`{"sql":"` + long + `"}`)))
	if len(got) > 600 || !strings.Contains(got, "…") {
		t.Errorf("long string not truncated: %d bytes", len(got))
	}

	var items []string
	for range 200 {
		items = append(items, `"`+strings.Repeat("b", 100)+`"`)
	}
	got = string(audit.Redact(json.RawMessage(`{"items":[` + strings.Join(items, ",") + `]}`)))
	if !strings.Contains(got, `"_truncated":true`) {
		t.Errorf("oversized args not summarized: %.80s…", got)
	}
}

// An agent chooses how much there is to search.
func TestRedactIsQuick(t *testing.T) {
	small := strings.Repeat(`"password=x https://a:b@c {",`, 100_000)
	for name, args := range map[string]string{
		"many strings":  `{"items":[` + small[:len(small)-1] + `]}`,
		"a long string": `{"text":"` + strings.Repeat("a://b:", 500_000) + `"}`,
		"deep JSON":     `{"text":"` + strings.Repeat("[", 3_000_000) + `"}`,
	} {
		start := time.Now()
		audit.Redact(json.RawMessage(args))
		var v map[string]any
		if err := json.Unmarshal([]byte(args), &v); err != nil {
			t.Fatal(err)
		}
		if _, _, err := audit.Review(v); !errors.Is(err, audit.ErrTooLongToReview) {
			t.Errorf("%s: %v", name, err)
		}
		if took := time.Since(start); took > 5*time.Second {
			t.Errorf("%s took %s", name, took)
		}
	}
}

func TestFilesAreTheOwnersOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.db")
	for _, existing := range []bool{false, true} {
		if existing { // as an earlier version left it
			if err := os.Chmod(path, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		db, err := audit.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Begin(context.Background(), &audit.Event{Tool: "t"}); err != nil {
			t.Fatal(err)
		}
		for _, f := range []string{path, path + "-wal", path + "-shm"} {
			if st, err := os.Stat(f); err != nil || st.Mode().Perm() != 0o600 {
				t.Errorf("existing=%t %s: %v, %v", existing, filepath.Base(f), st.Mode(), err)
			}
		}
		_ = db.Close()
	}
}

func openDB(t *testing.T) *audit.SQLite {
	t.Helper()
	db, err := audit.Open(filepath.Join(t.TempDir(), "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestSQLiteBeginFinishList(t *testing.T) {
	ctx := context.Background()
	db := openDB(t)

	for i, tool := range []string{"list_items", "create_item", "delete_item"} {
		ev := &audit.Event{Upstream: "fake", Session: "s1", Client: "c/1", Tool: tool, Args: json.RawMessage(`{}`)}
		if err := db.Begin(ctx, ev); err != nil {
			t.Fatal(err)
		}
		if ev.ID != int64(i+1) || ev.Outcome != audit.Started {
			t.Fatalf("after Begin: id=%d outcome=%s", ev.ID, ev.Outcome)
		}
		ev.Outcome, ev.DurationMS = audit.OK, 7
		if tool == "delete_item" {
			ev.Outcome, ev.Error = audit.ToolError, "not found"
		}
		if err := db.Finish(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}

	all, err := db.List(ctx, audit.Query{})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 || all[0].Tool != "list_items" || all[2].Tool != "delete_item" {
		t.Fatalf("want 3 events oldest first, got %+v", all)
	}
	if all[2].Outcome != audit.ToolError || all[2].Error != "not found" || all[0].DurationMS != 7 {
		t.Errorf("finish not persisted: %+v", all[2])
	}

	last, _ := db.List(ctx, audit.Query{Limit: 2})
	if len(last) != 2 || last[0].ID != 2 || last[1].ID != 3 {
		t.Errorf("Limit=2 should return the newest two, oldest first: %+v", last)
	}
	after, _ := db.List(ctx, audit.Query{AfterID: 1})
	if len(after) != 2 || after[0].ID != 2 {
		t.Errorf("AfterID=1: %+v", after)
	}
	errs, _ := db.List(ctx, audit.Query{Outcome: audit.ToolError})
	if len(errs) != 1 || errs[0].Tool != "delete_item" {
		t.Errorf("outcome filter: %+v", errs)
	}
	byTool, _ := db.List(ctx, audit.Query{Tool: "create_item"})
	if len(byTool) != 1 {
		t.Errorf("tool filter: %+v", byTool)
	}
}

func TestSQLitePersistsAcrossReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.db")
	db, err := audit.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ev := &audit.Event{Upstream: "fake", Tool: "list_items", Args: json.RawMessage(`{}`)}
	if err := db.Begin(context.Background(), ev); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	db, err = audit.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	got, _ := db.List(context.Background(), audit.Query{})
	if len(got) != 1 || got[0].Tool != "list_items" {
		t.Fatalf("event lost across reopen: %+v", got)
	}
}

func TestHandler(t *testing.T) {
	db := openDB(t)
	_ = db.Begin(context.Background(), &audit.Event{Upstream: "fake", Tool: "list_items", Args: json.RawMessage(`{}`)})
	ts := httptest.NewServer(audit.Handler(db))
	defer ts.Close()

	resp, err := http.Get(ts.URL + "?limit=5")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var body struct{ Events []audit.Event }
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if len(body.Events) != 1 || body.Events[0].Tool != "list_items" {
		t.Fatalf("got %+v", body.Events)
	}

	bad, _ := http.Get(ts.URL + "?limit=-1")
	_ = bad.Body.Close()
	if bad.StatusCode != http.StatusBadRequest {
		t.Errorf("limit=-1: status %d, want 400", bad.StatusCode)
	}
}

// A file with another layout is refused, not half used.
func TestRefusesAnotherLayout(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	old, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`CREATE TABLE events (id INTEGER PRIMARY KEY, tool TEXT NOT NULL, outcome TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	_ = old.Close()
	if _, err := audit.Open(path); err == nil || !strings.Contains(err.Error(), path) {
		t.Errorf("Open: %v", err)
	}
	if _, err := audit.OpenReadOnly(path); err == nil || !strings.Contains(err.Error(), "no hash chain") {
		t.Errorf("OpenReadOnly: %v", err)
	}
}

// Each reads every event oldest first, across pages.
func TestEachPagesFromTheStart(t *testing.T) {
	db, err := audit.Open(filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ctx := context.Background()
	for range 2501 {
		if err := db.Begin(ctx, &audit.Event{Upstream: "u", Tool: "t", Args: json.RawMessage(`{}`)}); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	var last int64
	err = audit.Each(ctx, db, time.Time{}, func(ev audit.Event) error {
		if ev.ID <= last {
			t.Fatalf("out of order: %d after %d", ev.ID, last)
		}
		last = ev.ID
		n++
		return nil
	})
	if err != nil || n != 2501 || last != 2501 {
		t.Fatalf("n=%d last=%d err=%v", n, last, err)
	}
}

func TestReviewShowsEverythingOrSaysSo(t *testing.T) {
	shown, hidden, err := audit.Review(map[string]any{
		"id":      strings.Repeat("a", 2000) + "TAIL",
		"url":     "https://u:hunter2@example.com and [REDACTED]",
		"envVars": []any{map[string]any{"key": "DB", "value": "s3cret"}, map[string]any{"key": "X", "value": "y"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(shown), "aTAIL") || strings.Contains(string(shown), "s3cret") || strings.Contains(string(shown), "hunter2") {
		t.Errorf("want long values whole and secrets out: %s", shown)
	}
	if got := strings.Join(hidden, " "); got != "envVars[0].value envVars[1].value url" {
		t.Errorf("hidden = %q", got)
	}
	if _, _, err := audit.Review(map[string]any{"id": strings.Repeat("a", audit.MaxReviewBytes)}); !errors.Is(err, audit.ErrTooLongToReview) {
		t.Errorf("arguments nobody can read in full must be refused, got %v", err)
	}
	// The paths of hidden values count too: one long key repeats in each.
	secrets := map[string]any{}
	for i := range 20 {
		secrets[fmt.Sprintf("token%d", i)] = "x"
	}
	if _, _, err := audit.Review(map[string]any{strings.Repeat("k", 2000): secrets}); !errors.Is(err, audit.ErrTooLongToReview) {
		t.Errorf("a list of hidden values nobody can read, got %v", err)
	}
}

func TestEachSince(t *testing.T) {
	db, err := audit.Open(filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ctx := context.Background()
	since := time.Date(2026, 11, 1, 12, 0, 0, 500_000_000, time.UTC)
	// More than a page on each side, and some within the second itself.
	for i := range 3000 {
		at := since.Add(time.Duration(i-1500) * 100 * time.Millisecond)
		if err := db.Begin(ctx, &audit.Event{Time: at.In(time.FixedZone("", -5*3600)), Upstream: "u", Tool: "t", Args: json.RawMessage(`{}`)}); err != nil {
			t.Fatal(err)
		}
	}
	var got []int64
	if err := audit.Each(ctx, db, since, func(ev audit.Event) error { got = append(got, ev.ID); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1500 || got[0] != 1501 || got[1499] != 3000 {
		t.Errorf("%d events, from %v", len(got), got[:min(3, len(got))])
	}
	stop := errors.New("stop")
	if err := audit.Each(ctx, db, since, func(audit.Event) error { return stop }); !errors.Is(err, stop) {
		t.Errorf("err = %v", err)
	}
}

func TestComplete(t *testing.T) {
	for args, want := range map[string]bool{
		`{}`: true,
		`{"id":"srv-1","n":1,"list":["a",{"b":null}]}`:     true,
		`{"note":"cut…"}`:                                  true, // the agent's own ellipsis
		`{"envVars":[{"key":"A","value":"s"}]}`:            false,
		`{"url":"https://u:p@example.com"}`:                false,
		`{"note":"` + strings.Repeat("x", 600) + `"}`:      false,
		`{"list":["` + strings.Repeat("é ", 9<<10) + `"]}`: false,
		`not json`: false,
	} {
		if got := audit.Complete(audit.Redact(json.RawMessage(args))); got != want {
			t.Errorf("%.60s: %v", args, got)
		}
	}
}
