package main

import (
	"strings"
	"testing"
	"time"

	"github.com/brian-schoonmaker/writ/internal/audit"
)

// An agent picks the tool's name, its arguments, and its client's name. None
// may act on the terminal of whoever reads the log.
func TestAuditTailEscapesWhatAgentsSend(t *testing.T) {
	var out strings.Builder
	newPrinter(&out, false).print([]audit.Event{{ID: 1, Time: time.Now(), Upstream: "u", Client: "c\x1b[2J", Tool: "t\x1b]0;x\x07\n2", Args: []byte("{\"a\":\"\u202e\"}"), Outcome: audit.OK}})
	if s := out.String(); strings.ContainsAny(s, "\x1b\x07\u202e") || strings.Count(s, "\n") != 2 {
		t.Errorf("raw characters: %q", s)
	}
}
