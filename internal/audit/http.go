package audit

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
)

// Handler serves events as JSON on the gateway's admin listener:
//
//	GET /audit/events?limit=20&after=41&tool=trigger_deploy&outcome=ok
//
// The admin listener is separate from the agent-facing MCP endpoint and is
// published only on localhost; it gains authentication in slice 7.
func Handler(l Log) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q, err := parseQuery(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		events, err := l.List(r.Context(), q)
		if err != nil {
			http.Error(w, "audit log unavailable", http.StatusServiceUnavailable)
			return
		}
		if events == nil {
			events = []Event{}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"events": events})
	})
}

func parseQuery(r *http.Request) (Query, error) {
	v := r.URL.Query()
	q := Query{Tool: v.Get("tool"), Outcome: Outcome(v.Get("outcome"))}
	var err error
	if s := v.Get("limit"); s != "" {
		if q.Limit, err = strconv.Atoi(s); err != nil || q.Limit < 0 {
			return q, fmt.Errorf("limit must be a non-negative integer")
		}
	}
	if s := v.Get("after"); s != "" {
		if q.AfterID, err = strconv.ParseInt(s, 10, 64); err != nil || q.AfterID < 0 {
			return q, fmt.Errorf("after must be a non-negative integer")
		}
	}
	return q, nil
}

// RegisterChain serves the hash chain on the admin listener:
//
//	GET /audit/head                 the newest sealed event (seq and hash)
//	GET /audit/verify?head=SEQ:HASH  walk the chain; ok=false names each problem
//	GET /audit/public-key           the key that verifies signatures (PEM)
//
// A gateway can't vouch for itself: an auditor should copy the file and
// the public key and run `writ audit verify -db` elsewhere. These endpoints
// are for operators and monitoring.
func RegisterChain(mux *http.ServeMux, db *SQLite) {
	mux.HandleFunc("GET /audit/head", func(w http.ResponseWriter, _ *http.Request) {
		h := db.Head()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"seq": h.Seq, "hash": h.Hash, "head": h.String()})
	})
	mux.HandleFunc("GET /audit/verify", func(w http.ResponseWriter, r *http.Request) {
		opts := VerifyOptions{PublicKey: db.PublicKey()}
		if s := r.URL.Query().Get("head"); s != "" {
			h, err := ParseHead(s)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			opts.Expect = &h
		}
		rep, err := db.Verify(r.Context(), opts)
		if err != nil {
			http.Error(w, "audit log unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	})
	mux.HandleFunc("GET /audit/public-key", func(w http.ResponseWriter, _ *http.Request) {
		pub := db.PublicKey()
		if pub == nil {
			http.Error(w, "audit log is not signed", http.StatusNotFound)
			return
		}
		b, err := MarshalPublicKey(pub)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/x-pem-file")
		_, _ = w.Write(b)
	})
}
