package visible_test

import (
	"testing"

	"github.com/brian-schoonmaker/writ/internal/visible"
)

func TestEscapes(t *testing.T) {
	for in, want := range map[string]string{
		"plain text, é 日本 ✓": "plain text, é 日本 ✓",
		"\x1b[2J\x07":        `\u001b[2J\u0007`,
		"srv-\u202egnigats":  `srv-\u202egnigats`,
		"a\u200bb\u00a0c":    `a\u200bb\u00a0c`,
		"\u3164\u115f\u2800": `\u3164\u115f\u2800`, // blank, though they count as letters and symbols
		"a\ufe0fb":           `a\ufe0fb`,
		"\U000e0041":         `\udb40\udc41`,
		"a\r\u2028b":         `a\u000d\u2028b`,
	} {
		if got := visible.Line(in); got != want {
			t.Errorf("Line(%q) = %s, want %s", in, got, want)
		}
		if got := visible.Block(in); got != want {
			t.Errorf("Block(%q) = %s, want %s", in, got, want)
		}
	}
	if got := visible.Line("a\n\tb"); got != `a\u000a\u0009b` {
		t.Errorf("Line: %s", got)
	}
	if got := visible.Block("a\n\tb"); got != "a\n\tb" {
		t.Errorf("Block: %s", got)
	}
}
