// Package visible shows text someone else chose, such as an agent's
// arguments or a tool's name, as what it is: characters that don't show, that
// reorder what's around them, or that a terminal acts on become \u escapes.
package visible

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
)

// Line escapes line breaks and tabs too, for one line or a table's cell.
func Line(s string) string { return escape(s, "") }

// Block keeps line breaks and tabs.
func Block(s string) string { return escape(s, "\n\t") }

func escape(s, keep string) string {
	var out strings.Builder
	for _, c := range s {
		if shows(c) || strings.ContainsRune(keep, c) {
			out.WriteRune(c)
			continue
		}
		for _, u := range utf16.Encode([]rune{c}) {
			fmt.Fprintf(&out, `\u%04x`, u)
		}
	}
	return out.String()
}

// shows reports whether c leaves a mark, or is a plain space. Unicode counts
// some letters and symbols that are blank as printable.
func shows(c rune) bool {
	const brailleBlank, nullNotehead = '\u2800', '\U0001d159'
	return strconv.IsPrint(c) && c != brailleBlank && c != nullNotehead &&
		!unicode.In(c, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector)
}
