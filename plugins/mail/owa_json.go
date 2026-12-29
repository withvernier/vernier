package mail

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

const (
	owaTypeKey          = "__type"
	maxOWAErrorDiagRune = 160
)

// marshalOWAJSON serializes v to JSON while guaranteeing that "__type" is emitted
// as the very first key in every JSON object represented by map[string]any.
// Exchange OWA's WCF DataContractJsonSerializer rejects polymorphic objects unless
// "__type" appears first, whereas encoding/json sorts map keys lexicographically
// (placing uppercase ASCII keys before '_').
func marshalOWAJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	if err := writeOWAJSON(&buf, v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeOWAJSON(buf *bytes.Buffer, v any) error {
	switch val := v.(type) {
	case nil:
		buf.WriteString("null")
		return nil
	case map[string]any:
		return writeOWAJSONMap(buf, val)
	case []any:
		if val == nil {
			buf.WriteString("null")
			return nil
		}
		buf.WriteByte('[')
		for i, elem := range val {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeOWAJSON(buf, elem); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
		return nil
	case []map[string]any:
		if val == nil {
			buf.WriteString("null")
			return nil
		}
		buf.WriteByte('[')
		for i, elem := range val {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeOWAJSONMap(buf, elem); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
		return nil
	default:
		raw, err := json.Marshal(val)
		if err != nil {
			return err
		}
		buf.Write(raw)
		return nil
	}
}

func writeOWAJSONMap(buf *bytes.Buffer, m map[string]any) error {
	if m == nil {
		buf.WriteString("null")
		return nil
	}
	buf.WriteByte('{')
	first := true
	if typeVal, ok := m[owaTypeKey]; ok {
		buf.WriteString(`"__type":`)
		if err := writeOWAJSON(buf, typeVal); err != nil {
			return err
		}
		first = false
	}

	keys := make([]string, 0, len(m))
	for k := range m {
		if k == owaTypeKey {
			continue
		}
		keys = append(keys, k)
	}
	slices.Sort(keys)

	for _, k := range keys {
		if !first {
			buf.WriteByte(',')
		}
		first = false
		keyBytes, err := json.Marshal(k)
		if err != nil {
			return err
		}
		buf.Write(keyBytes)
		buf.WriteByte(':')
		if err := writeOWAJSON(buf, m[k]); err != nil {
			return err
		}
	}
	buf.WriteByte('}')
	return nil
}

// formatOWAServiceHTTPError builds a sanitized APIError for non-200 responses from
// /owa/service.svc, optionally including a scrubbed X-OWA-Error diagnostic header.
func formatOWAServiceHTTPError(action string, statusCode int, owaErrorHeader string, secrets ...string) *APIError {
	kind := ErrorKindUpstream
	if statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden {
		kind = ErrorKindAuth
	}
	msg := fmt.Sprintf("OWA action %s вернул HTTP %d", action, statusCode)
	if trimmed := strings.TrimSpace(owaErrorHeader); trimmed != "" {
		scrubbed := NewSecretScrubber(nil, secrets...).Scrub(trimmed)
		if safeErr := sanitizeInlineText(scrubbed, maxOWAErrorDiagRune); safeErr != "" {
			msg = fmt.Sprintf("%s (X-OWA-Error=%s)", msg, safeErr)
		}
	}
	return &APIError{
		Kind:       kind,
		StatusCode: statusCode,
		Message:    msg,
	}
}
