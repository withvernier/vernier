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

// Chief accepts surrounding prose. Only a complete fence line is structural:
// inline examples and backticks in a JSON string are part of the content.
// Slice the original text so case folding cannot change byte offsets.
func chiefPayload(text, tag string) (string, bool) {
	var named, generic string
	var names, fallbacks int
	for rest := text; rest != ""; {
		line, tail, _ := strings.Cut(rest, "\n")
		rest = tail
		width, info := chiefFence(line)
		if width < 3 || strings.Contains(info, "`") {
			continue
		}
		body, after, closed := chiefFenceBody(rest, width)
		rest = after
		switch {
		case strings.EqualFold(info, tag):
			if !closed || names > 0 {
				return "", false
			}
			named, names = body, 1
		case strings.EqualFold(info, "json"):
			fallbacks++
			if closed {
				generic = body
			}
		}
	}
	if names == 1 {
		return named, true
	}
	if fallbacks > 0 {
		return generic, fallbacks == 1 && generic != ""
	}
	return text, strings.HasPrefix(text, "{") && strings.HasSuffix(text, "}")
}

func chiefFence(line string) (int, string) {
	line = strings.TrimSpace(line)
	info := strings.TrimLeft(line, "`")
	return len(line) - len(info), strings.TrimSpace(info)
}

func chiefFenceBody(text string, width int) (body, after string, closed bool) {
	for rest := text; rest != ""; {
		line, tail, _ := strings.Cut(rest, "\n")
		if n, info := chiefFence(line); n >= width && info == "" {
			return strings.TrimSpace(text[:len(text)-len(rest)]), tail, true
		}
		rest = tail
	}
	return "", "", false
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
