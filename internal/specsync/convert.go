package specsync

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"gopkg.in/yaml.v3"
)

// IsJSON reports whether content is a JSON document rather than YAML. As in
// decode, the answer comes from the content: a stored copy's name is whatever
// its uploader called it.
func IsJSON(content []byte) bool {
	trimmed := bytes.TrimSpace(content)
	return len(trimmed) > 0 && trimmed[0] == '{' && json.Valid(trimmed)
}

// Inspect returns the "openapi" and info.version fields of a document held in
// memory, in either format. The error wraps ErrNotOpenAPI3 when the content is
// not an OpenAPI 3.x document.
func Inspect(content []byte) (openapi, version string, err error) {
	openapi, version, err = head(content, IsJSON(content))
	if err != nil {
		return "", "", fmt.Errorf("%w: %v", ErrNotOpenAPI3, err)
	}
	if !openAPI3.MatchString(openapi) {
		if openapi == "" {
			return "", "", fmt.Errorf("%w (no top-level \"openapi\" field)", ErrNotOpenAPI3)
		}
		return "", "", fmt.Errorf("%w (its \"openapi\" field is %q)", ErrNotOpenAPI3, openapi)
	}
	return openapi, version, nil
}

// Reformat returns a document as JSON or as YAML. One already in the wanted
// format is returned untouched, comments and key order included; a converted
// one has its keys sorted, since the parsed form keeps no order to preserve.
//
// The result is checked against the original before it is returned, so a
// conversion that would change what the document says is an error rather than
// a file written wrong.
func Reformat(content []byte, toJSON bool) ([]byte, error) {
	if IsJSON(content) == toJSON {
		return content, nil
	}

	tree, err := decode(content)
	if err != nil {
		return nil, err
	}
	tree = normalize(tree)

	var buf bytes.Buffer
	if toJSON {
		enc := json.NewEncoder(&buf)
		// A description holding < or & should stay readable.
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		err = enc.Encode(tree)
	} else {
		enc := yaml.NewEncoder(&buf)
		enc.SetIndent(2)
		if err = enc.Encode(tree); err == nil {
			err = enc.Close()
		}
	}
	if err != nil {
		return nil, fmt.Errorf("converting to %s: %w", formatName(toJSON), err)
	}

	same, err := Equal(buf.Bytes(), content)
	if err != nil {
		return nil, fmt.Errorf("checking the %s conversion: %w", formatName(toJSON), err)
	}
	if !same {
		return nil, errors.New("the document does not survive conversion to " + formatName(toJSON))
	}
	return buf.Bytes(), nil
}

func formatName(isJSON bool) string {
	if isJSON {
		return "JSON"
	}
	return "YAML"
}
