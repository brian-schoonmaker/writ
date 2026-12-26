package lab

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"slices"

	yamlv3 "go.yaml.in/yaml/v3"
)

// MarshalYAML encodes v as YAML in its JSON field order (apiVersion, kind,
// name, … rather than alphabetical), so saved files read like hand-written
// ones.
func MarshalYAML(v any) ([]byte, error) {
	node, err := toNode(v)
	if err != nil {
		return nil, err
	}
	return encode(node)
}

// UpdateYAML changes a file to say v, and leaves the rest of it as someone
// wrote it: comments, key order, and quoting stay wherever the value did. A
// file that already says v isn't touched.
func UpdateYAML(file []byte, v any) ([]byte, error) {
	want, err := toNode(v)
	if err != nil {
		return nil, err
	}
	var doc yamlv3.Node
	if yamlv3.Unmarshal(file, &doc) != nil || len(doc.Content) != 1 {
		return encode(want)
	}
	if same(&doc, want) {
		return file, nil
	}
	merge(doc.Content[0], want.Content[0])
	out, err := encode(&doc)
	// Anchors and merge keys can make a change land in two places. What the
	// file says matters more than how it looks.
	var got yamlv3.Node
	if err != nil || yamlv3.Unmarshal(out, &got) != nil || !same(&got, want) {
		return encode(want)
	}
	return out, nil
}

// setKey changes one top-level string in a file, and nothing else in it.
func setKey(file []byte, key, value string) ([]byte, error) {
	says := func(b []byte) bool {
		var m map[string]any
		return yamlv3.Unmarshal(b, &m) == nil && m[key] == value
	}
	re := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:[ \t]+[^\s#]+`)
	if at := re.FindAllIndex(file, -1); len(at) == 1 {
		out := slices.Concat(file[:at[0][0]], []byte(key+": "+value), file[at[0][1]:])
		if says(out) {
			return out, nil
		}
	}
	// Written some other way, or a value that needs quotes.
	var doc yamlv3.Node
	if err := yamlv3.Unmarshal(file, &doc); err != nil {
		return nil, fmt.Errorf("parse: %w", err)
	}
	if len(doc.Content) == 1 && doc.Content[0].Kind == yamlv3.MappingNode {
		if i := keyIndex(doc.Content[0], key); i >= 0 {
			replace(doc.Content[0].Content[i+1], &yamlv3.Node{Kind: yamlv3.ScalarNode, Tag: "!!str", Value: value})
			if out, err := encode(&doc); err == nil && says(out) {
				return out, nil
			}
		}
	}
	return nil, fmt.Errorf("can't change %s in this file", key)
}

// toNode is v as a YAML document.
func toNode(v any) (*yamlv3.Node, error) {
	j, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var node yamlv3.Node
	if err := yamlv3.Unmarshal(j, &node); err != nil { // JSON is YAML; order is kept
		return nil, err
	}
	flowToBlock(&node)
	return &node, nil
}

func encode(n *yamlv3.Node) ([]byte, error) {
	var buf bytes.Buffer
	enc := yamlv3.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(n); err != nil {
		return nil, err
	}
	err := enc.Close()
	return buf.Bytes(), err
}

// same reports whether two nodes hold the same value, however written.
func same(a, b *yamlv3.Node) bool {
	var x, y any
	return a.Decode(&x) == nil && b.Decode(&y) == nil && reflect.DeepEqual(x, y)
}

func keyIndex(m *yamlv3.Node, key string) int {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return i
		}
	}
	return -1
}

// replace puts from's value where n's was, keeping the comments around it.
func replace(n, from *yamlv3.Node) {
	head, line, foot := n.HeadComment, n.LineComment, n.FootComment
	*n = *from
	n.HeadComment, n.LineComment, n.FootComment = head, line, foot
}

// merge changes old to hold want's value, keeping every part that already does.
func merge(old, want *yamlv3.Node) {
	switch {
	case same(old, want):
	case old.Kind == yamlv3.MappingNode && want.Kind == yamlv3.MappingNode:
		mergeMap(old, want)
	case old.Kind == yamlv3.SequenceNode && want.Kind == yamlv3.SequenceNode:
		mergeList(old, want)
	default:
		replace(old, want)
	}
}

func mergeMap(old, want *yamlv3.Node) {
	var kept []*yamlv3.Node
	for i := 0; i+1 < len(old.Content); i += 2 {
		if j := keyIndex(want, old.Content[i].Value); j >= 0 {
			merge(old.Content[i+1], want.Content[j+1])
			kept = append(kept, old.Content[i], old.Content[i+1])
		}
	}
	old.Content = kept
	// New keys go after the one they'd follow in a new file.
	at := 0
	for j := 0; j+1 < len(want.Content); j += 2 {
		if i := keyIndex(old, want.Content[j].Value); i >= 0 {
			at = i + 2
			continue
		}
		old.Content = slices.Insert(old.Content, at, want.Content[j], want.Content[j+1])
		at += 2
	}
}

// mergeList finds each item's old self, so comments move with what they're
// about: the item with the same value, else the same name, else the one
// that followed the item before it (an unnamed step, edited).
func mergeList(old, want *yamlv3.Node) {
	from := make([]int, len(want.Content))
	used := make([]bool, len(old.Content))
	match := func(is func(a, b *yamlv3.Node) bool) {
		for i, b := range want.Content {
			for j, a := range old.Content {
				if from[i] < 0 && !used[j] && is(a, b) {
					from[i], used[j] = j, true
				}
			}
		}
	}
	for i := range from {
		from[i] = -1
	}
	match(same)
	match(func(a, b *yamlv3.Node) bool { return itemName(a) != "" && itemName(a) == itemName(b) })
	out := make([]*yamlv3.Node, len(want.Content))
	next := 0
	for i, b := range want.Content {
		if from[i] < 0 && next < len(used) && !used[next] {
			from[i], used[next] = next, true
		}
		if from[i] < 0 {
			out[i] = b
			continue
		}
		out[i] = old.Content[from[i]]
		merge(out[i], b)
		next = from[i] + 1
	}
	old.Content = out
}

func itemName(n *yamlv3.Node) string {
	if n.Kind == yamlv3.MappingNode {
		if i := keyIndex(n, "name"); i >= 0 {
			return n.Content[i+1].Value
		}
	}
	return ""
}

// flowToBlock turns JSON's flow style into YAML's block style, keeping
// short scalar lists (like scopes) on one line, and double-quoted strings
// plain where YAML allows.
func flowToBlock(n *yamlv3.Node) {
	n.Style &^= yamlv3.FlowStyle
	if n.Kind == yamlv3.ScalarNode && n.Style&yamlv3.DoubleQuotedStyle != 0 {
		n.Style &^= yamlv3.DoubleQuotedStyle // the encoder re-quotes when needed
	}
	if n.Kind == yamlv3.SequenceNode {
		simple := len(n.Content) > 0 && len(n.Content) <= 6
		for _, c := range n.Content {
			if c.Kind != yamlv3.ScalarNode || len(c.Value) > 40 {
				simple = false
			}
		}
		if simple {
			for _, c := range n.Content {
				flowToBlock(c)
			}
			n.Style |= yamlv3.FlowStyle
			return
		}
	}
	for _, c := range n.Content {
		flowToBlock(c)
	}
}
