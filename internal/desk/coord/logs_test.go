package coord

import (
	"strings"
	"testing"

	"vernier/internal/coordinator"
)

type testLogBuffer struct{ strings.Builder }

func (b *testLogBuffer) Tail(_ int) string { return b.String() }

func TestDispatchLogDiskLimitPreservesLiveOutput(t *testing.T) {
	var published int64
	store := NewLogStore(t.TempDir(), int64(len("[out] a\n")), func(id int64) { published = id }, func(size int) LogBuffer {
		if size != defaultCoordLogRingBytes {
			t.Fatalf("ring size = %d", size)
		}
		return &testLogBuffer{}
	})
	defer store.CloseAll()
	stream, path, err := store.Open(7)
	if err != nil {
		t.Fatal(err)
	}
	stream.Append(coordinator.StreamStdout, "a\r\n")
	stream.Append(coordinator.StreamStderr, "b")
	store.CloseStream(7)
	stream.Append(coordinator.StreamStdout, "discard")
	if got, ok := store.Tail(7, 10); !ok || got != "[out] a\n[err] b\n" || published != 7 {
		t.Fatalf("tail = %q, ok = %v, published = %d", got, ok, published)
	}
	if got, err := ReadTailFromFile(path, 1); err != nil || got != "[coordinator] log file size limit reached; further output truncated" {
		t.Fatalf("disk tail = %q, %v", got, err)
	}
}
