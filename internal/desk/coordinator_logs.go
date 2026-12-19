package desk

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"vernier/internal/coordinator"
	deskruntime "vernier/internal/desk/runtime"
)

const (
	defaultCoordLogRingBytes = 128 * 1024
	defaultCoordLogTailLines = 120
	maxDiskTailReadBytes     = 256 * 1024
	coordLogSSEThrottle      = 250 * time.Millisecond
)

type dispatchLogStream struct {
	mu           sync.Mutex
	dispatchID   int64
	logPath      string
	file         *os.File
	ring         *deskruntime.LogBuffer
	fileWritten  int64
	maxFileBytes int64
	truncated    bool
	closed       bool
	lastSSEAt    time.Time
	onPublish    func(dispatchID int64)
}

func newDispatchLogStream(dispatchID int64, logPath string, maxFileBytes int64, onPublish func(int64)) (*dispatchLogStream, error) {
	if maxFileBytes <= 0 {
		maxFileBytes = coordinator.DefaultLogMaxBytes
	}
	var file *os.File
	if strings.TrimSpace(logPath) != "" {
		dir := filepath.Dir(logPath)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("create coordinator log dir: %w", err)
		}
		f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return nil, fmt.Errorf("open coordinator log file: %w", err)
		}
		file = f
	}
	return &dispatchLogStream{
		dispatchID:   dispatchID,
		logPath:      logPath,
		file:         file,
		ring:         deskruntime.NewLogBuffer(defaultCoordLogRingBytes),
		maxFileBytes: maxFileBytes,
		onPublish:    onPublish,
	}, nil
}

func (s *dispatchLogStream) Append(stream coordinator.StreamKind, line string) {
	if s == nil {
		return
	}
	formatted := formatLogEntry(stream, line)
	var shouldPublish bool
	s.mu.Lock()
	if !s.closed {
		_, _ = s.ring.Write([]byte(formatted))
		s.writeFileLocked(formatted)
		if s.onPublish != nil && time.Since(s.lastSSEAt) >= coordLogSSEThrottle {
			s.lastSSEAt = time.Now()
			shouldPublish = true
		}
	}
	s.mu.Unlock()
	if shouldPublish {
		s.onPublish(s.dispatchID)
	}
}

func (s *dispatchLogStream) writeFileLocked(entry string) {
	if s.file == nil || s.truncated {
		return
	}
	if s.fileWritten+int64(len(entry)) > s.maxFileBytes {
		notice := "[coordinator] log file size limit reached; further output truncated\n"
		_, _ = s.file.WriteString(notice)
		s.fileWritten += int64(len(notice))
		s.truncated = true
		return
	}
	n, _ := s.file.WriteString(entry)
	s.fileWritten += int64(n)
}

func (s *dispatchLogStream) Tail(maxLines int) string {
	if s == nil {
		return ""
	}
	if maxLines <= 0 {
		maxLines = defaultCoordLogTailLines
	}
	return s.ring.Tail(maxLines)
}

func (s *dispatchLogStream) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	f := s.file
	s.file = nil
	s.mu.Unlock()
	if f != nil {
		_ = f.Close()
	}
}

func formatLogEntry(stream coordinator.StreamKind, line string) string {
	prefix := "[out] "
	if stream == coordinator.StreamStderr {
		prefix = "[err] "
	}
	clean := strings.TrimRight(line, "\r\n")
	return prefix + clean + "\n"
}

type coordinatorLogStore struct {
	mu           sync.RWMutex
	baseDir      string
	maxFileBytes int64
	streams      map[int64]*dispatchLogStream
	onPublish    func(dispatchID int64)
}

func newCoordinatorLogStore(baseDir string, maxFileBytes int64, onPublish func(int64)) *coordinatorLogStore {
	if maxFileBytes <= 0 {
		maxFileBytes = coordinator.DefaultLogMaxBytes
	}
	return &coordinatorLogStore{
		baseDir:      strings.TrimSpace(baseDir),
		maxFileBytes: maxFileBytes,
		streams:      make(map[int64]*dispatchLogStream),
		onPublish:    onPublish,
	}
}

func (ls *coordinatorLogStore) Open(dispatchID int64) (*dispatchLogStream, string, error) {
	logPath := ""
	if ls.baseDir != "" {
		logPath = filepath.Join(ls.baseDir, fmt.Sprintf("dispatch-%d.log", dispatchID))
	}
	stream, err := newDispatchLogStream(dispatchID, logPath, ls.maxFileBytes, ls.onPublish)
	if err != nil {
		return nil, "", err
	}
	ls.mu.Lock()
	if prev, ok := ls.streams[dispatchID]; ok {
		prev.Close()
	}
	ls.streams[dispatchID] = stream
	ls.mu.Unlock()
	return stream, logPath, nil
}

func (ls *coordinatorLogStore) Tail(dispatchID int64, maxLines int) (string, bool) {
	ls.mu.RLock()
	stream, ok := ls.streams[dispatchID]
	ls.mu.RUnlock()
	if !ok {
		return "", false
	}
	return stream.Tail(maxLines), true
}

func (ls *coordinatorLogStore) CloseStream(dispatchID int64) {
	ls.mu.RLock()
	stream := ls.streams[dispatchID]
	ls.mu.RUnlock()
	if stream != nil {
		stream.Close()
	}
}

func (ls *coordinatorLogStore) CloseAll() {
	ls.mu.Lock()
	streams := make([]*dispatchLogStream, 0, len(ls.streams))
	for _, s := range ls.streams {
		streams = append(streams, s)
	}
	ls.mu.Unlock()
	for _, s := range streams {
		s.Close()
	}
}

func readTailFromFile(path string, maxLines int) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", nil
	}
	if maxLines <= 0 {
		maxLines = defaultCoordLogTailLines
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	size := info.Size()
	if size <= 0 {
		return "", nil
	}
	offset := max(size-maxDiskTailReadBytes, 0)
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return "", err
		}
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxDiskTailReadBytes))
	if err != nil {
		return "", err
	}
	text := strings.TrimRight(string(raw), "\n")
	if text == "" {
		return "", nil
	}
	lines := strings.Split(text, "\n")
	if offset > 0 && len(lines) > 1 {
		lines = lines[1:]
	}
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return strings.Join(lines, "\n"), nil
}
