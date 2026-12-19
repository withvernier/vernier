package coord

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"vernier/internal/coordinator"
)

const (
	defaultCoordLogRingBytes = 128 * 1024
	defaultCoordLogTailLines = 120
	maxDiskTailReadBytes     = 256 * 1024
	coordLogSSEThrottle      = 250 * time.Millisecond
)

// LogBuffer stores the bounded in-memory tail for one dispatch.
type LogBuffer interface {
	io.Writer
	Tail(maxLines int) string
}

type DispatchLogStream struct {
	mu           sync.Mutex
	dispatchID   int64
	logPath      string
	file         *os.File
	ring         LogBuffer
	fileWritten  int64
	maxFileBytes int64
	truncated    bool
	closed       bool
	lastSSEAt    time.Time
	onPublish    func(dispatchID int64)
}

func newDispatchLogStream(dispatchID int64, logPath string, maxFileBytes int64, onPublish func(int64), ring LogBuffer) (*DispatchLogStream, error) {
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
	return &DispatchLogStream{
		dispatchID:   dispatchID,
		logPath:      logPath,
		file:         file,
		ring:         ring,
		maxFileBytes: maxFileBytes,
		onPublish:    onPublish,
	}, nil
}

func (s *DispatchLogStream) Append(stream coordinator.StreamKind, line string) {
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

func (s *DispatchLogStream) writeFileLocked(entry string) {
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

func (s *DispatchLogStream) Tail(maxLines int) string {
	if s == nil {
		return ""
	}
	if maxLines <= 0 {
		maxLines = defaultCoordLogTailLines
	}
	return s.ring.Tail(maxLines)
}

func (s *DispatchLogStream) Close() {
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

type LogStore struct {
	newBuffer    func(int) LogBuffer
	mu           sync.RWMutex
	baseDir      string
	maxFileBytes int64
	streams      map[int64]*DispatchLogStream
	onPublish    func(dispatchID int64)
}

func NewLogStore(baseDir string, maxFileBytes int64, onPublish func(int64), newBuffer func(int) LogBuffer) *LogStore {
	if maxFileBytes <= 0 {
		maxFileBytes = coordinator.DefaultLogMaxBytes
	}
	return &LogStore{
		newBuffer:    newBuffer,
		baseDir:      strings.TrimSpace(baseDir),
		maxFileBytes: maxFileBytes,
		streams:      make(map[int64]*DispatchLogStream),
		onPublish:    onPublish,
	}
}

func (ls *LogStore) Open(dispatchID int64) (*DispatchLogStream, string, error) {
	logPath := ""
	if ls.baseDir != "" {
		logPath = filepath.Join(ls.baseDir, fmt.Sprintf("dispatch-%d.log", dispatchID))
	}
	stream, err := newDispatchLogStream(dispatchID, logPath, ls.maxFileBytes, ls.onPublish, ls.newBuffer(defaultCoordLogRingBytes))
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

func (ls *LogStore) Tail(dispatchID int64, maxLines int) (string, bool) {
	ls.mu.RLock()
	stream, ok := ls.streams[dispatchID]
	ls.mu.RUnlock()
	if !ok {
		return "", false
	}
	return stream.Tail(maxLines), true
}

func (ls *LogStore) CloseStream(dispatchID int64) {
	ls.mu.RLock()
	stream := ls.streams[dispatchID]
	ls.mu.RUnlock()
	if stream != nil {
		stream.Close()
	}
}

func (ls *LogStore) CloseAll() {
	ls.mu.Lock()
	streams := make([]*DispatchLogStream, 0, len(ls.streams))
	for _, s := range ls.streams {
		streams = append(streams, s)
	}
	ls.mu.Unlock()
	for _, s := range streams {
		s.Close()
	}
}

func ReadTailFromFile(path string, maxLines int) (string, error) {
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
