package deskkit

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ParseHolder normalizes an executor name, requiring it for wave workers.
func ParseHolder(raw string, allowDefault bool) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		if allowDefault {
			return "agent", nil
		}
		return "", Problem("Укажите исполнителя")
	}
	if utf8.RuneCountInString(name) > 64 {
		return "", Problem("Имя исполнителя не должно превышать 64 символа")
	}
	for _, r := range name {
		if !unicode.IsPrint(r) {
			return "", Problem("Имя исполнителя содержит недопустимые символы")
		}
	}
	return name, nil
}

// DecodeRunPaths reads the optional JSON path list stored with a run.
func DecodeRunPaths(raw json.RawMessage) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var out []string
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// RunTaskNumber maps a missing task number to the legacy zero value.
func RunTaskNumber(p *int32) int {
	if p == nil {
		return 0
	}
	return int(*p)
}

// FormatOverlapPaths limits the paths shown in a conflict message.
func FormatOverlapPaths(paths []string) string {
	const limit = 5
	if len(paths) <= limit {
		return strings.Join(paths, ", ")
	}
	return fmt.Sprintf("%s и ещё %d", strings.Join(paths[:limit], ", "), len(paths)-limit)
}
