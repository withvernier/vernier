package coordination

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPruneCoordinatorLogsEnforcesAgeCountAndBytesWhileKeepingActive(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

	writeLog := func(name string, size int, age time.Duration) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
		ts := now.Add(-age)
		if err := os.Chtimes(p, ts, ts); err != nil {
			t.Fatal(err)
		}
		return p
	}

	expired := writeLog("dispatch-1.log", 100, 10*24*time.Hour)
	oldestKept := writeLog("dispatch-2.log", 200, 3*24*time.Hour)
	middleKept := writeLog("dispatch-3.log", 200, 2*24*time.Hour)
	newestKept := writeLog("dispatch-4.log", 150, 1*24*time.Hour)
	activeRecent := writeLog("dispatch-5.log", 500, 1*time.Minute)
	otherFile := writeLog("notes.txt", 500, 30*24*time.Hour)

	removed, reclaimed := PruneCoordinatorLogs(dir, now, 7*24*time.Hour, 2, 360)
	if removed != 2 || reclaimed != 300 {
		t.Fatalf("expected 2 files / 300 bytes removed, got removed=%d reclaimed=%d", removed, reclaimed)
	}
	for _, gone := range []string{expired, oldestKept} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be pruned, stat err=%v", gone, err)
		}
	}
	for _, present := range []string{middleKept, newestKept, activeRecent, otherFile} {
		if _, err := os.Stat(present); err != nil {
			t.Fatalf("expected %s to remain, stat err=%v", present, err)
		}
	}
}
