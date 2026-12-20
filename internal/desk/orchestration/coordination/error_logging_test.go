package coordination_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"vernier/internal/desk/events"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/pgops"

	"github.com/tmaxmax/go-sse"
)

type capturedLogSink struct {
	mu      sync.Mutex
	entries []string
}

func (s *capturedLogSink) printf(format string, args ...any) {
	s.mu.Lock()
	s.entries = append(s.entries, fmt.Sprintf(format, args...))
	s.mu.Unlock()
}

func (s *capturedLogSink) snapshot() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.entries))
	copy(out, s.entries)
	return out
}

func TestErrorLoggingNilAndIgnored(t *testing.T) {
	sink := &capturedLogSink{}
	restore := pgops.SetNonFatalErrLoggerForTest(sink.printf)
	defer restore()

	pgops.LogNonFatalErr("commands.mark_succeeded", nil)
	pgops.LogNonFatalErr("sse.subscribe", context.Canceled, context.Canceled)
	pgops.LogNonFatalErr("sse.subscribe", fmt.Errorf("stream closed: %w", sse.ErrProviderClosed), context.Canceled, sse.ErrProviderClosed)
	pgops.LogNonFatalErr("commands.mark_failed", errors.New("connection refused"), nil, context.Canceled)
	pgops.LogNonFatalErr("   ", errors.New("unexpected failure"))

	got := sink.snapshot()
	if len(got) != 2 {
		t.Fatalf("expected 2 logged entries, got %d: %v", len(got), got)
	}
	if got[0] != "desk: commands.mark_failed: connection refused" {
		t.Fatalf("unexpected first log entry: %q", got[0])
	}
	if got[1] != "desk: unknown: unexpected failure" {
		t.Fatalf("unexpected second log entry: %q", got[1])
	}

	// Passing nil resets safely to the default logger without panicking.
	resetRestore := pgops.SetNonFatalErrLoggerForTest(nil)
	resetRestore()
}

func TestErrorLoggingSanitizesSecrets(t *testing.T) {
	sink := &capturedLogSink{}
	restore := pgops.SetNonFatalErrLoggerForTest(sink.printf)
	defer restore()

	pgops.LogNonFatalErr("db.connect", errors.New("postgres://admin:supersecret@127.0.0.1:5432/vrn?password=topsecret"))
	pgops.LogNonFatalErr("db.query", errors.New("dial failed: postgresql://svc:my-pass@localhost:5432/db token=tok123"))

	got := sink.snapshot()
	if len(got) != 2 {
		t.Fatalf("expected 2 logged entries, got %d: %v", len(got), got)
	}
	for _, entry := range got {
		for _, leaked := range []string{"supersecret", "topsecret", "my-pass", "tok123"} {
			if strings.Contains(entry, leaked) {
				t.Fatalf("log entry leaked secret %q: %q", leaked, entry)
			}
		}
		if !strings.Contains(entry, "***") {
			t.Fatalf("expected masked credentials in log entry: %q", entry)
		}
	}
}

func TestErrorLoggingFormattedOp(t *testing.T) {
	sink := &capturedLogSink{}
	restore := pgops.SetNonFatalErrLoggerForTest(sink.printf)
	defer restore()

	pgops.LogNonFatalErrf(nil, "commands.mark_succeeded(id=%s)", "cmd-nil")
	pgops.LogNonFatalErrf(errors.New("timeout"), "commands.mark_succeeded(id=%s)", "cmd-42")

	got := sink.snapshot()
	if len(got) != 1 {
		t.Fatalf("expected 1 logged entry, got %d: %v", len(got), got)
	}
	if got[0] != "desk: commands.mark_succeeded(id=cmd-42): timeout" {
		t.Fatalf("unexpected formatted log entry: %q", got[0])
	}
}

func TestErrorLoggingConcurrentSafe(t *testing.T) {
	sink := &capturedLogSink{}
	restore := pgops.SetNonFatalErrLoggerForTest(sink.printf)
	defer restore()

	const workers = 16
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := range workers {
		go func(id int) {
			defer wg.Done()
			pgops.LogNonFatalErrf(fmt.Errorf("err-%d", id), "worker.op(%d)", id)
		}(i)
	}
	wg.Wait()

	if got := len(sink.snapshot()); got != workers {
		t.Fatalf("expected %d concurrent log entries, got %d", workers, got)
	}
}

func TestErrorLoggingCrashLocksSyncDirAndDurableWrite(t *testing.T) {
	missingDir := filepath.Join(t.TempDir(), "does-not-exist")
	if err := pgops.SyncDirBestEffort(missingDir); err == nil {
		t.Fatalf("expected pgops.SyncDirBestEffort to return an error for missing dir %s", missingDir)
	}

	dir := t.TempDir()
	target := filepath.Join(dir, "durable.txt")
	if err := pgops.WriteFileAtomicDurable(target, []byte("hello"), 0600); err != nil {
		t.Fatalf("pgops.WriteFileAtomicDurable failed: %v", err)
	}
	raw, err := os.ReadFile(target)
	if err != nil || string(raw) != "hello" {
		t.Fatalf("unexpected file contents: raw=%q err=%v", raw, err)
	}
	if err := pgops.WriteFileAtomicDurable(filepath.Join(missingDir, "x.txt"), []byte("x"), 0600); err == nil {
		t.Fatalf("expected pgops.WriteFileAtomicDurable to fail for missing parent dir")
	}
}

func TestErrorLoggingCoordinatorSSEUnmarshalLogsError(t *testing.T) {
	sink := &capturedLogSink{}
	restore := pgops.SetNonFatalErrLoggerForTest(sink.printf)
	defer restore()

	ch := make(chan StreamEvent, 1)
	adapter := &coordination.CoordinatorSSEAdapter{Events: ch}
	msg := &sse.Message{Type: sse.Type("update")}
	msg.AppendData("{not-json")
	if err := adapter.Send(msg); err != nil {
		t.Fatalf("unexpected Send error: %v", err)
	}

	got := sink.snapshot()
	if len(got) != 1 || !strings.HasPrefix(got[0], "desk: coordinator.sse_unmarshal: ") {
		t.Fatalf("expected coordinator.sse_unmarshal log, got %v", got)
	}
}

type nonFlushingResponseWriter struct {
	header http.Header
	code   int
	body   strings.Builder
}

func (w *nonFlushingResponseWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *nonFlushingResponseWriter) Write(p []byte) (int, error) {
	return w.body.Write(p)
}

func (w *nonFlushingResponseWriter) WriteHeader(statusCode int) {
	w.code = statusCode
}

func TestErrorLoggingSSEUpgradeAndDeadlineBehavior(t *testing.T) {
	sink := &capturedLogSink{}
	restore := pgops.SetNonFatalErrLoggerForTest(sink.printf)
	defer restore()

	broker := events.NewEventBroker(0)
	defer func() { _ = broker.Shutdown(t.Context()) }()

	// A non-flushing writer triggers sse.upgrade error logging while suppressing
	// expected http.ErrNotSupported from SetWriteDeadline.
	w := &nonFlushingResponseWriter{}
	req := httptest.NewRequest(http.MethodGet, "/api/events", nil)
	broker.ServeTopic(w, req, sseTopicOperator)

	if w.code != http.StatusInternalServerError {
		t.Fatalf("expected 500 on failed SSE upgrade, got %d", w.code)
	}
	got := sink.snapshot()
	if len(got) != 1 || !strings.HasPrefix(got[0], "desk: sse.upgrade: ") {
		t.Fatalf("expected single sse.upgrade log (and no SetWriteDeadline noise), got %v", got)
	}
}
