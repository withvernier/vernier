package coordinator

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
)

// Unwrap a single CLI result envelope. A blank or non-string result leaves
// the original object for the caller's own schema validation.
func outputText(raw string) string {
	text := strings.TrimSpace(raw)
	var env struct {
		Result string `json:"result"`
	}
	if strings.HasPrefix(text, "{") && json.Unmarshal([]byte(text), &env) == nil {
		if result := strings.TrimSpace(env.Result); result != "" {
			return result
		}
	}
	return text
}

// Chief accepts surrounding prose. The named block wins over a generic JSON
// block regardless of order. Intake has its own stricter framing rules.
func chiefPayload(text, tag string) (string, bool) {
	lower := strings.ToLower(text)
	for _, name := range []string{tag, "json"} {
		marker := "```" + name
		start := strings.Index(lower, marker)
		if start < 0 {
			continue
		}
		if _, rest, ok := strings.Cut(text[start+len(marker):], "\n"); ok {
			if body, _, closed := strings.Cut(rest, "```"); closed {
				return strings.TrimSpace(body), true
			}
		}
	}
	return text, strings.HasPrefix(text, "{") && strings.HasSuffix(text, "}")
}

var errTrailingOutput = errors.New("trailing data")

// decodeOutputJSON reads exactly one value. Preserve numbers when normalizing
// raw action cards so that integer IDs do not pass through float64.
func decodeOutputJSON(payload []byte, dst any, useNumber bool) error {
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.DisallowUnknownFields()
	if useNumber {
		dec.UseNumber()
	}
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return errTrailingOutput
	}
	return nil
}
