package riskpath

import "strings"

const (
	// DefaultTaskPrefix is the fallback key prefix when project.task_prefix is omitted.
	DefaultTaskPrefix = "VRN"

	minTaskPrefixLen = 2
	maxTaskPrefixLen = 10
	maxInt64Value    = int64(^uint64(0) >> 1)
)

// TaskPrefixError describes a task prefix validation failure without extra stdlib dependencies.
type TaskPrefixError string

func (e TaskPrefixError) Error() string {
	return string(e)
}

// ValidateTaskPrefix trims and normalizes a task prefix against ^[A-Z][A-Z0-9]{1,9}$.
func ValidateTaskPrefix(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", TaskPrefixError("префикс задачи не может быть пустым")
	}
	if len(trimmed) < minTaskPrefixLen || len(trimmed) > maxTaskPrefixLen {
		return "", TaskPrefixError("префикс задачи должен содержать от 2 до 10 символов [A-Z0-9]")
	}
	var buf [maxTaskPrefixLen]byte
	for i := 0; i < len(trimmed); i++ {
		b := asciiUpperByte(trimmed[i])
		isLetter := b >= 'A' && b <= 'Z'
		isDigit := b >= '0' && b <= '9'
		if i == 0 && !isLetter {
			return "", TaskPrefixError("префикс задачи должен начинаться с латинской буквы [A-Z]")
		}
		if i > 0 && !isLetter && !isDigit {
			return "", TaskPrefixError("префикс задачи допускает только символы [A-Z0-9]")
		}
		buf[i] = b
	}
	return string(buf[:len(trimmed)]), nil
}

// NormalizeTaskPrefix returns the validated uppercase prefix or DefaultTaskPrefix.
func NormalizeTaskPrefix(raw string) string {
	if norm, err := ValidateTaskPrefix(raw); err == nil {
		return norm
	}
	return DefaultTaskPrefix
}

// FormatTaskKey formats a task key as "<PREFIX>-<number>" using a normalized prefix.
func FormatTaskKey(prefix string, number int64) string {
	return NormalizeTaskPrefix(prefix) + "-" + formatInt64(number)
}

// ParseTaskKey strictly parses "<PREFIX>-<number>" for the expected prefix (or DefaultTaskPrefix
// when prefix is empty), returning a positive int64 task number.
func ParseTaskKey(prefix, raw string) (int64, bool) {
	wantPrefix := DefaultTaskPrefix
	if strings.TrimSpace(prefix) != "" {
		var err error
		wantPrefix, err = ValidateTaskPrefix(prefix)
		if err != nil {
			return 0, false
		}
	}
	trimmed := strings.TrimSpace(raw)
	rawPrefix, rawNum, ok := strings.Cut(trimmed, "-")
	if !ok || rawNum == "" || len(rawPrefix) != len(wantPrefix) {
		return 0, false
	}
	for i := 0; i < len(rawPrefix); i++ {
		if asciiUpperByte(rawPrefix[i]) != wantPrefix[i] {
			return 0, false
		}
	}
	return parsePositiveInt64(rawNum)
}

func asciiUpperByte(b byte) byte {
	if b >= 'a' && b <= 'z' {
		return b - ('a' - 'A')
	}
	return b
}

func formatInt64(n int64) string {
	var buf [20]byte
	neg := n < 0
	var u uint64
	if neg {
		u = uint64(-(n + 1)) + 1
	} else {
		u = uint64(n)
	}
	i := len(buf)
	for {
		i--
		buf[i] = byte('0' + u%10)
		u /= 10
		if u == 0 {
			break
		}
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func parsePositiveInt64(raw string) (int64, bool) {
	if raw == "" || raw[0] < '1' || raw[0] > '9' {
		return 0, false
	}
	var n int64
	for i := 0; i < len(raw); i++ {
		b := raw[i]
		if b < '0' || b > '9' {
			return 0, false
		}
		d := int64(b - '0')
		if n > (maxInt64Value-d)/10 {
			return 0, false
		}
		n = n*10 + d
	}
	return n, true
}
