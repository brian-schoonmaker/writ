package approval

import (
	_ "embed"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
)

// CSRFHeader must accompany approve/deny requests. Together with requiring a
// JSON body, it means a web page can't trigger an approval through the
// approver's browser: setting either needs a CORS preflight the admin API
// never grants.
const CSRFHeader = "X-Writ-Approval"

//go:embed ui.html
var uiHTML []byte

// Register adds the approval endpoints to an admin mux:
//
//	GET  /                          approvals web page
//	GET  /approvals?status=pending  list
//	GET  /approvals/{id}            one request
//	POST /approvals/{id}/approve    {"approver": "...", "comment": "..."}
//	POST /approvals/{id}/deny       same body
func Register(mux *http.ServeMux, s *Store) {
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'")
		w.Header().Set("X-Frame-Options", "DENY")
		_, _ = w.Write(uiHTML)
	})
	mux.HandleFunc("GET /approvals", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"approvals": s.List(Status(r.URL.Query().Get("status")))})
	})
	mux.HandleFunc("GET /approvals/{id}", func(w http.ResponseWriter, r *http.Request) {
		req, err := s.Get(r.PathValue("id"))
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, req)
	})
	mux.HandleFunc("POST /approvals/{id}/approve", resolveHandler(s, true))
	mux.HandleFunc("POST /approvals/{id}/deny", resolveHandler(s, false))
}

func resolveHandler(s *Store, approve bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if mt != "application/json" || r.Header.Get(CSRFHeader) == "" {
			http.Error(w, "approve/deny requires Content-Type: application/json and the "+CSRFHeader+" header", http.StatusForbidden)
			return
		}
		var body struct {
			Approver string `json:"approver"`
			Comment  string `json:"comment"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
			http.Error(w, "body must be JSON: {\"approver\": \"...\", \"comment\": \"...\"}", http.StatusBadRequest)
			return
		}
		req, err := s.Resolve(r.PathValue("id"), approve, body.Approver, body.Comment)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, req)
	}
}

func writeError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, ErrAlreadyResolved):
		status = http.StatusConflict
	case errors.Is(err, ErrNoApprover):
		status = http.StatusBadRequest
	}
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
