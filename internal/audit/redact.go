package audit

import (
	"encoding/json"
	"regexp"
)

// Redacted replaces values whose keys look sensitive.
const Redacted = "[REDACTED]"

// sensitiveKey matches argument names whose values must never be stored.
// "value" covers key/value pairs such as Render's envVars items, where the
// key name is useful in an audit trail and the value is a secret.
var sensitiveKey = regexp.MustCompile(`(?i)(pass(word|phrase)?|secret|token|api[-_]?key|authorization|credential|private[-_]?key|^value$)`)

const (
	maxStringLen = 512
	maxArgsBytes = 8 << 10
)

// Redact returns a copy of JSON tool arguments that is safe to store:
// sensitive values replaced, long strings truncated, and oversized input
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

func redact(v any) any {
	switch x := v.(type) {
	case map[string]any:
		m := make(map[string]any, len(x))
		for k, val := range x {
			if sensitiveKey.MatchString(k) {
				m[k] = Redacted
			} else {
				m[k] = redact(val)
			}
		}
		return m
	case []any:
		s := make([]any, len(x))
		for i, val := range x {
			s[i] = redact(val)
		}
		return s
	case string:
		return truncate(x, maxStringLen)
	default:
		return x
	}
}

func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(`{"_unencodable":true}`)
	}
	return b
}
