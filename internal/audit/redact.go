package audit

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Redacted replaces values whose keys look sensitive.
const Redacted = "[REDACTED]"

// sensitiveKey matches argument names whose values must never be stored.
// "value" covers key/value pairs such as Render's envVars items, where the
// key name is useful in an audit trail and the value is a secret.
var sensitiveKey = regexp.MustCompile(`(?i)(pass(word|phrase)?|pwd|secret|token|(api|access|private|encryption|signing)[-_]?key|authorization|credential|cookie|jwt|bearer|conn(ection)?[-_]?str(ing)?|^dsn$|^value$)`)

// sensitive reports whether what's under a name must be hidden. "auth" often
// holds an object with a user worth keeping, so it only counts for text.
func sensitive(name string, isText bool) bool {
	return sensitiveKey.MatchString(name) || isText && strings.EqualFold(name, "auth")
}

const (
	maxStringLen = 512
	maxArgsBytes = 8 << 10
)

// Redact returns a copy of JSON tool arguments that is safe to store:
// sensitive values replaced, by their name or because they look like a secret, long strings truncated, and oversized input
// summarized. Input that isn't valid JSON is not stored.
func Redact(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return json.RawMessage(`{}`)
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return mustJSON(map[string]any{"_invalid": true, "_bytes": len(raw)})
	}
	out := mustJSON(redact(v))
	if len(out) > maxArgsBytes {
		return mustJSON(map[string]any{"_truncated": true, "_bytes": len(out)})
	}
	return out
}

// Complete reports whether Redact left out nothing of args.
func Complete(args json.RawMessage) bool {
	var v any
	return json.Unmarshal(args, &v) == nil && complete(v)
}

func complete(v any) bool {
	switch x := v.(type) {
	case map[string]any:
		if x["_truncated"] == true || x["_invalid"] == true {
			return false
		}
		for _, val := range x {
			if !complete(val) {
				return false
			}
		}
	case []any:
		for _, val := range x {
			if !complete(val) {
				return false
			}
		}
	case string:
		return !strings.Contains(x, Redacted) && (!strings.HasSuffix(x, "…") || len([]rune(x)) < maxStringLen)
	}
	return true
}

func redact(v any) any {
	r := redactor{limit: maxArgsBytes, text: func(s string) string {
		// Only the start is kept, so only the start is searched, with room for a
		// secret that begins there.
		return truncate(scrub(s[:min(len(s), maxArgsBytes)]), maxStringLen)
	}}
	return r.walk("", v)
}

// redactor copies a JSON value with sensitive values replaced, noting where.
type redactor struct {
	text   func(string) string
	hidden []string
	// Past limit bytes of text the result is thrown away, so the rest isn't
	// searched: that takes a while for what an agent can send.
	limit, size int
}

func (r *redactor) walk(path string, v any) any {
	switch x := v.(type) {
	case map[string]any:
		m := make(map[string]any, len(x))
		for k, val := range x {
			p := strings.TrimPrefix(path+"."+k, ".")
			_, isText := val.(string)
			if sensitive(k, isText) {
				m[k] = Redacted
				r.hidden = append(r.hidden, p)
			} else {
				m[k] = r.walk(p, val)
			}
		}
		return m
	case []any:
		s := make([]any, len(x))
		for i, val := range x {
			s[i] = r.walk(fmt.Sprintf("%s[%d]", path, i), val)
		}
		return s
	case string:
		if r.size > r.limit {
			return ""
		}
		s := r.text(x)
		if s != x {
			r.hidden = append(r.hidden, path)
		}
		r.size += len(s)
		return s
	default:
		return x
	}
}

// MaxReviewBytes is the most argument JSON, with the paths of what it hides,
// that an approver is asked to read.
const MaxReviewBytes = 16 << 10

// ErrTooLongToReview means a call's arguments can't be shown in full.
var ErrTooLongToReview = fmt.Errorf("its arguments are over %d KB, too long to show an approver in full", MaxReviewBytes>>10)

// Review prepares arguments for the person who decides on them. Unlike
// Redact it never shortens anything without saying so: secrets are replaced
// and their paths returned in hidden, and arguments too long to show in full
// are an error.
func Review(args map[string]any) (shown json.RawMessage, hidden []string, err error) {
	r := redactor{limit: MaxReviewBytes, text: func(s string) string {
		if len(s) > MaxReviewBytes {
			return s // too long already
		}
		return scrub(s)
	}}
	b, err := json.Marshal(r.walk("", args))
	if err != nil {
		return nil, nil, err
	}
	size := len(b)
	for _, path := range r.hidden {
		size += len(path)
	}
	if size > MaxReviewBytes || r.size > MaxReviewBytes {
		return nil, nil, ErrTooLongToReview
	}
	slices.Sort(r.hidden)
	return b, r.hidden, nil
}

func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(`{"_unencodable":true}`)
	}
	return b
}
