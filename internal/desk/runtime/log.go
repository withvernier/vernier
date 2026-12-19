package runtime

import (
	"strings"
	"sync"
)

const (
	DefaultLogBytes  = 64 * 1024
	DefaultTailLines = 120
)

// LogBuffer is a concurrent writer retaining the most recent bytes of runner output.
type LogBuffer struct {
	mu       sync.Mutex
	maxBytes int
	buf      []byte
}

// NewLogBuffer uses DefaultLogBytes when maxBytes is not positive.
func NewLogBuffer(maxBytes int) *LogBuffer {
	if maxBytes <= 0 {
		maxBytes = DefaultLogBytes
	}
	return &LogBuffer{maxBytes: maxBytes}
}

func (b *LogBuffer) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(p) >= b.maxBytes {
		b.buf = append(b.buf[:0], p[len(p)-b.maxBytes:]...)
		return len(p), nil
	}
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.maxBytes {
		drop := len(b.buf) - b.maxBytes
		copy(b.buf, b.buf[drop:])
		b.buf = b.buf[:b.maxBytes]
	}
	return len(p), nil
}

// Tail returns the last maxLines of output, using DefaultTailLines for nonpositive limits.
func (b *LogBuffer) Tail(maxLines int) string {
	b.mu.Lock()
	raw := string(b.buf)
	b.mu.Unlock()
	if raw == "" {
		return ""
	}
	if maxLines <= 0 {
		maxLines = DefaultTailLines
	}
	lines := strings.Split(strings.TrimRight(raw, "\n"), "\n")
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return strings.Join(lines, "\n")
}
