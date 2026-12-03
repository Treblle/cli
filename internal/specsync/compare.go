package specsync

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// NormalizeVersion puts an info.version in the form the API stores it in: the
// server strips a leading "v", so an uploaded "v2" is listed as "2".
func NormalizeVersion(v string) string {
	v = strings.TrimSpace(v)
	if len(v) > 1 && (v[0] == 'v' || v[0] == 'V') {
		return v[1:]
	}
	return v
}

// Equal reports whether two specifications say the same thing.
//
// The comparison is of the parsed documents, so indentation, key order,
// comments and a conversion between YAML and JSON are not differences: none of
// them changes the API being described, and none should demand a new version.
func Equal(a, b []byte) (bool, error) {
	if bytes.Equal(a, b) {
		return true, nil
	}
	ca, err := canonical(a)
	if err != nil {
		return false, err
	}
	cb, err := canonical(b)
	if err != nil {
		return false, err
	}
	return bytes.Equal(ca, cb), nil
}

// canonical renders a document as JSON with its keys sorted, which
// json.Marshal does for a map.
func canonical(content []byte) ([]byte, error) {
	tree, err := decode(content)
	if err != nil {
		return nil, err
	}
	return json.Marshal(normalize(tree))
}

// decode parses JSON or YAML. The format is read from the content rather than
// a file name: a stored copy's name is whatever the uploader called it.
func decode(content []byte) (any, error) {
	trimmed := bytes.TrimSpace(content)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		// Keep integers exact; float64 would round a large one.
		dec.UseNumber()
		var tree any
		if err := dec.Decode(&tree); err == nil {
			return tree, nil
		}
		// Not JSON after all - a YAML flow mapping also opens with a brace.
	}

	var tree any
	if err := yaml.Unmarshal(content, &tree); err != nil {
		return nil, fmt.Errorf("not valid JSON or YAML: %w", err)
	}
	return tree, nil
}

// normalize rewrites a decoded tree so the same document reads identically
// whether it came from JSON or YAML.
func normalize(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, child := range t {
			t[k] = normalize(child)
		}
		return t
	case map[any]any:
		// YAML allows keys that are not strings, and OpenAPI invites them:
		// an unquoted response code such as 200 is an integer key.
		out := make(map[string]any, len(t))
		for k, child := range t {
			out[fmt.Sprint(k)] = normalize(child)
		}
		return out
	case []any:
		for i, child := range t {
			t[i] = normalize(child)
		}
		return t
	case json.Number:
		if i, err := t.Int64(); err == nil {
			return i
		}
		if f, err := t.Float64(); err == nil {
			return f
		}
		return t.String()
	case int:
		return int64(t)
	case float64:
		// 2.0 in one format and 2 in the other are the same number.
		if t == float64(int64(t)) {
			return int64(t)
		}
		return t
	case time.Time:
		// YAML reads an unquoted date as a timestamp; JSON has only strings.
		if t.Equal(t.Truncate(24*time.Hour)) && t.Location() == time.UTC {
			return t.Format("2006-01-02")
		}
		return t.Format(time.RFC3339Nano)
	default:
		return v
	}
}
