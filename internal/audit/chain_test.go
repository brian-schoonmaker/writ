package audit

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func newKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// chainOf writes n finished calls and returns the open log and its path.
func chainOf(t *testing.T, n int, key ed25519.PrivateKey) (*SQLite, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "audit.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	db.SetSigningKey(key)
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	for i := range n {
		ev := &Event{Upstream: "render", Tool: "trigger_deploy", Agent: "deploy-bot", Args: json.RawMessage(`{"serviceId":"srv-1"}`)}
		if err := db.Begin(ctx, ev); err != nil {
			t.Fatal(err)
		}
		ev.Outcome, ev.Approver = OK, "bob@example.com"
		if err := db.Finish(ctx, ev); err != nil {
			t.Fatal(err)
		}
		if ev.Seq != int64(i+1) {
			t.Fatalf("event %d sealed as seq %d", i+1, ev.Seq)
		}
	}
	return db, path
}

func verify(t *testing.T, db *SQLite, opts VerifyOptions) Report {
	t.Helper()
	rep, err := db.Verify(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func kinds(rep Report) string {
	var k []string
	for _, p := range rep.Problems {
		k = append(k, p.Kind)
	}
	return strings.Join(k, ",")
}

func TestChainVerifies(t *testing.T) {
	key := newKey(t)
	db, _ := chainOf(t, 5, key)
	rep := verify(t, db, VerifyOptions{PublicKey: key.Public().(ed25519.PublicKey)})
	if !rep.OK || rep.Sealed != 5 || rep.Head.Seq != 5 || rep.Head != db.Head() || !rep.Signed {
		t.Fatalf("intact log: %+v (head %v)", rep, db.Head())
	}
	all, _ := db.List(context.Background(), Query{})
	if all[4].Seq != 5 {
		t.Errorf("List: seq %d, want 5", all[4].Seq)
	}
}

func TestTamperingIsDetected(t *testing.T) {
	key := newKey(t)
	pub := key.Public().(ed25519.PublicKey)
	tests := []struct {
		name   string
		tamper func(t *testing.T, db *SQLite)
		opts   VerifyOptions
		want   string
	}{
		{"edit a field", func(t *testing.T, db *SQLite) {
			exec(t, db, `UPDATE events SET approver = 'mallory@example.net' WHERE id = 3`)
		}, VerifyOptions{PublicKey: pub}, ProblemChanged},
		{"edit the arguments", func(t *testing.T, db *SQLite) {
			exec(t, db, `UPDATE events SET args = '{"serviceId":"srv-2"}' WHERE id = 2`)
		}, VerifyOptions{}, ProblemChanged},
		{"delete an event", func(t *testing.T, db *SQLite) {
			exec(t, db, `DELETE FROM events WHERE id = 2`)
		}, VerifyOptions{PublicKey: pub}, ProblemMissing},
		{"delete and renumber", func(t *testing.T, db *SQLite) {
			exec(t, db, `DELETE FROM events WHERE id = 2`)
			exec(t, db, `UPDATE events SET seq = seq - 1 WHERE seq > 2`)
		}, VerifyOptions{}, ProblemMissing},
		{"edit and recompute every hash, without the key", func(t *testing.T, db *SQLite) {
			exec(t, db, `UPDATE events SET approver = 'mallory@example.net' WHERE id = 3`)
			rehash(t, db)
		}, VerifyOptions{PublicKey: pub}, ProblemSignature},
		{"delete the newest events", func(t *testing.T, db *SQLite) {
			exec(t, db, `DELETE FROM events WHERE seq > 3`)
		}, VerifyOptions{PublicKey: pub, Expect: &Head{Seq: 5}}, ProblemTruncated},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			db, _ := chainOf(t, 5, key)
			if tc.opts.Expect != nil {
				tc.opts.Expect.Hash = db.Head().Hash
			}
			tc.tamper(t, db)
			rep := verify(t, db, tc.opts)
			if rep.OK || !strings.Contains(kinds(rep), tc.want) {
				t.Fatalf("want a %q problem, got %+v", tc.want, rep)
			}
		})
	}
}

// Recomputing the chain is possible without the key; only signatures (or a
// head kept elsewhere) catch it.
func TestRehashWithoutKeyPassesHashCheckOnly(t *testing.T) {
	key := newKey(t)
	db, _ := chainOf(t, 3, key)
	old := db.Head()
	exec(t, db, `UPDATE events SET approver = 'mallory@example.net' WHERE id = 2`)
	rehash(t, db)
	if rep := verify(t, db, VerifyOptions{}); !rep.OK {
		t.Fatalf("hash-only verify should pass a fully recomputed chain: %+v", rep)
	}
	if rep := verify(t, db, VerifyOptions{Expect: &old}); rep.OK {
		t.Fatal("a head recorded earlier should catch the rewrite")
	}
}

func TestSealOpenAndReopen(t *testing.T) {
	key := newKey(t)
	db, path := chainOf(t, 2, key)
	ctx := context.Background()
	// A call that never finished (the gateway stopped).
	if err := db.Begin(ctx, &Event{Upstream: "render", Tool: "list_services", Args: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	if rep := verify(t, db, VerifyOptions{}); !rep.OK || rep.Open != 1 || rep.Sealed != 2 {
		t.Fatalf("open call: %+v", rep)
	}
	_ = db.Close()

	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	db.SetSigningKey(key)
	defer func() { _ = db.Close() }()
	if db.Head().Seq != 2 {
		t.Fatalf("head after reopen: %v", db.Head())
	}
	n, unverified, err := db.SealOpen(ctx)
	if err != nil || n != 1 || unverified != 0 {
		t.Fatalf("SealOpen: %d (%d unverified), %v", n, unverified, err)
	}
	ev := &Event{Upstream: "render", Tool: "list_services", Args: json.RawMessage(`{}`)}
	_ = db.Begin(ctx, ev)
	ev.Outcome = OK
	if err := db.Finish(ctx, ev); err != nil {
		t.Fatal(err)
	}
	rep := verify(t, db, VerifyOptions{PublicKey: key.Public().(ed25519.PublicKey)})
	if !rep.OK || rep.Sealed != 4 || rep.Open != 0 {
		t.Fatalf("after reopen: %+v", rep)
	}
	if err := db.Finish(ctx, ev); err == nil {
		t.Error("a sealed event must not be finished again")
	}
}

// Someone who can write the file but not sign mustn't get the gateway to sign
// for them, by leaving events for it to seal when it starts.
func TestSealOpenDoesNotVouchForOthersEvents(t *testing.T) {
	forged := `INSERT INTO events (time, upstream, session, client, tool, args, outcome, approver) VALUES ('2026-11-01T00:00:00Z', 'render', '', '', 'delete_service', '{}', 'ok', 'bob@example.com')`
	for name, tamper := range map[string]string{
		"added":                        forged,
		"added, with a signature":      forged + `; UPDATE events SET sig = (SELECT sig FROM events WHERE id = 3) WHERE id = 4`,
		"unfinished and changed":       `UPDATE events SET tool = 'delete_service' WHERE id = 3`,
		"unfinished and given an end":  `UPDATE events SET outcome = 'denied' WHERE id = 3`,
		"newest unsealed and changed":  `UPDATE events SET seq = NULL, approver = 'mallory@example.net' WHERE id = 2`,
		"newest unsealed, not changed": `UPDATE events SET seq = NULL WHERE id = 2`,
	} {
		t.Run(name, func(t *testing.T) {
			key := newKey(t)
			pub := key.Public().(ed25519.PublicKey)
			db, _ := chainOf(t, 2, key)
			ctx := context.Background()
			if err := db.Begin(ctx, &Event{Upstream: "render", Tool: "list_services", Args: json.RawMessage(`{}`)}); err != nil {
				t.Fatal(err)
			}
			exec(t, db, tamper)
			if rep := verify(t, db, VerifyOptions{PublicKey: pub}); rep.OK || !strings.Contains(kinds(rep), ProblemUnverified) {
				t.Errorf("before sealing: %+v", rep)
			}
			// As a restart would read it.
			_ = db.db.QueryRow(`SELECT coalesce(max(seq), 0) FROM events`).Scan(&db.head.Seq)
			_ = db.db.QueryRow(`SELECT hash FROM events WHERE seq = ?`, db.head.Seq).Scan(&db.head.Hash)
			if _, unverified, err := db.SealOpen(ctx); err != nil || unverified != 1 {
				t.Fatalf("SealOpen: %d unverified, %v", unverified, err)
			}
			rep := verify(t, db, VerifyOptions{PublicKey: pub})
			if rep.OK || rep.Open != 0 || kinds(rep) != ProblemUnverified {
				t.Errorf("after sealing: %+v", rep)
			}
			evs, err := db.List(ctx, Query{Outcome: Unverified})
			if err != nil || len(evs) != 1 || !strings.Contains(evs[0].Error, "not the record this gateway wrote") {
				t.Errorf("listed: %+v, %v", evs, err)
			}
		})
	}
}

// What's sealed is what the gateway knows, not what the file says by then.
func TestFinishIgnoresChangesToTheFile(t *testing.T) {
	db, _ := chainOf(t, 0, newKey(t))
	ctx := context.Background()
	ev := &Event{Upstream: "render", Tool: "delete_service", Agent: "bot", Args: json.RawMessage(`{"id":"srv-1"}`)}
	if err := db.Begin(ctx, ev); err != nil {
		t.Fatal(err)
	}
	exec(t, db, `UPDATE events SET tool = 'list_services', agent = 'other', args = '{}'`)
	ev.Outcome = OK
	if err := db.Finish(ctx, ev); err != nil {
		t.Fatal(err)
	}
	got, err := db.List(ctx, Query{})
	if err != nil || got[0].Tool != "delete_service" || got[0].Agent != "bot" || string(got[0].Args) != `{"id":"srv-1"}` {
		t.Errorf("sealed: %+v, %v", got, err)
	}
}

// Nothing here can cut the power, so this only checks that SQLite is told to
// wait for the disk: 2 is FULL.
func TestEventsAreOnTheDisk(t *testing.T) {
	db, _ := chainOf(t, 0, nil)
	var level int
	if err := db.db.QueryRow(`PRAGMA synchronous`).Scan(&level); err != nil || level != 2 {
		t.Errorf("synchronous is %d, want 2: %v", level, err)
	}
}

// If the unfinished events can't all be read, startup has to fail: sealing only
// those read so far would leave the rest out of the chain, and tell nobody.
func TestSealOpenReportsAFailedRead(t *testing.T) {
	db, _ := chainOf(t, 3, newKey(t))
	// Reading the second row fails, as a damaged page would make it.
	for _, q := range []string{
		`DROP INDEX events_seq`,
		`ALTER TABLE events RENAME COLUMN seq TO old_seq`,
		`ALTER TABLE events ADD COLUMN seq INTEGER GENERATED ALWAYS AS (CASE WHEN id < 2 THEN NULL ELSE abs(-9223372036854775808) END)`,
	} {
		exec(t, db, q)
	}
	if _, _, err := db.SealOpen(context.Background()); err == nil || !strings.Contains(err.Error(), "integer overflow") {
		t.Fatalf("SealOpen: %v, want the read's error", err)
	}
}

func TestConcurrentCallsKeepOneChain(t *testing.T) {
	key := newKey(t)
	db, _ := chainOf(t, 0, key)
	ctx := context.Background()
	var wg sync.WaitGroup
	for range 40 {
		wg.Go(func() {
			ev := &Event{Upstream: "render", Tool: "list_services", Args: json.RawMessage(`{}`)}
			if err := db.Begin(ctx, ev); err != nil {
				t.Error(err)
				return
			}
			ev.Outcome = OK
			if err := db.Finish(ctx, ev); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if rep := verify(t, db, VerifyOptions{PublicKey: key.Public().(ed25519.PublicKey)}); !rep.OK || rep.Sealed != 40 {
		t.Fatalf("%+v", rep)
	}
}

func TestReadOnly(t *testing.T) {
	key := newKey(t)
	db, path := chainOf(t, 2, key)
	ro, err := OpenReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ro.Close() }()
	if err := ro.Begin(context.Background(), &Event{}); !errors.Is(err, ErrReadOnly) {
		t.Errorf("Begin on read-only: %v", err)
	}
	if rep := verify(t, ro, VerifyOptions{PublicKey: db.PublicKey()}); !rep.OK || rep.Head != db.Head() {
		t.Errorf("read-only verify: %+v", rep)
	}
	if _, err := OpenReadOnly(filepath.Join(t.TempDir(), "missing.db")); err == nil {
		t.Error("OpenReadOnly of a missing file should fail")
	}
}

func TestParseHead(t *testing.T) {
	h := Head{Seq: 7, Hash: strings.Repeat("ab", 32)}
	got, err := ParseHead(h.String())
	if err != nil || got != h {
		t.Fatalf("round trip: %v, %v", got, err)
	}
	for _, bad := range []string{"", "7", "0:" + h.Hash, "x:" + h.Hash, "7:abc", "7:" + strings.Repeat("zz", 32)} {
		if _, err := ParseHead(bad); err == nil {
			t.Errorf("ParseHead(%q) accepted", bad)
		}
	}
}

func exec(t *testing.T, db *SQLite, q string) {
	t.Helper()
	if _, err := db.db.Exec(q); err != nil {
		t.Fatal(err)
	}
}

// rehash recomputes every hash in seq order, as an attacker without the
// signing key could.
func rehash(t *testing.T, db *SQLite) {
	t.Helper()
	rows, err := db.db.Query(`SELECT ` + sealedColumns + `, seq FROM events WHERE seq IS NOT NULL ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	var recs []record
	for rows.Next() {
		var seq int64
		r, err := scanRecord(rows, &seq)
		if err != nil {
			t.Fatal(err)
		}
		r.Seq = seq
		recs = append(recs, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	_ = rows.Close() //nolint:sqlclosecheck // the updates below need the only connection
	prev := Genesis
	for _, r := range recs {
		h := chainHash(prev, r)
		exec(t, db, `UPDATE events SET prev_hash = '`+prev+`', hash = '`+h+`' WHERE id = `+strconv.FormatInt(r.ID, 10))
		prev = h
	}
}
