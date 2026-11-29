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
