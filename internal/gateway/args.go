package gateway

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
)

// maxArgsDepth bounds nesting; real tool schemas are a few levels deep.
const maxArgsDepth = 64

// parseArgs decodes a call's arguments, refusing JSON that two parsers could
// read differently. Policy, approvers, and the audit log judge the decoded
// value, and the upstream receives that same value re-encoded (see
// encodeArgs), so what was checked is what runs.
//
// Refused: a key given twice in one object, including twice in different
// case (some JSON decoders, Go's among them, match keys to fields ignoring
// case), and anything after the object.
func parseArgs(raw json.RawMessage) (map[string]any, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return map[string]any{}, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber() // large IDs must not lose digits on the way through
	v, err := decodeValue(dec, 0)
	if err != nil {
		var ambiguous *ambiguousKeyError
		if errors.As(err, &ambiguous) {
			return nil, err
		}
		return nil, errors.New("arguments must be a JSON object")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("arguments must be a single JSON object")
	}
	switch args := v.(type) {
	case nil:
		return map[string]any{}, nil
	case map[string]any:
		return args, nil
	}
	return nil, errors.New("arguments must be a JSON object")
}

type ambiguousKeyError struct{ a, b string }

func (e *ambiguousKeyError) Error() string {
	if e.a == e.b {
		return fmt.Sprintf("arguments are ambiguous: %q is given twice", e.a)
	}
	return fmt.Sprintf("arguments are ambiguous: %q and %q differ only in case", e.a, e.b)
}

func decodeValue(dec *json.Decoder, depth int) (any, error) {
	if depth > maxArgsDepth {
		return nil, errors.New("nested too deeply")
	}
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch tok {
	case json.Delim('{'):
		obj, seen := map[string]any{}, map[string]string{}
		for dec.More() {
			k, err := dec.Token()
			if err != nil {
				return nil, err
			}
			key := k.(string) // the decoder only yields string keys
			folded := foldKey(key)
			if first, dup := seen[folded]; dup {
				return nil, &ambiguousKeyError{first, key}
			}
			seen[folded] = key
			if obj[key], err = decodeValue(dec, depth+1); err != nil {
				return nil, err
			}
		}
		_, err := dec.Token() // the closing brace
		return obj, err
	case json.Delim('['):
		list := []any{}
		for dec.More() {
			v, err := decodeValue(dec, depth+1)
			if err != nil {
				return nil, err
			}
			list = append(list, v)
		}
		_, err := dec.Token()
		return list, err
	}
	return tok, nil
}

// foldKey maps keys that are equal ignoring case to one string: each rune
// becomes the smallest one it folds with, as strings.EqualFold compares.
func foldKey(s string) string {
	return strings.Map(func(r rune) rune {
		least := r
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			least = min(least, f)
		}
		return least
	}, s)
}

// encodeArgs is what the upstream receives.
func encodeArgs(args map[string]any) (json.RawMessage, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(args); err != nil {
		return nil, err
	}
	return bytes.TrimSpace(b.Bytes()), nil
}
