package rag

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestDownloadLlamaModelConcurrentSameSpec(t *testing.T) {
	const workers, chunkSize, chunkCount = 6, 8 * 1024, 8
	payload := bytes.Repeat([]byte("synthetic-gguf-concurrent-block!"), (chunkSize*chunkCount)/32)
	wantHash := sha256Hex(payload)

	allStarted, markStarted := newStartBarrier(workers)
	var active, maxActive atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recordMaxConcurrent(&active, &maxActive)
		defer active.Add(-1)
		markStarted()
		if !waitSignalOrDone(r.Context(), allStarted) {
			return
		}
		streamChunks(w, r, payload, chunkSize, 5*time.Millisecond, -1, nil)
	}))
	defer srv.Close()

	modelsDir := filepath.Join(t.TempDir(), "models")
	spec := LlamaModelSpec{
		Role:        LlamaRoleEmbed,
		ID:          "concurrent-test",
		FileName:    "concurrent-model.gguf",
		DownloadURL: srv.URL + "/model.gguf",
		SHA256:      wantHash,
	}
	opts := LlamaDownloadOptions{HTTPClient: srv.Client(), AllowTestHTTP: true, AllowedHosts: []string{"127.0.0.1"}}

	type result struct {
		path string
		err  error
	}
	results := make([]result, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			p, err := downloadLlamaModel(context.Background(), spec, modelsDir, nil, opts)
			results[idx] = result{path: p, err: err}
		}(i)
	}
	wg.Wait()

	if gotMax := maxActive.Load(); gotMax < 2 {
		t.Fatalf("expected overlapping concurrent downloads, max active = %d", gotMax)
	}
	wantDest := filepath.Join(modelsDir, spec.FileName)
	for i, res := range results {
		if res.err != nil {
			t.Fatalf("worker %d failed: %v", i, res.err)
		}
		if res.path != wantDest {
			t.Fatalf("worker %d path = %q, want %q", i, res.path, wantDest)
		}
	}

	assertModelFile(t, wantDest, wantHash, 0o644)
	assertNoTempLeftovers(t, modelsDir, spec.FileName)
}

func TestDownloadLlamaModelConcurrentOneCanceled(t *testing.T) {
	const chunkSize, chunkCount = 32 * 1024, 16 // 512 KiB total so onProgress triggers at 256 KiB
	payload := bytes.Repeat([]byte("cancel-vs-success-gguf-payload!!"), (chunkSize*chunkCount)/32)
	wantHash := sha256Hex(payload)

	allStarted, markStarted := newStartBarrier(2)
	canceledCh := make(chan struct{})
	var cancelOnce sync.Once

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		markStarted()
		if !waitSignalOrDone(r.Context(), allStarted) {
			return
		}
		streamChunks(w, r, payload, chunkSize, 3*time.Millisecond, 10, canceledCh)
	}))
	defer srv.Close()

	modelsDir := filepath.Join(t.TempDir(), "models")
	spec := LlamaModelSpec{
		Role:        LlamaRoleEmbed,
		ID:          "cancel-test",
		FileName:    "cancel-concurrent.gguf",
		DownloadURL: srv.URL + "/model.gguf",
		SHA256:      wantHash,
	}
	opts := LlamaDownloadOptions{HTTPClient: srv.Client(), AllowTestHTTP: true, AllowedHosts: []string{"127.0.0.1"}}

	cancelCtx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var (
		wg        sync.WaitGroup
		cancelErr error
		okDest    string
		okErr     error
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, cancelErr = downloadLlamaModel(cancelCtx, spec, modelsDir, func(p LlamaDownloadProgress) {
			if p.DownloadedBytes >= 256*1024 {
				cancelOnce.Do(func() {
					cancel()
					close(canceledCh)
				})
			}
		}, opts)
	}()
	go func() {
		defer wg.Done()
		okDest, okErr = downloadLlamaModel(context.Background(), spec, modelsDir, nil, opts)
	}()
	wg.Wait()

	if cancelErr == nil || !errors.Is(cancelErr, context.Canceled) {
		t.Fatalf("expected context.Canceled for canceled download, got %v", cancelErr)
	}
	if okErr != nil {
		t.Fatalf("surviving download failed: %v", okErr)
	}
	wantDest := filepath.Join(modelsDir, spec.FileName)
	if okDest != wantDest {
		t.Fatalf("surviving download path = %q, want %q", okDest, wantDest)
	}

	assertModelFile(t, wantDest, wantHash, 0o644)
	assertNoTempLeftovers(t, modelsDir, spec.FileName)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func newStartBarrier(n int) (<-chan struct{}, func()) {
	var wg sync.WaitGroup
	wg.Add(n)
	ready := make(chan struct{})
	go func() {
		wg.Wait()
		close(ready)
	}()
	return ready, wg.Done
}

func recordMaxConcurrent(active, maxActive *atomic.Int32) {
	cur := active.Add(1)
	for {
		prev := maxActive.Load()
		if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
			return
		}
	}
}

func waitSignalOrDone(ctx context.Context, ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	case <-ctx.Done():
		return false
	case <-time.After(5 * time.Second):
		return true
	}
}

func streamChunks(w http.ResponseWriter, r *http.Request, payload []byte, chunkSize int, delay time.Duration, gateChunk int, gateCh <-chan struct{}) {
	flusher, _ := w.(http.Flusher)
	for chunkIdx, offset := 0, 0; offset < len(payload); chunkIdx, offset = chunkIdx+1, offset+chunkSize {
		if gateCh != nil && chunkIdx == gateChunk && !waitSignalOrDone(r.Context(), gateCh) {
			return
		}
		end := min(offset+chunkSize, len(payload))
		if _, err := w.Write(payload[offset:end]); err != nil {
			return
		}
		if flusher != nil {
			flusher.Flush()
		}
		select {
		case <-time.After(delay):
		case <-r.Context().Done():
			return
		}
	}
}

func assertModelFile(t *testing.T, path, wantHash string, wantPerm os.FileMode) {
	t.Helper()
	gotBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read downloaded model %s: %v", path, err)
	}
	if gotHash := sha256Hex(gotBytes); gotHash != wantHash {
		t.Fatalf("final file sha256 = %s, want %s", gotHash, wantHash)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat downloaded model %s: %v", path, err)
	}
	if perm := info.Mode().Perm(); perm != wantPerm {
		t.Fatalf("final file mode = %o, want %o", perm, wantPerm)
	}
}

func assertNoTempLeftovers(t *testing.T, modelsDir, wantName string) {
	t.Helper()
	entries, err := os.ReadDir(modelsDir)
	if err != nil {
		t.Fatalf("readdir %s: %v", modelsDir, err)
	}
	if len(entries) != 1 || entries[0].Name() != wantName {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("unexpected files in %s: %v (want only [%s])", modelsDir, names, wantName)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Fatalf("leftover temp file found: %s", e.Name())
		}
	}
}
