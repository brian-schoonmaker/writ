package audit_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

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

// An audit file created by slice 3 (before class/decision columns existed)
// opens, keeps its events, and accepts new ones.
func TestMigratesSlice3Schema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	old, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = old.Exec(`CREATE TABLE events (
		id INTEGER PRIMARY KEY AUTOINCREMENT, time TEXT NOT NULL, upstream TEXT NOT NULL,
		session TEXT NOT NULL, client TEXT NOT NULL, tool TEXT NOT NULL, args TEXT NOT NULL,
		outcome TEXT NOT NULL, error TEXT NOT NULL DEFAULT '', duration_ms INTEGER NOT NULL DEFAULT 0);
		INSERT INTO events (time, upstream, session, client, tool, args, outcome)
		VALUES ('2026-11-28T00:00:00Z', 'render', 's', 'c', 'list_services', '{}', 'ok');`)
	if err != nil {
		t.Fatal(err)
	}
	_ = old.Close()

	db, err := audit.Open(path)
	if err != nil {
		t.Fatalf("open slice-3 file: %v", err)
	}
	defer func() { _ = db.Close() }()
	ev := &audit.Event{Upstream: "render", Tool: "trigger_deploy", Class: "destructive", Args: json.RawMessage(`{}`), DecisionID: "d1"}
	if err := db.Begin(context.Background(), ev); err != nil {
		t.Fatal(err)
	}
	got, _ := db.List(context.Background(), audit.Query{})
	if len(got) != 2 || got[0].Tool != "list_services" || got[0].Class != "" || got[1].Class != "destructive" || got[1].DecisionID != "d1" {
		t.Fatalf("after migration: %+v", got)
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
	err = audit.Each(ctx, db, func(ev audit.Event) {
		if ev.ID <= last {
			t.Fatalf("out of order: %d after %d", ev.ID, last)
		}
		last = ev.ID
		n++
	})
	if err != nil || n != 2501 || last != 2501 {
		t.Fatalf("n=%d last=%d err=%v", n, last, err)
	}
}

func TestReviewShowsEverythingOrSaysSo(t *testing.T) {
	shown, hidden, err := audit.Review(map[string]any{
		"id":      strings.Repeat("a", 2000) + "TAIL",
		"envVars": []any{map[string]any{"key": "DB", "value": "s3cret"}, map[string]any{"key": "X", "value": "y"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(shown), "aTAIL") || strings.Contains(string(shown), "s3cret") {
		t.Errorf("want long values whole and secrets out: %s", shown)
	}
	if got := strings.Join(hidden, " "); got != "envVars[0].value envVars[1].value" {
		t.Errorf("hidden = %q", got)
	}
	if _, _, err := audit.Review(map[string]any{"id": strings.Repeat("a", audit.MaxReviewBytes)}); !errors.Is(err, audit.ErrTooLongToReview) {
		t.Errorf("arguments nobody can read in full must be refused, got %v", err)
	}
}
