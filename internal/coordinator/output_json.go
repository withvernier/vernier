package coordinator

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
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
	payload, _, ok := chiefPayloadWithMeta(text, tag)
	return payload, ok
}

func chiefPayloadWithMeta(text, tag string) (string, bool, bool) {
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
				return "", true, false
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
		return named, true, true
	}
	if fallbacks > 0 {
		return generic, true, fallbacks == 1 && generic != ""
	}
	return text, false, strings.HasPrefix(text, "{") && strings.HasSuffix(text, "}")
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

// extractLastValidChiefJSONObject recovers from unfenced multi-object runner streams
// (e.g., intermediate status JSON followed by the final ChiefTurnOutput JSON) while
// preserving fail-closed rejection for trailing garbage, invalid last objects, or
// conflicting action cards in earlier objects.
func extractLastValidChiefJSONObject(raw string) ([]byte, bool) {
	objs, ok := splitConsecutiveJSONObjects(raw)
	if !ok || len(objs) < 2 {
		return nil, false
	}
	lastNorm, err := ValidateAndNormalizeChiefTurnOutputJSON(objs[len(objs)-1])
	if err != nil {
		return nil, false
	}
	for _, prev := range objs[:len(objs)-1] {
		prevNorm, pErr := ValidateAndNormalizeChiefTurnOutputJSON(prev)
		if pErr != nil || bytes.Equal(prevNorm, lastNorm) {
			continue
		}
		var prevDoc struct {
			ActionCards []json.RawMessage `json:"action_cards"`
		}
		if json.Unmarshal(prevNorm, &prevDoc) == nil && len(prevDoc.ActionCards) > 0 {
			return nil, false
		}
	}
	return lastNorm, true
}

func splitConsecutiveJSONObjects(raw string) ([][]byte, bool) {
	dec := json.NewDecoder(strings.NewReader(raw))
	var objs [][]byte
	for {
		var val json.RawMessage
		err := dec.Decode(&val)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, false
		}
		trimmed := bytes.TrimSpace(val)
		if !bytes.HasPrefix(trimmed, []byte("{")) {
			return nil, false
		}
		objs = append(objs, trimmed)
		if len(objs) > 16 {
			return nil, false
		}
	}
	return objs, len(objs) > 0
}

// DiagnoseChiefOutputFormat returns a secret-free structural summary of Chief output
// for coordinator logs when vrn-actions JSON parsing fails.
func DiagnoseChiefOutputFormat(raw string) string {
	text := outputText(raw)
	payload, fenced, ok := chiefPayloadWithMeta(text, "vrn-actions")
	objCount := 0
	if ok {
		if objs, valid := splitConsecutiveJSONObjects(payload); valid {
			objCount = len(objs)
		}
	}
	return fmt.Sprintf("bytes=%d payload_bytes=%d fenced=%t payload_ok=%t json_objects=%d", len(text), len(payload), fenced, ok, objCount)
}
