package audit

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// The audit log is tamper-evident. When a call finishes, its event is
// sealed: it gets the next sequence number, the previous sealed event's
// hash, its own hash over every stored field plus that previous hash, and an
// Ed25519 signature over its hash. Changing a sealed event breaks its hash;
// removing one breaks the chain; rewriting the chain to hide either needs
// the signing key, which belongs somewhere other than the audit file. Only
// deleting the newest events goes unnoticed by the chain alone, which is why
// the gateway publishes its head (seq and hash) for safekeeping elsewhere,
// and Verify can check the chain still reaches it.
//
// Until then, the event is signed as it was when the call started. A gateway
// that starts again seals what an earlier run left open, and without that
// signature it would vouch for anything put in the file while it was stopped.

// Genesis is the previous hash of the first sealed event.
const Genesis = "0000000000000000000000000000000000000000000000000000000000000000"

const (
	sigDomain   = "writ-audit-v1\n"
	startDomain = "writ-audit-start-v1\n"
)

// Head is the newest sealed event: enough to prove later that the log
// hasn't been cut short.
type Head struct {
	Seq  int64  `json:"seq"`
	Hash string `json:"hash"`
}

func (h Head) String() string { return fmt.Sprintf("%d:%s", h.Seq, h.Hash) }

// ParseHead parses "seq:hash", as printed by Head.String.
func ParseHead(s string) (Head, error) {
	seq, hash, ok := strings.Cut(s, ":")
	n, err := strconv.ParseInt(seq, 10, 64)
	if !ok || err != nil || n < 1 || len(hash) != 64 {
		return Head{}, fmt.Errorf("head %q: want <seq>:<64 hex digits>", s)
	}
	if _, err := hex.DecodeString(hash); err != nil {
		return Head{}, fmt.Errorf("head %q: hash is not hex", s)
	}
	return Head{Seq: n, Hash: strings.ToLower(hash)}, nil
}

// sealedColumns are hashed, in this order, exactly as stored.
const sealedColumns = `id, time, upstream, session, client, agent, on_behalf_of, token_id, tool, class, args, resources, outcome, error, duration_ms, decision_id, policy_revision, approval_id, approver, trace_id`

// record is one event's stored fields. Its JSON encoding (fixed field
// order) is what gets hashed.
type record struct {
	V              int    `json:"v"`
	Seq            int64  `json:"seq"`
	ID             int64  `json:"id"`
	Time           string `json:"time"`
	Upstream       string `json:"upstream"`
	Session        string `json:"session"`
	Client         string `json:"client"`
	Agent          string `json:"agent"`
	OnBehalfOf     string `json:"on_behalf_of"`
	TokenID        string `json:"token_id"`
	Tool           string `json:"tool"`
	Class          string `json:"class"`
	Args           string `json:"args"`
	Resources      string `json:"resources"`
	Outcome        string `json:"outcome"`
	Error          string `json:"error"`
	DurationMS     int64  `json:"duration_ms"`
	DecisionID     string `json:"decision_id"`
	PolicyRevision string `json:"policy_revision"`
	ApprovalID     string `json:"approval_id"`
	Approver       string `json:"approver"`
	TraceID        string `json:"trace_id"`
}

type scanner interface{ Scan(dest ...any) error }

func scanRecord(s scanner, extra ...any) (record, error) {
	r := record{V: 1}
	dest := []any{&r.ID, &r.Time, &r.Upstream, &r.Session, &r.Client, &r.Agent, &r.OnBehalfOf, &r.TokenID,
		&r.Tool, &r.Class, &r.Args, &r.Resources, &r.Outcome, &r.Error, &r.DurationMS, &r.DecisionID,
		&r.PolicyRevision, &r.ApprovalID, &r.Approver, &r.TraceID}
	err := s.Scan(append(dest, extra...)...)
	return r, err
}

// chainHash is sha256(prev || "\n" || json(record)), hex-encoded.
func chainHash(prev string, r record) string {
	b, _ := json.Marshal(r) // a struct of strings and ints always encodes
	h := sha256.New()
	h.Write([]byte(prev))
	h.Write([]byte("\n"))
	h.Write(b)
	return hex.EncodeToString(h.Sum(nil))
}

func sign(key ed25519.PrivateKey, hash string) string {
	if key == nil {
		return ""
	}
	return base64.RawStdEncoding.EncodeToString(ed25519.Sign(key, []byte(sigDomain+hash)))
}

func signatureValid(pub ed25519.PublicKey, hash, sig string) bool {
	b, err := base64.RawStdEncoding.DecodeString(sig)
	return err == nil && ed25519.Verify(pub, []byte(sigDomain+hash), b)
}

// signStart signs r, an event whose call has just started.
func signStart(key ed25519.PrivateKey, r record) string {
	return base64.RawStdEncoding.EncodeToString(ed25519.Sign(key, []byte(startDomain+chainHash("", r))))
}

// startValid reports whether r is what signStart signed. Its ID is part of
// that, so a signature can't be moved to another event.
func startValid(pub ed25519.PublicKey, r record, sig string) bool {
	b, err := base64.RawStdEncoding.DecodeString(sig)
	return err == nil && ed25519.Verify(pub, []byte(startDomain+chainHash("", r)), b)
}

// sealLocked seals event id on top of s.head, inside tx. The caller holds s.mu.
func (s *SQLite) sealLocked(ctx context.Context, tx *sql.Tx, id int64) (Head, error) {
	r, err := scanRecord(tx.QueryRowContext(ctx, `SELECT `+sealedColumns+` FROM events WHERE id = ?`, id))
	if err != nil {
		return Head{}, fmt.Errorf("seal audit event %d: %w", id, err)
	}
	r.Seq = s.head.Seq + 1
	hash := chainHash(s.head.Hash, r)
	res, err := tx.ExecContext(ctx, `UPDATE events SET seq = ?, prev_hash = ?, hash = ?, sig = ? WHERE id = ? AND seq IS NULL`,
		r.Seq, s.head.Hash, hash, sign(s.key, hash), id)
	if err != nil {
		return Head{}, fmt.Errorf("seal audit event %d: %w", id, err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return Head{}, fmt.Errorf("seal audit event %d: already sealed", id)
	}
	return Head{Seq: r.Seq, Hash: hash}, nil
}

// Problem is one way the log fails verification.
type Problem struct {
	Seq    int64  `json:"seq,omitempty"`
	ID     int64  `json:"id,omitempty"`
	Kind   string `json:"kind"`
	Detail string `json:"detail"`
}

// Kinds of Problem.
const (
	ProblemChanged   = "changed"   // an event's contents don't match its hash
	ProblemMissing   = "missing"   // the chain skips: events were removed or reordered
	ProblemSignature = "signature" // the signature doesn't match the hash (the chain was rewritten)
	ProblemTruncated = "truncated" // the chain no longer reaches a head recorded earlier
	// ProblemUnverified is an event that wasn't sealed and isn't what the
	// gateway wrote when a call started: added or changed by someone else.
	ProblemUnverified = "unverified"
)

// Report is the result of Verify.
type Report struct {
	OK bool `json:"ok"`
	// Sealed is how many events the chain covers; Open, how many calls
	// were still in progress (not yet sealed).
	Sealed int64 `json:"sealed"`
	Open   int64 `json:"open"`
	Head   Head  `json:"head"`
	// Signed is true when signatures were checked.
	Signed   bool      `json:"signed"`
	Problems []Problem `json:"problems,omitempty"`
	// More counts problems beyond the first maxProblems.
	More int `json:"more,omitempty"`
}

const maxProblems = 20

func (r *Report) add(p Problem) {
	r.OK = false
	if len(r.Problems) < maxProblems {
		r.Problems = append(r.Problems, p)
	} else {
		r.More++
	}
}

// VerifyOptions configure Verify.
type VerifyOptions struct {
	// PublicKey checks every signature. Without it only the hash chain is
	// checked, which a writer who recomputes every hash can defeat.
	PublicKey ed25519.PublicKey
	// Expect is a head recorded earlier; the chain must still contain it.
	Expect *Head
}

// Verify walks the whole chain in db (an audit file opened by Open or
// OpenReadOnly).
func Verify(ctx context.Context, db *sql.DB, opts VerifyOptions) (Report, error) {
	rep := Report{OK: true, Head: Head{Hash: Genesis}, Signed: opts.PublicKey != nil}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM events WHERE seq IS NULL`).Scan(&rep.Open); err != nil {
		return rep, fmt.Errorf("verify audit log: %w", err)
	}
	if opts.PublicKey != nil {
		if err := verifyOpen(ctx, db, opts.PublicKey, &rep); err != nil {
			return rep, fmt.Errorf("verify audit log: %w", err)
		}
	}
	rows, err := db.QueryContext(ctx, `SELECT `+sealedColumns+`, seq, prev_hash, hash, sig FROM events WHERE seq IS NOT NULL ORDER BY seq`)
	if err != nil {
		return rep, fmt.Errorf("verify audit log: %w", err)
	}
	defer func() { _ = rows.Close() }()

	prev := Head{Hash: Genesis}
	for rows.Next() {
		var seq int64
		var prevHash, hash, sig string
		r, err := scanRecord(rows, &seq, &prevHash, &hash, &sig)
		if err != nil {
			return rep, fmt.Errorf("verify audit log: %w", err)
		}
		r.Seq = seq
		rep.Sealed++
		switch {
		case r.Seq != prev.Seq+1:
			rep.add(Problem{Seq: r.Seq, ID: r.ID, Kind: ProblemMissing,
				Detail: fmt.Sprintf("expected seq %d next, found %d: %d event(s) removed", prev.Seq+1, r.Seq, r.Seq-prev.Seq-1)})
		case prevHash != prev.Hash:
			rep.add(Problem{Seq: r.Seq, ID: r.ID, Kind: ProblemMissing,
				Detail: fmt.Sprintf("previous hash doesn't match seq %d: the chain was broken here", prev.Seq)})
		}
		if got := chainHash(prevHash, r); got != hash {
			rep.add(Problem{Seq: r.Seq, ID: r.ID, Kind: ProblemChanged,
				Detail: "contents don't match the hash recorded when the call finished"})
		}
		if opts.PublicKey != nil && !signatureValid(opts.PublicKey, hash, sig) {
			rep.add(Problem{Seq: r.Seq, ID: r.ID, Kind: ProblemSignature,
				Detail: "signature doesn't match: the hash was rewritten without the audit signing key"})
		}
		if r.Outcome == string(Unverified) {
			rep.add(Problem{Seq: r.Seq, ID: r.ID, Kind: ProblemUnverified,
				Detail: "added or changed outside the gateway before it was sealed"})
		}
		if opts.Expect != nil && r.Seq == opts.Expect.Seq && hash != opts.Expect.Hash {
			rep.add(Problem{Seq: r.Seq, ID: r.ID, Kind: ProblemChanged,
				Detail: "hash differs from the head recorded earlier (" + opts.Expect.String() + ")"})
		}
		prev = Head{Seq: r.Seq, Hash: hash}
	}
	if err := rows.Err(); err != nil {
		return rep, fmt.Errorf("verify audit log: %w", err)
	}
	rep.Head = prev
	if opts.Expect != nil && prev.Seq < opts.Expect.Seq {
		rep.add(Problem{Seq: opts.Expect.Seq, Kind: ProblemTruncated,
			Detail: fmt.Sprintf("the chain ends at seq %d but reached seq %d earlier: newer events were deleted", prev.Seq, opts.Expect.Seq)})
	}
	return rep, nil
}

// verifyOpen checks the events that aren't sealed yet.
func verifyOpen(ctx context.Context, db *sql.DB, pub ed25519.PublicKey, rep *Report) error {
	rows, err := db.QueryContext(ctx, `SELECT `+sealedColumns+`, sig FROM events WHERE seq IS NULL ORDER BY id`)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var sig string
		r, err := scanRecord(rows, &sig)
		if err != nil {
			return err
		}
		if !startValid(pub, r, sig) {
			rep.add(Problem{ID: r.ID, Kind: ProblemUnverified,
				Detail: "not sealed, and not what the gateway wrote when a call started"})
		}
	}
	return rows.Err()
}

// MarshalPublicKey encodes pub as PKIX PEM.
func MarshalPublicKey(pub ed25519.PublicKey) ([]byte, error) {
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), nil
}

// ParsePublicKey decodes a PKIX PEM Ed25519 public key, or the public half
// of a PKCS#8 private key (so the signing key file itself works too).
func ParsePublicKey(b []byte) (ed25519.PublicKey, error) {
	block, _ := pem.Decode(b)
	if block == nil {
		return nil, errors.New("not PEM")
	}
	var k any
	var err error
	switch block.Type {
	case "PUBLIC KEY":
		k, err = x509.ParsePKIXPublicKey(block.Bytes)
	case "PRIVATE KEY":
		var priv any
		if priv, err = x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
			if p, ok := priv.(ed25519.PrivateKey); ok {
				k = p.Public()
			}
		}
	default:
		return nil, fmt.Errorf("unexpected PEM block %q", block.Type)
	}
	if err != nil {
		return nil, err
	}
	pub, ok := k.(ed25519.PublicKey)
	if !ok {
		return nil, errors.New("not an Ed25519 key")
	}
	return pub, nil
}
