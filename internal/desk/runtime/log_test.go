package runtime

import (
	"strings"
	"sync"
	"testing"
)

func TestLogBufferRetainsExactByteSuffix(t *testing.T) {
	b := NewLogBuffer(8)
	if got := b.Tail(1); got != "" {
		t.Fatalf("new buffer contains %q", got)
	}
	var all string
	for _, chunk := range []string{"", "first\n", "two\n", "12345678", "a longer chunk\n", "tail\n"} {
		n, err := b.Write([]byte(chunk))
		if n != len(chunk) || err != nil {
			t.Fatalf("Write(%q) = %d, %v", chunk, n, err)
		}
		all += chunk
		want := all[max(0, len(all)-8):]
		if got := string(b.buf); got != want {
			t.Fatalf("stored %q, want %q", got, want)
		}
		if got := b.Tail(1); got != lastLine(want) {
			t.Fatalf("tail = %q for %q", got, want)
		}
	}
}

func lastLine(s string) string {
	s = strings.TrimRight(s, "\n")
	return s[strings.LastIndexByte(s, '\n')+1:]
}

func TestLogBufferDefaultLimits(t *testing.T) {
	b := NewLogBuffer(0)
	_, _ = b.Write([]byte(strings.Repeat("x\n", 40000)))
	if got := len(b.buf); got != 64*1024 {
		t.Fatalf("stored %d bytes, want 64 KiB", got)
	}
	if got := b.Tail(0); got != strings.Repeat("x\n", 119)+"x" {
		t.Fatal("default tail must retain 120 lines")
	}
}

func TestLogBufferConcurrentTail(t *testing.T) {
	b := NewLogBuffer(1024)
	var wg sync.WaitGroup
	for _, line := range []string{"a\n", "b\n"} {
		wg.Go(func() {
			for range 200 {
				if n, err := b.Write([]byte(line)); n != 2 || err != nil {
					t.Errorf("Write = %d, %v", n, err)
					return
				}
				if got := b.Tail(1); got != "a" && got != "b" {
					t.Errorf("partial line %q", got)
					return
				}
			}
		})
	}
	wg.Wait()
	tail := b.Tail(400)
	if strings.Count(tail, "a") != 200 || strings.Count(tail, "b") != 200 || strings.Count(tail, "\n") != 399 {
		t.Fatalf("incomplete concurrent log: %q", tail)
	}
}
