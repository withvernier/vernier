package rag

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestLlamaHelperProcess acts as a hermetic fake llama-server when invoked with GO_WANT_LLAMA_HELPER=1.
func TestLlamaHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_LLAMA_HELPER") != "1" {
		return
	}
	var args []string
	for i, a := range os.Args {
		if a == "--" {
			args = os.Args[i+1:]
			break
		}
	}
	if logPath := os.Getenv("LLAMA_HELPER_LOG"); logPath != "" {
		if f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
			_, _ = fmt.Fprintf(f, "%d %s\n", os.Getpid(), strings.Join(args, " "))
			_ = f.Close()
		}
	}
	mode := os.Getenv("LLAMA_HELPER_MODE")
	if mode == "crash" {
		_, _ = fmt.Fprintln(os.Stderr, "fatal: bad gguf header")
		os.Exit(2)
	}
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)
	if mode == "hang" {
		<-sigCh
		os.Exit(0)
	}
	host, port, isRerank := "127.0.0.1", "0", false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--host":
			if i+1 < len(args) {
				host, i = args[i+1], i+1
			}
		case "--port":
			if i+1 < len(args) {
				port, i = args[i+1], i+1
			}
		case "--reranking":
			isRerank = true
		}
	}
	if host != "127.0.0.1" || port == "" || port == "0" {
		t.Fatalf("expected loopback host and ephemeral port, got host=%q port=%q", host, port)
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(host, port))
	if err != nil {
		t.Fatalf("listen failed: %v", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	mux.HandleFunc("/v1/embeddings", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input []string `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		data := make([]map[string]any, len(req.Input))
		for i := range req.Input {
			data[i] = map[string]any{"index": i, "embedding": []float32{3, 4, 0}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	})
	mux.HandleFunc("/v1/rerank", func(w http.ResponseWriter, r *http.Request) {
		if !isRerank {
			http.Error(w, "not in rerank mode", http.StatusBadRequest)
			return
		}
		var req struct {
			Documents []string `json:"documents"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		res := make([]map[string]any, len(req.Documents))
		for i := range req.Documents {
			res[i] = map[string]any{"index": i, "relevance_score": float64(i+1) * 0.25}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"results": res})
	})
	srv := &http.Server{Handler: mux}
	go func() {
		<-sigCh
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()
	_ = srv.Serve(ln)
	os.Exit(0)
}

func writeFakeLlamaBin(t *testing.T, dir string) string {
	t.Helper()
	bin := filepath.Join(dir, "llama-server")
	quoted := strings.ReplaceAll(os.Args[0], "'", "'\\''")
	script := fmt.Sprintf("#!/bin/sh\nexec '%s' -test.run=^TestLlamaHelperProcess$ -- \"$@\"\n", quoted)
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake llama-server: %v", err)
	}
	return bin
}

func writeFakeModel(t *testing.T, dir, name string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir models dir: %v", err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("GGUF-fake"), 0o644); err != nil {
		t.Fatalf("write fake model: %v", err)
	}
	return p
}

func readHelperLogLines(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatalf("read helper log: %v", err)
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if strings.TrimSpace(line) != "" {
			out = append(out, line)
		}
	}
	return out
}

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("condition not met within %s", timeout)
}

func TestLlamaDiscoveryAndAvailableWithoutSpawning(t *testing.T) {
	tmp := t.TempDir()
	bin := writeFakeLlamaBin(t, tmp)
	modelsDir := filepath.Join(tmp, "models")
	embedSpec, ok := DefaultLlamaModelSpec(LlamaRoleEmbed)
	if !ok || embedSpec.FileName != "qwen3-embedding-0.6b-q8_0.gguf" {
		t.Fatalf("unexpected embed spec: %+v ok=%v", embedSpec, ok)
	}
	rerankSpec, ok := DefaultLlamaModelSpec(LlamaRoleRerank)
	if !ok || rerankSpec.FileName != "bge-reranker-v2-m3-q8_0.gguf" {
		t.Fatalf("unexpected rerank spec: %+v ok=%v", rerankSpec, ok)
	}

	t.Setenv("VRN_LLAMA_SERVER_BIN", bin)
	t.Setenv("VRN_RAG_MODELS_DIR", modelsDir)
	t.Setenv("VRN_RAG_LLAMA_EMBED_MODEL", "")
	t.Setenv("VRN_RAG_LLAMA_IDLE_TTL", "90s")
	if gotPath, gotSrc := FindLlamaServer(); gotPath != bin || gotSrc != "env" {
		t.Fatalf("FindLlamaServer() = (%q, %q), want (%q, env)", gotPath, gotSrc, bin)
	}
	if got := DefaultModelsDir(); got != modelsDir {
		t.Fatalf("DefaultModelsDir() = %q, want %q", got, modelsDir)
	}
	if got := DefaultLlamaIdleTTLFromEnv(); got != 90*time.Second {
		t.Fatalf("DefaultLlamaIdleTTLFromEnv() = %v, want 90s", got)
	}

	logPath := filepath.Join(tmp, "spawn.log")
	emb := NewLlamaManagedEmbedder(LlamaServerConfig{
		ModelsDir: modelsDir,
		Env:       []string{"GO_WANT_LLAMA_HELPER=1", "LLAMA_HELPER_LOG=" + logPath},
	})
	defer emb.Close()
	if emb.Available(context.Background()) {
		t.Fatal("Available() = true when GGUF model missing, want false")
	}

	modelPath := writeFakeModel(t, modelsDir, embedSpec.FileName)
	if !emb.Available(context.Background()) {
		t.Fatal("Available() = false when binary and model exist, want true")
	}
	st := emb.Status()
	if !st.Available || !st.ModelInstalled || st.Running || st.ModelPath != modelPath || st.BinarySource != "env" {
		t.Fatalf("unexpected status: %+v", st)
	}
	if lines := readHelperLogLines(t, logPath); len(lines) != 0 {
		t.Fatalf("Available/Status spawned llama-server unexpectedly: %v", lines)
	}

	// Missing binary makes Available false.
	t.Setenv("VRN_LLAMA_SERVER_BIN", filepath.Join(tmp, "missing-bin"))
	if emb.Available(context.Background()) {
		t.Fatal("Available() = true when binary missing, want false")
	}
	// Home & PATH discovery + model filename override.
	t.Setenv("VRN_LLAMA_SERVER_BIN", "")
	t.Setenv("HOME", tmp)
	homeBinDir := filepath.Join(tmp, ".vernier", "helpers", "llama")
	if err := os.MkdirAll(homeBinDir, 0o755); err != nil {
		t.Fatal(err)
	}
	homeBin := writeFakeLlamaBin(t, homeBinDir)
	if gotPath, gotSrc := FindLlamaServer(); gotPath != homeBin || gotSrc != "home" {
		t.Fatalf("FindLlamaServer() home = (%q, %q), want (%q, home)", gotPath, gotSrc, homeBin)
	}
	customModel := writeFakeModel(t, modelsDir, "custom-embed.gguf")
	t.Setenv("VRN_RAG_LLAMA_EMBED_MODEL", "custom-embed.gguf")
	if got := ResolveModelPath(modelsDir, LlamaRoleEmbed); got != customModel {
		t.Fatalf("ResolveModelPath override = %q, want %q", got, customModel)
	}
}

func TestLlamaManagedEmbedderLazyReuseIdleUnloadAndRestart(t *testing.T) {
	tmp := t.TempDir()
	bin := writeFakeLlamaBin(t, tmp)
	model := writeFakeModel(t, filepath.Join(tmp, "models"), "qwen3-embedding-0.6b-q8_0.gguf")
	logPath := filepath.Join(tmp, "embed.log")

	emb := NewLlamaManagedEmbedder(LlamaServerConfig{
		BinaryPath:     bin,
		ModelPath:      model,
		StartupTimeout: 5 * time.Second,
		IdleTTL:        180 * time.Millisecond,
		StopTimeout:    2 * time.Second,
		Env:            []string{"GO_WANT_LLAMA_HELPER=1", "LLAMA_HELPER_LOG=" + logPath},
	})
	defer emb.Close()

	if emb.Status().Running {
		t.Fatal("process should not run before first Embed call")
	}
	vecs, err := emb.Embed(context.Background(), []string{"hello", "world"})
	if err != nil {
		t.Fatalf("first Embed failed: %v", err)
	}
	if len(vecs) != 2 || math.Abs(float64(vecs[0][0])-0.6) > 1e-4 || math.Abs(float64(vecs[0][1])-0.8) > 1e-4 {
		t.Fatalf("unexpected normalized vectors: %v", vecs)
	}
	st1 := emb.Status()
	if !st1.Running || st1.PID <= 0 || st1.Port <= 0 {
		t.Fatalf("expected running status after first Embed, got %+v", st1)
	}

	// Second call reuses the warm process.
	if _, err := emb.Embed(context.Background(), []string{"warm"}); err != nil {
		t.Fatalf("second Embed failed: %v", err)
	}
	if st2 := emb.Status(); st2.PID != st1.PID {
		t.Fatalf("expected warm process reuse (pid %d), got pid %d", st1.PID, st2.PID)
	}
	lines := readHelperLogLines(t, logPath)
	if len(lines) != 1 || !strings.Contains(lines[0], "--embeddings --pooling mean") ||
		!strings.Contains(lines[0], "--host 127.0.0.1") || !strings.Contains(lines[0], "--n-gpu-layers 99") ||
		!strings.Contains(lines[0], "--ctx-size 8192 --batch-size 4096 --ubatch-size 4096") {
		t.Fatalf("unexpected spawn log: %v", lines)
	}

	// After IdleTTL expires, process stops automatically.
	waitUntil(t, 2*time.Second, func() bool { return !emb.Status().Running })
	waitUntil(t, 2*time.Second, func() bool { return errors.Is(syscall.Kill(st1.PID, 0), syscall.ESRCH) })

	// Next call lazily restarts a new process.
	if _, err := emb.Embed(context.Background(), []string{"after-idle"}); err != nil {
		t.Fatalf("third Embed after idle failed: %v", err)
	}
	st3 := emb.Status()
	if !st3.Running || st3.PID == st1.PID {
		t.Fatalf("expected fresh restarted process, before=%d after=%+v", st1.PID, st3)
	}
	if lines := readHelperLogLines(t, logPath); len(lines) != 2 {
		t.Fatalf("expected 2 total spawns, got %d (%v)", len(lines), lines)
	}

	if err := emb.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if emb.Status().Running || emb.Available(context.Background()) {
		t.Fatalf("expected stopped/unavailable after Close, got %+v", emb.Status())
	}
	if _, err := emb.Embed(context.Background(), []string{"closed"}); !errors.Is(err, ErrLlamaRuntimeClosed) {
		t.Fatalf("Embed after Close err = %v, want ErrLlamaRuntimeClosed", err)
	}
}

func TestLlamaManagedRerankerLazyStartAndClose(t *testing.T) {
	tmp := t.TempDir()
	bin := writeFakeLlamaBin(t, tmp)
	model := writeFakeModel(t, filepath.Join(tmp, "models"), "bge-reranker-v2-m3-q8_0.gguf")
	logPath := filepath.Join(tmp, "rerank.log")

	rr := NewLlamaManagedReranker(LlamaServerConfig{
		BinaryPath:            bin,
		ModelPath:             model,
		StartupTimeout:        5 * time.Second,
		IdleTTL:               5 * time.Second,
		DisableAuthorityBoost: true,
		StrictErrors:          true,
		CtxSize:               4096,
		BatchSize:             2048,
		UBatchSize:            1024,
		ExtraArgs:             []string{"--ctx-size", "8192", "--batch-size", "4096", "--ubatch-size", "2048"},
		Env:                   []string{"GO_WANT_LLAMA_HELPER=1", "LLAMA_HELPER_LOG=" + logPath},
	})
	defer rr.Close()

	hits := []SearchHit{
		{ChunkID: "c1", Content: "first", Score: 0.9},
		{ChunkID: "c2", Content: "second", Score: 0.5},
		{ChunkID: "c3", Content: "third", Score: 0.1},
	}
	out, err := rr.Rerank(context.Background(), "query", hits, 2)
	if err != nil {
		t.Fatalf("Rerank failed: %v", err)
	}
	if len(out) != 2 || out[0].ChunkID != "c3" || out[1].ChunkID != "c2" || out[0].Score <= out[1].Score {
		t.Fatalf("unexpected reranked hits: %+v", out)
	}
	pid := rr.Status().PID
	if !rr.Status().Running || pid <= 0 {
		t.Fatalf("expected running reranker process, got %+v", rr.Status())
	}
	lines := readHelperLogLines(t, logPath)
	if len(lines) != 1 || !strings.HasSuffix(lines[0], "--ctx-size 4096 --batch-size 2048 --ubatch-size 1024 --reranking --ctx-size 8192 --batch-size 4096 --ubatch-size 2048") {
		t.Fatalf("expected reranking context and batch arguments followed by overrides, got %v", lines)
	}
	if err := rr.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if rr.Status().Running {
		t.Fatal("reranker still reported running after Close")
	}
	waitUntil(t, 2*time.Second, func() bool { return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) })
}

func TestLlamaRuntimeCrashAndTimeoutDegradeCleanly(t *testing.T) {
	tmp := t.TempDir()
	bin := writeFakeLlamaBin(t, tmp)
	model := writeFakeModel(t, filepath.Join(tmp, "models"), "qwen3-embedding-0.6b-q8_0.gguf")

	// Immediate crash during startup.
	crashEmb := NewLlamaManagedEmbedder(LlamaServerConfig{
		BinaryPath:     bin,
		ModelPath:      model,
		StartupTimeout: 5 * time.Second,
		Env:            []string{"GO_WANT_LLAMA_HELPER=1", "LLAMA_HELPER_MODE=crash"},
	})
	defer crashEmb.Close()
	if _, err := crashEmb.Embed(context.Background(), []string{"x"}); !errors.Is(err, ErrLlamaStartup) || !strings.Contains(err.Error(), "bad gguf") {
		t.Fatalf("expected startup crash error with stderr detail, got %v", err)
	}
	if st := crashEmb.Status(); st.Running || st.LastError == "" {
		t.Fatalf("expected not running with LastError set, got %+v", st)
	}

	// Reranker graceful fallback when process crashes and StrictErrors is false.
	var gotStatus RerankStatus
	crashRR := NewLlamaManagedReranker(LlamaServerConfig{
		BinaryPath:     bin,
		ModelPath:      model,
		StartupTimeout: 5 * time.Second,
		OnStatus:       func(s RerankStatus) { gotStatus = s },
		Env:            []string{"GO_WANT_LLAMA_HELPER=1", "LLAMA_HELPER_MODE=crash"},
	})
	defer crashRR.Close()
	hits := []SearchHit{{ChunkID: "a", Content: "alpha"}, {ChunkID: "b", Content: "beta"}}
	out, err := crashRR.Rerank(context.Background(), "q", hits, 1)
	if err != nil || len(out) != 1 || out[0].ChunkID != "a" || !gotStatus.Fallback {
		t.Fatalf("expected graceful RRF fallback, out=%+v err=%v status=%+v", out, err, gotStatus)
	}

	// Startup readiness timeout kills hanging child cleanly.
	logPath := filepath.Join(tmp, "hang.log")
	hangEmb := NewLlamaManagedEmbedder(LlamaServerConfig{
		BinaryPath:     bin,
		ModelPath:      model,
		StartupTimeout: 150 * time.Millisecond,
		StopTimeout:    300 * time.Millisecond,
		Env:            []string{"GO_WANT_LLAMA_HELPER=1", "LLAMA_HELPER_MODE=hang", "LLAMA_HELPER_LOG=" + logPath},
	})
	defer hangEmb.Close()
	if _, err := hangEmb.Embed(context.Background(), []string{"x"}); err == nil || !strings.Contains(err.Error(), "timeout") {
		t.Fatalf("expected readiness timeout error, got %v", err)
	}
	if hangEmb.Status().Running {
		t.Fatal("hanging child should be terminated after readiness timeout")
	}
}

func TestDownloadLlamaModelSecurityAndAtomicSHA256(t *testing.T) {
	modelsDir := t.TempDir()
	ctx := context.Background()

	// Reject plain HTTP, non-allowlisted hosts, and path traversal filenames.
	badSpecs := []LlamaModelSpec{
		{FileName: "m.gguf", DownloadURL: "http://huggingface.co/a/b.gguf"},
		{FileName: "m.gguf", DownloadURL: "https://evil.example/a/b.gguf"},
		{FileName: "../escape.gguf", DownloadURL: "https://huggingface.co/a/b.gguf"},
	}
	for _, spec := range badSpecs {
		if _, err := DownloadLlamaModel(ctx, spec, modelsDir, nil); !errors.Is(err, ErrLlamaDownloadBlocked) {
			t.Fatalf("DownloadLlamaModel(%+v) err = %v, want ErrLlamaDownloadBlocked", spec, err)
		}
	}
	for _, tc := range []struct {
		ip      string
		blocked bool
	}{
		{"127.0.0.1", true}, {"10.1.2.3", true}, {"192.168.1.1", true},
		{"169.254.169.254", true}, {"100.64.0.5", true}, {"::1", true}, {"fc00::1", true},
		{"1.1.1.1", false}, {"2606:4700:4700::1111", false},
	} {
		if got := isBlockedDownloadIP(net.ParseIP(tc.ip)); got != tc.blocked {
			t.Fatalf("isBlockedDownloadIP(%s) = %v, want %v", tc.ip, got, tc.blocked)
		}
	}

	payload := []byte("synthetic-gguf-model-payload-for-sha256-test")
	sum := sha256.Sum256(payload)
	wantHash := hex.EncodeToString(sum[:])

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok.gguf":
			_, _ = w.Write(payload)
		case "/redir-evil":
			http.Redirect(w, r, "https://evil.example/model.gguf", http.StatusFound)
		case "/redir-http":
			http.Redirect(w, r, "http://127.0.0.1/ok.gguf", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	testOpts := LlamaDownloadOptions{HTTPClient: srv.Client(), AllowedHosts: []string{"127.0.0.1"}}

	// Redirect SSRF to non-allowlisted host or downgrade to HTTP must be blocked.
	for _, path := range []string{"/redir-evil", "/redir-http"} {
		spec := LlamaModelSpec{FileName: "redir.gguf", DownloadURL: srv.URL + path}
		if _, err := downloadLlamaModel(ctx, spec, modelsDir, nil, testOpts); !errors.Is(err, ErrLlamaDownloadBlocked) {
			t.Fatalf("redirect %s err = %v, want ErrLlamaDownloadBlocked", path, err)
		}
	}

	// SHA-256 mismatch fails and cleans up .tmp and target.
	badHashSpec := LlamaModelSpec{FileName: "bad.gguf", DownloadURL: srv.URL + "/ok.gguf", SHA256: strings.Repeat("0", 64)}
	if _, err := downloadLlamaModel(ctx, badHashSpec, modelsDir, nil, testOpts); !errors.Is(err, ErrLlamaChecksumMismatch) {
		t.Fatalf("checksum mismatch err = %v, want ErrLlamaChecksumMismatch", err)
	}
	if entries, _ := os.ReadDir(modelsDir); len(entries) != 0 {
		t.Fatalf("expected zero files after checksum mismatch, found %d", len(entries))
	}

	// Matching SHA-256 succeeds atomically with progress callback and no .tmp leftover.
	var lastProg LlamaDownloadProgress
	okSpec := LlamaModelSpec{FileName: "good.gguf", DownloadURL: srv.URL + "/ok.gguf", SHA256: wantHash}
	dest, err := downloadLlamaModel(ctx, okSpec, modelsDir, func(p LlamaDownloadProgress) { lastProg = p }, testOpts)
	if err != nil {
		t.Fatalf("valid download failed: %v", err)
	}
	gotBytes, err := os.ReadFile(dest)
	if err != nil || string(gotBytes) != string(payload) {
		t.Fatalf("downloaded content mismatch: err=%v len=%d", err, len(gotBytes))
	}
	if lastProg.DownloadedBytes != int64(len(payload)) {
		t.Fatalf("unexpected progress: %+v", lastProg)
	}
	entries, _ := os.ReadDir(modelsDir)
	if len(entries) != 1 || entries[0].Name() != "good.gguf" {
		t.Fatalf("unexpected files in modelsDir: %v", entries)
	}

	// Canceled context cleans up cleanly.
	cCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := downloadLlamaModel(cCtx, LlamaModelSpec{FileName: "canceled.gguf", DownloadURL: srv.URL + "/ok.gguf"}, modelsDir, nil, testOpts); err == nil {
		t.Fatal("expected error for canceled context")
	}
	if entries, _ := os.ReadDir(modelsDir); len(entries) != 1 {
		t.Fatalf("expected no leftover files after cancel, found %d", len(entries))
	}
}

func TestFindLlamaServerRuntimeCacheAndPriority(t *testing.T) {
	tmp := t.TempDir()
	pathDir := filepath.Join(tmp, "path-bin")
	if err := os.MkdirAll(pathDir, 0o755); err != nil {
		t.Fatal(err)
	}
	pathBin := writeFakeLlamaBin(t, pathDir)

	t.Setenv("HOME", tmp)
	t.Setenv("VRN_LLAMA_SERVER_BIN", "")
	t.Setenv("VRN_LLAMA_CACHE_DIR", "")
	t.Setenv("PATH", pathDir)

	// 1. Without home/runtime binaries, PATH is used.
	if gotPath, gotSrc := FindLlamaServer(); gotPath != pathBin || gotSrc != "path" {
		t.Fatalf("FindLlamaServer() path = (%q, %q), want (%q, path)", gotPath, gotSrc, pathBin)
	}

	// 2. Cached portable runtime under ~/.vernier/runtime/llama-* overrides PATH
	// and selects the highest version using natural numeric ordering while ignoring non-executables.
	runtimeRoot := filepath.Join(tmp, ".vernier", "runtime")
	oldDir := filepath.Join(runtimeRoot, "llama-b9000-macos-arm64")
	newDir := filepath.Join(runtimeRoot, "llama-b13050-macos-arm64")
	nonExecDir := filepath.Join(runtimeRoot, "llama-b99999-macos-arm64")
	for _, d := range []string{oldDir, newDir, nonExecDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFakeLlamaBin(t, oldDir)
	newRuntimeBin := writeFakeLlamaBin(t, newDir)
	if err := os.WriteFile(filepath.Join(nonExecDir, "llama-server"), []byte("not-exec"), 0o644); err != nil {
		t.Fatal(err)
	}
	if gotPath, gotSrc := FindLlamaServer(); gotPath != newRuntimeBin || gotSrc != "runtime" {
		t.Fatalf("FindLlamaServer() runtime = (%q, %q), want (%q, runtime)", gotPath, gotSrc, newRuntimeBin)
	}

	// 3. VRN_LLAMA_CACHE_DIR overrides default ~/.vernier/runtime location.
	customCache := filepath.Join(tmp, "custom-runtime")
	customDir := filepath.Join(customCache, "llama-b14000-macos-arm64")
	if err := os.MkdirAll(customDir, 0o755); err != nil {
		t.Fatal(err)
	}
	customBin := writeFakeLlamaBin(t, customDir)
	t.Setenv("VRN_LLAMA_CACHE_DIR", customCache)
	if gotPath, gotSrc := FindLlamaServer(); gotPath != customBin || gotSrc != "runtime" {
		t.Fatalf("FindLlamaServer() custom runtime = (%q, %q), want (%q, runtime)", gotPath, gotSrc, customBin)
	}

	// 4. ~/.vernier/helpers/llama/llama-server takes precedence over runtime cache.
	homeDir := filepath.Join(tmp, ".vernier", "helpers", "llama")
	if err := os.MkdirAll(homeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	homeBin := writeFakeLlamaBin(t, homeDir)
	if gotPath, gotSrc := FindLlamaServer(); gotPath != homeBin || gotSrc != "home" {
		t.Fatalf("FindLlamaServer() home = (%q, %q), want (%q, home)", gotPath, gotSrc, homeBin)
	}

	// 5. Explicit VRN_LLAMA_SERVER_BIN takes highest precedence.
	envDir := filepath.Join(tmp, "env-bin")
	if err := os.MkdirAll(envDir, 0o755); err != nil {
		t.Fatal(err)
	}
	envBin := writeFakeLlamaBin(t, envDir)
	t.Setenv("VRN_LLAMA_SERVER_BIN", envBin)
	if gotPath, gotSrc := FindLlamaServer(); gotPath != envBin || gotSrc != "env" {
		t.Fatalf("FindLlamaServer() env = (%q, %q), want (%q, env)", gotPath, gotSrc, envBin)
	}
}

func TestValidateDownloadURLAllowlist(t *testing.T) {
	for _, raw := range []string{
		"https://huggingface.co/Qwen/m.gguf",
		"https://hf.co/Qwen/m.gguf",
		"https://us.aws.cdn.hf.co/xet-bridge-us/model.gguf",
		"https://cas-bridge.xethub.hf.co/model.gguf",
		"https://cdn-lfs-us-1.hf.co/model.gguf",
	} {
		if err := validateDownloadURL(raw, false, nil); err != nil {
			t.Fatalf("expected allowed %q, got %v", raw, err)
		}
	}
	for _, raw := range []string{"https://evil-hf.co/m.gguf", "https://hf.co.evil.example/m.gguf", "https://not-huggingface.co/m.gguf", "http://us.aws.cdn.hf.co/m.gguf"} {
		if err := validateDownloadURL(raw, false, nil); !errors.Is(err, ErrLlamaDownloadBlocked) {
			t.Fatalf("expected ErrLlamaDownloadBlocked for %q, got %v", raw, err)
		}
	}
}
