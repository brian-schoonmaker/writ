package audit

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"time"

	_ "modernc.org/sqlite" // pure-Go SQLite driver; no cgo needed
)

const schema = `
CREATE TABLE IF NOT EXISTS events (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	time        TEXT    NOT NULL,
	upstream    TEXT    NOT NULL,
	session     TEXT    NOT NULL,
	client      TEXT    NOT NULL,
	tool        TEXT    NOT NULL,
	args        TEXT    NOT NULL,
	outcome     TEXT    NOT NULL,
	error       TEXT    NOT NULL DEFAULT '',
	duration_ms INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS events_tool ON events(tool);
CREATE INDEX IF NOT EXISTS events_outcome ON events(outcome);
`

// migrations add columns introduced after slice 3, so existing audit files
// keep working. Each runs only if its column is missing.
var migrations = []struct{ column, ddl string }{
	{"class", `ALTER TABLE events ADD COLUMN class TEXT NOT NULL DEFAULT ''`},
	{"decision_id", `ALTER TABLE events ADD COLUMN decision_id TEXT NOT NULL DEFAULT ''`},
	{"policy_revision", `ALTER TABLE events ADD COLUMN policy_revision TEXT NOT NULL DEFAULT ''`},
	{"resources", `ALTER TABLE events ADD COLUMN resources TEXT NOT NULL DEFAULT ''`},
	{"approval_id", `ALTER TABLE events ADD COLUMN approval_id TEXT NOT NULL DEFAULT ''`},
	{"approver", `ALTER TABLE events ADD COLUMN approver TEXT NOT NULL DEFAULT ''`},
	{"agent", `ALTER TABLE events ADD COLUMN agent TEXT NOT NULL DEFAULT ''`},
	{"on_behalf_of", `ALTER TABLE events ADD COLUMN on_behalf_of TEXT NOT NULL DEFAULT ''`},
	{"token_id", `ALTER TABLE events ADD COLUMN token_id TEXT NOT NULL DEFAULT ''`},
}

// SQLite is a Log backed by a SQLite file.
type SQLite struct{ db *sql.DB }

// Open opens (creating if needed) the audit database at path.
func Open(path string) (*SQLite, error) {
	dsn := "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open audit db: %w", err)
	}
	// One connection serializes writes and avoids SQLITE_BUSY between them.
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("init audit db %s: %w", path, err)
	}
	if err := migrate(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate audit db %s: %w", path, err)
	}
	return &SQLite{db: db}, nil
}

func migrate(db *sql.DB) error {
	rows, err := db.Query(`SELECT name FROM pragma_table_info('events')`)
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			_ = rows.Close()
			return err
		}
		have[name] = true
	}
	_ = rows.Close()
	for _, m := range migrations {
		if !have[m.column] {
			if _, err := db.Exec(m.ddl); err != nil {
				return err
			}
		}
	}
	return nil
}

// Close implements Log.
func (s *SQLite) Close() error { return s.db.Close() }

// Begin implements Log.
func (s *SQLite) Begin(ctx context.Context, ev *Event) error {
	if ev.Time.IsZero() {
		ev.Time = time.Now()
	}
	if ev.Outcome == "" {
		ev.Outcome = Started
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO events (time, upstream, session, client, tool, class, args, outcome, error, duration_ms, decision_id, policy_revision, resources, approval_id, approver, agent, on_behalf_of, token_id)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ev.Time.UTC().Format(time.RFC3339Nano), ev.Upstream, ev.Session, ev.Client, ev.Tool, ev.Class,
		string(ev.Args), string(ev.Outcome), ev.Error, ev.DurationMS, ev.DecisionID, ev.PolicyRevision, string(ev.Resources), ev.ApprovalID, ev.Approver, ev.Agent, ev.OnBehalfOf, ev.TokenID)
	if err != nil {
		return fmt.Errorf("record audit event: %w", err)
	}
	ev.ID, err = res.LastInsertId()
	return err
}

// Finish implements Log.
func (s *SQLite) Finish(ctx context.Context, ev *Event) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE events SET class = ?, outcome = ?, error = ?, duration_ms = ?, decision_id = ?, policy_revision = ?, resources = ?, approval_id = ?, approver = ? WHERE id = ?`,
		ev.Class, string(ev.Outcome), ev.Error, ev.DurationMS, ev.DecisionID, ev.PolicyRevision, string(ev.Resources), ev.ApprovalID, ev.Approver, ev.ID)
	if err != nil {
		return fmt.Errorf("finish audit event %d: %w", ev.ID, err)
	}
	return nil
}

// List implements Log.
func (s *SQLite) List(ctx context.Context, q Query) ([]Event, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 1000)

	where, args := "WHERE id > ?", []any{q.AfterID}
	if q.Tool != "" {
		where += " AND tool = ?"
		args = append(args, q.Tool)
	}
	if q.Outcome != "" {
		where += " AND outcome = ?"
		args = append(args, string(q.Outcome))
	}
	order := "ASC"
	if q.AfterID == 0 {
		order = "DESC" // newest N, reversed below
	}
	args = append(args, limit)

	// Only constant fragments are concatenated; every value is a placeholder.
	query := `SELECT id, time, upstream, session, client, tool, class, args, outcome, error, duration_ms, decision_id, policy_revision, resources, approval_id, approver, agent, on_behalf_of, token_id` + //nolint:gosec // constant fragments only
		` FROM events ` + where + ` ORDER BY id ` + order + ` LIMIT ?`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list audit events: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []Event
	for rows.Next() {
		var ev Event
		var ts, argsText, outcome, resources string
		if err := rows.Scan(&ev.ID, &ts, &ev.Upstream, &ev.Session, &ev.Client, &ev.Tool, &ev.Class,
			&argsText, &outcome, &ev.Error, &ev.DurationMS, &ev.DecisionID, &ev.PolicyRevision, &resources, &ev.ApprovalID, &ev.Approver, &ev.Agent, &ev.OnBehalfOf, &ev.TokenID); err != nil {
			return nil, err
		}
		ev.Time, _ = time.Parse(time.RFC3339Nano, ts)
		ev.Args = []byte(argsText)
		if resources != "" {
			ev.Resources = []byte(resources)
		}
		ev.Outcome = Outcome(outcome)
		out = append(out, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if q.AfterID == 0 {
		slices.Reverse(out)
	}
	return out, nil
}
