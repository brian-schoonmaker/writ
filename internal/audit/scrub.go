package audit

import (
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strings"
)

// secretShapes find secrets by what they look like, whatever they're called.
// What's in the first group stays, and the rest is replaced.
var secretShapes = []*regexp.Regexp{
	// A password in a URL: postgres://user:password@host/db
	regexp.MustCompile(`(?i)(\b[a-z][a-z0-9+.-]*://[^\s/:@"']*:)[^\s/"']+@`),
	// password=…, in connection strings, queries, and command lines
	regexp.MustCompile(`(?i)(\b[\w-]*(?:password|passwd|pwd|secret|token|api[-_]?key|access[-_]?key|signature)=)(?:"[^"]*"|'[^']*'|[^\s&;,"']+)`),
	regexp.MustCompile(`()-----BEGIN [A-Z ]*PRIVATE KEY-----(?s:.*?)(?:-----END [A-Z ]*PRIVATE KEY-----|$)`),
	// Tokens that say what they are: JWTs, GitHub, GitLab, Slack, Stripe and
	// others with "sk-", Render, AWS, Google
	regexp.MustCompile(`()\beyJ[\w-]{8,}\.eyJ[\w-]{8,}\.[\w-]*`),
	regexp.MustCompile(`()\b(?:gh[pousr]_|github_pat_|glpat-|xox[abeprs]-|xapp-|[sr]k_(?:live|test)_|sk-|rnd_)[\w-]{16,}`),
	regexp.MustCompile(`()\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`),
	regexp.MustCompile(`()\bAIza[\w-]{35}`),
}

// authScheme is an Authorization header's value. It also matches prose
// ("basic understanding"), so what follows has to look random too.
var authScheme = regexp.MustCompile(`(?i)(\b(?:basic|bearer)\s+)([\w+/.~-]{8,}=*)`)

var looksRandom = regexp.MustCompile(`[0-9=]|[a-z][A-Z]`)

// scrub replaces the secrets inside a string, and leaves the rest as it was.
func scrub(s string) string {
	if t := strings.TrimSpace(s); strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") {
		s = scrubJSON(s)
	}
	for i, re := range secretShapes {
		to := "${1}" + Redacted
		if i == 0 {
			to += "@"
		}
		s = re.ReplaceAllString(s, to)
	}
	return authScheme.ReplaceAllStringFunc(s, func(m string) string {
		parts := authScheme.FindStringSubmatch(m)
		if !looksRandom.MatchString(parts[2]) {
			return m
		}
		return parts[1] + Redacted
	})
}

// scrubJSON replaces the values of sensitive names in JSON that was passed as
// a string, such as a request body. If the text stops being JSON, or was cut
// short, what came before is still handled.
func scrubJSON(s string) string {
	dec := json.NewDecoder(strings.NewReader(s))
	var out strings.Builder
	done := 0 // how much of s is in out
	replace := func(from, to int) {
		out.WriteString(s[done:from])
		out.WriteString(`"` + Redacted + `"`)
		done = to
	}
	type level struct{ object, value bool } // value: the next token is a name's value
	var stack []level
	name := ""
	for {
		top := len(stack) - 1
		if top >= 0 && stack[top].value && sensitive(name, startsString(s[dec.InputOffset():])) {
			from := int(dec.InputOffset())
			from += len(s[from:]) - len(strings.TrimLeft(s[from:], ": \t\r\n"))
			var v json.RawMessage
			if err := dec.Decode(&v); errors.Is(err, io.ErrUnexpectedEOF) {
				replace(from, len(s))
				break
			} else if err != nil {
				break
			}
			replace(from, int(dec.InputOffset()))
			stack[top].value = false
			continue
		}
		tok, err := dec.Token()
		if err != nil {
			break
		}
		if d, ok := tok.(json.Delim); ok && (d == '}' || d == ']') {
			stack = stack[:top]
			continue
		}
		if top >= 0 && stack[top].object {
			if !stack[top].value {
				name, _ = tok.(string)
				stack[top].value = true
				continue
			}
			stack[top].value = false
		}
		if d, ok := tok.(json.Delim); ok {
			stack = append(stack, level{object: d == '{'})
		}
	}
	out.WriteString(s[done:])
	return out.String()
}

func startsString(s string) bool {
	return strings.HasPrefix(strings.TrimLeft(s, ": \t\r\n"), `"`)
}
