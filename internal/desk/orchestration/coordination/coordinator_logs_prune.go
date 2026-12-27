package coordination

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

const (
	defaultCoordLogMaxAge      = 7 * 24 * time.Hour
	defaultCoordLogMaxFiles    = 200
	defaultCoordLogMaxBytes    = int64(256 << 20)
	coordLogActiveGracePeriod  = 5 * time.Minute
	coordLogPruneMinIntervalNS = int64(time.Hour)
)

var lastCoordLogPruneUnixNano atomic.Int64

type coordLogFileEntry struct {
	path    string
	modTime time.Time
	size    int64
}

func scheduleCoordinatorLogPrune(dir string) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return
	}
	now := time.Now().UnixNano()
	prev := lastCoordLogPruneUnixNano.Load()
	if prev > 0 && now-prev < coordLogPruneMinIntervalNS {
		return
	}
	if !lastCoordLogPruneUnixNano.CompareAndSwap(prev, now) {
		return
	}
	go func() {
		_, _ = PruneCoordinatorLogs(dir, time.Now(), defaultCoordLogMaxAge, defaultCoordLogMaxFiles, defaultCoordLogMaxBytes)
	}()
}

// PruneCoordinatorLogs removes stale or oversized dispatch-*.log files in dir
// while preserving non-log files, symlinks, and recently active logs (< 5m old).
func PruneCoordinatorLogs(dir string, now time.Time, maxAge time.Duration, maxFiles int, maxTotalBytes int64) (int, int64) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return 0, 0
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, 0
	}
	var kept []coordLogFileEntry
	var removed int
	var reclaimed int64

	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || e.Type()&os.ModeSymlink != 0 || !isPrunableCoordLogName(name) {
			continue
		}
		info, infoErr := e.Info()
		if infoErr != nil || !info.Mode().IsRegular() {
			continue
		}
		age := now.Sub(info.ModTime())
		if age < coordLogActiveGracePeriod {
			continue
		}
		fullPath := filepath.Join(dir, name)
		if maxAge > 0 && age > maxAge {
			if os.Remove(fullPath) == nil {
				removed++
				reclaimed += info.Size()
			}
			continue
		}
		kept = append(kept, coordLogFileEntry{
			path:    fullPath,
			modTime: info.ModTime(),
			size:    info.Size(),
		})
	}

	// Sort oldest first so count and total-byte caps evict the stalest logs first.
	slices.SortFunc(kept, func(a, b coordLogFileEntry) int {
		if a.modTime.Before(b.modTime) {
			return -1
		}
		if a.modTime.After(b.modTime) {
			return 1
		}
		return strings.Compare(a.path, b.path)
	})

	var totalBytes int64
	for _, item := range kept {
		totalBytes += item.size
	}
	remaining := len(kept)
	for _, item := range kept {
		overFiles := maxFiles > 0 && remaining > maxFiles
		overBytes := maxTotalBytes > 0 && totalBytes > maxTotalBytes
		if !overFiles && !overBytes {
			break
		}
		if os.Remove(item.path) == nil {
			removed++
			reclaimed += item.size
			remaining--
			totalBytes -= item.size
		}
	}
	return removed, reclaimed
}

func isPrunableCoordLogName(name string) bool {
	return strings.HasPrefix(name, "dispatch-") && strings.HasSuffix(name, ".log")
}
