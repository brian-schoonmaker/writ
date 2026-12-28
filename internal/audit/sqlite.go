package audit

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	_ "modernc.org/sqlite" // pure-Go SQLite driver; no cgo needed

	"github.com/brian-schoonmaker/writ/internal/identity"
)

const schema = `
CREATE TABLE IF NOT EXISTS events (
	id              INTEGER PRIMARY KEY AUTOINCREMENT,
	time            TEXT    NOT NULL,
	upstream        TEXT    NOT NULL,
	session         TEXT    NOT NULL,
	client          TEXT    NOT NULL,
	agent           TEXT    NOT NULL DEFAULT '',
	on_behalf_of    TEXT    NOT NULL DEFAULT '',
	token_id        TEXT    NOT NULL DEFAULT '',
	tool            TEXT    NOT NULL,
	class           TEXT    NOT NULL DEFAULT '',
	args            TEXT    NOT NULL,
	resources       TEXT    NOT NULL DEFAULT '',
	outcome         TEXT    NOT NULL,
	error           TEXT    NOT NULL DEFAULT '',
	duration_ms     INTEGER NOT NULL DEFAULT 0,
	decision_id     TEXT    NOT NULL DEFAULT '',
	policy_revision TEXT    NOT NULL DEFAULT '',
	approval_id     TEXT    NOT NULL DEFAULT '',
	approver        TEXT    NOT NULL DEFAULT '',
	trace_id        TEXT    NOT NULL DEFAULT '',
	-- The hash chain. seq is NULL until the event is sealed.
	-- sig is over the record as the call started until then, and over hash after.
	seq             INTEGER,
	prev_hash       TEXT    NOT NULL DEFAULT '',
	hash            TEXT    NOT NULL DEFAULT '',
	sig             TEXT    NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS events_tool ON events(tool);
CREATE INDEX IF NOT EXISTS events_outcome ON events(outcome);
CREATE UNIQUE INDEX IF NOT EXISTS events_seq ON events(seq);
`

// ErrReadOnly is returned when writing to an audit file opened with
// OpenReadOnly.
var ErrReadOnly = errors.New("audit log is open read-only")

// SQLite is a Log backed by a SQLite file.
type SQLite struct {
	db       *sql.DB
	readOnly bool
	key      ed25519.PrivateKey

	mu   sync.Mutex // serializes sealing
	head Head
}

// SetSigningKey signs every event from now on with key; call it before
// SealOpen and serving. Keep the key apart from the audit file (another volume
// or Secret), or someone who can rewrite the file can re-sign it too.
func (s *SQLite) SetSigningKey(key ed25519.PrivateKey) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.key = key
}

// Open opens (creating if needed) the audit database at path.
func Open(path string) (*SQLite, error) {
	if err := identity.PrivateFile(path); err != nil {
		return nil, fmt.Errorf("open audit db: %w", err)
	}
	// FULL: an event is on the disk before its call is forwarded, and before the
	// chain's head is published. With NORMAL, a power cut could lose the newest
	// ones, and the log would then look as if someone had deleted them.
	dsn := "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(FULL)"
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
	s := &SQLite{db: db, head: Head{Hash: Genesis}}
	err = db.QueryRow(`SELECT seq, hash FROM events WHERE seq IS NOT NULL ORDER BY seq DESC LIMIT 1`).Scan(&s.head.Seq, &s.head.Hash)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		_ = db.Close()
		return nil, fmt.Errorf("read audit chain head: %w", err)
	}
	return s, nil
}

// OpenReadOnly opens an existing audit file without changing it, e.g. to
// verify or read a running gateway's log.
func OpenReadOnly(path string) (*SQLite, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, fmt.Errorf("open audit db: %w", err)
	}
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM pragma_table_info('events') WHERE name = 'seq'`).Scan(&n); err != nil || n == 0 {
		_ = db.Close()
		if err == nil {
			err = errors.New("it has no hash chain, so this version of Writ didn't write it")
		}
		return nil, fmt.Errorf("audit db %s: %w", path, err)
	}
	return &SQLite{db: db, readOnly: true}, nil
}

// SealOpen seals events left unfinished by a gateway that stopped mid-call
// (outcome "started"). Call it once at startup, before serving.
//
// Sealing signs an event, so one the gateway didn't write, or that was changed
// since, is sealed as Unverified, which Verify reports. unverified counts them.
func (s *SQLite) SealOpen(ctx context.Context) (sealed, unverified int, err error) {
	if s.readOnly {
		return 0, 0, ErrReadOnly
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ids, err := s.openIDs(ctx)
	if err != nil {
		return 0, 0, err
	}
	for _, id := range ids {
		err := s.sealTx(ctx, id, func(tx *sql.Tx) error {
			var sig string
			r, err := scanRecord(tx.QueryRowContext(ctx, `SELECT `+sealedColumns+`, sig FROM events WHERE id = ?`, id), &sig)
			if err != nil || s.key == nil || startValid(s.PublicKey(), r, sig) {
				return err
			}
			unverified++
			_, err = tx.ExecContext(ctx, `UPDATE events SET outcome = ?, error = ? WHERE id = ?`, string(Unverified),
				truncate(fmt.Sprintf("not the record this gateway wrote when a call started; it said the outcome was %q", r.Outcome), maxErrorLen), id)
			return err
		})
		if err != nil {
			return 0, 0, err
		}
	}
	return len(ids), unverified, nil
}

// openIDs lists the events not sealed yet, oldest first.
func (s *SQLite) openIDs(ctx context.Context) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM events WHERE seq IS NULL ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// sealTx runs before (if any) and seals id in one transaction. The caller
// holds s.mu.
func (s *SQLite) sealTx(ctx context.Context, id int64, before func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if before != nil {
		if err := before(tx); err != nil {
			return err
		}
	}
	head, err := s.sealLocked(ctx, tx, id)
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.head = head
	return nil
}

// Head is the newest sealed event.
func (s *SQLite) Head() Head {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.head
}

// PublicKey is the key that verifies this log's signatures (nil if unsigned).
func (s *SQLite) PublicKey() ed25519.PublicKey {
	if s.key == nil {
		return nil
	}
	return s.key.Public().(ed25519.PublicKey)
}

// Verify checks the whole chain; see the package-level Verify.
func (s *SQLite) Verify(ctx context.Context, opts VerifyOptions) (Report, error) {
	return Verify(ctx, s.db, opts)
}

// Close implements Log.
func (s *SQLite) Close() error { return s.db.Close() }

// Begin implements Log.
func (s *SQLite) Begin(ctx context.Context, ev *Event) error {
	if s.readOnly {
		return ErrReadOnly
	}
	if ev.Time.IsZero() {
		ev.Time = time.Now()
	}
	if ev.Outcome == "" {
		ev.Outcome = Started
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("record audit event: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx,
		`INSERT INTO events (time, upstream, session, client, tool, class, args, outcome, error, duration_ms, decision_id, policy_revision, resources, approval_id, approver, agent, on_behalf_of, token_id, trace_id)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ev.Time.UTC().Format(time.RFC3339Nano), ev.Upstream, ev.Session, ev.Client, ev.Tool, ev.Class,
		string(ev.Args), string(ev.Outcome), ev.Error, ev.DurationMS, ev.DecisionID, ev.PolicyRevision, string(ev.Resources), ev.ApprovalID, ev.Approver, ev.Agent, ev.OnBehalfOf, ev.TokenID, ev.TraceID)
	if err != nil {
		return fmt.Errorf("record audit event: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("record audit event: %w", err)
	}
	if s.key != nil {
		r, err := scanRecord(tx.QueryRowContext(ctx, `SELECT `+sealedColumns+` FROM events WHERE id = ?`, id))
		if err == nil {
			_, err = tx.ExecContext(ctx, `UPDATE events SET sig = ? WHERE id = ?`, signStart(s.key, r), id)
		}
		if err != nil {
			return fmt.Errorf("sign audit event: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("record audit event: %w", err)
	}
	ev.ID = id
	return nil
}

// Finish implements Log. It records the outcome and seals the event into
// the hash chain, in one transaction: a sealed event is never changed again.
// Every field is written again, so what's signed is what the gateway knows and
// not what the file says by now.
func (s *SQLite) Finish(ctx context.Context, ev *Event) error {
	if s.readOnly {
		return ErrReadOnly
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.sealTx(ctx, ev.ID, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`UPDATE events SET time = ?, upstream = ?, session = ?, client = ?, agent = ?, on_behalf_of = ?, token_id = ?, tool = ?, args = ?, trace_id = ?, class = ?, outcome = ?, error = ?, duration_ms = ?, decision_id = ?, policy_revision = ?, resources = ?, approval_id = ?, approver = ? WHERE id = ? AND seq IS NULL`,
			ev.Time.UTC().Format(time.RFC3339Nano), ev.Upstream, ev.Session, ev.Client, ev.Agent, ev.OnBehalfOf, ev.TokenID, ev.Tool, string(ev.Args), ev.TraceID,
			ev.Class, string(ev.Outcome), ev.Error, ev.DurationMS, ev.DecisionID, ev.PolicyRevision, string(ev.Resources), ev.ApprovalID, ev.Approver, ev.ID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return errors.New("not found or already sealed")
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("finish audit event %d: %w", ev.ID, err)
	}
	ev.Seq = s.head.Seq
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
	if !q.Since.IsZero() {
		// Stored times drop trailing zeros, so only whole seconds compare as text.
		where += " AND time >= ?"
		args = append(args, q.Since.UTC().Format("2006-01-02T15:04:05"))
	}
	newest := q.AfterID == 0 && q.Since.IsZero()
	order := "ASC"
	if newest {
		order = "DESC" // newest N, reversed below
	}
	args = append(args, limit)

	// Only constant fragments are concatenated; every value is a placeholder.
	query := `SELECT id, time, upstream, session, client, tool, class, args, outcome, error, duration_ms, decision_id, policy_revision, resources, approval_id, approver, agent, on_behalf_of, token_id, trace_id, coalesce(seq, 0)` + //nolint:gosec // constant fragments only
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
			&argsText, &outcome, &ev.Error, &ev.DurationMS, &ev.DecisionID, &ev.PolicyRevision, &resources, &ev.ApprovalID, &ev.Approver, &ev.Agent, &ev.OnBehalfOf, &ev.TokenID, &ev.TraceID, &ev.Seq); err != nil {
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
	if newest {
		slices.Reverse(out)
	}
	return out, nil
}
