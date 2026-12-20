package search_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

	"vernier/internal/desk/knowledge"
	"vernier/internal/rag"
)

// TestDeskLlamaHelperProcess acts as a hermetic fake llama-server when invoked with GO_WANT_DESK_LLAMA_HELPER=1.
func TestDeskLlamaHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_DESK_LLAMA_HELPER") != "1" {
		return
	}
	var args []string
	for i, a := range os.Args {
		if a == "--" {
			args = os.Args[i+1:]
			break
		}
	}
	if logPath := os.Getenv("DESK_LLAMA_HELPER_LOG"); logPath != "" {
		if f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
			_, _ = fmt.Fprintf(f, "%d %s\n", os.Getpid(), strings.Join(args, " "))
			_ = f.Close()
		}
	}
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)
	host, port := "127.0.0.1", "0"
	for i := 0; i < len(args); i++ {
		if args[i] == "--host" && i+1 < len(args) {
			host, i = args[i+1], i+1
		} else if args[i] == "--port" && i+1 < len(args) {
			port, i = args[i+1], i+1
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
			data[i] = map[string]any{"index": i, "embedding": []float32{1, 0, 0}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	})
	srv := &http.Server{Handler: mux}
	go func() {
		<-sigCh
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()
	_ = srv.Serve(ln)
	os.Exit(0)
}

func writeFakeDeskLlamaBin(t *testing.T, dir, logPath string) string {
	t.Helper()
	bin := filepath.Join(dir, "llama-server")
	quotedExe := strings.ReplaceAll(os.Args[0], "'", "'\\''")
	quotedLog := strings.ReplaceAll(logPath, "'", "'\\''")
	script := fmt.Sprintf("#!/bin/sh\nexport GO_WANT_DESK_LLAMA_HELPER=1\nexport DESK_LLAMA_HELPER_LOG='%s'\nexec '%s' -test.run=^TestDeskLlamaHelperProcess$ -- \"$@\"\n", quotedLog, quotedExe)
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake llama-server: %v", err)
	}
	return bin
}

func writeFakeDeskGGUF(t *testing.T, modelsDir, fileName string) string {
	t.Helper()
	if err := os.MkdirAll(modelsDir, 0o755); err != nil {
		t.Fatalf("mkdir modelsDir: %v", err)
	}
	p := filepath.Join(modelsDir, fileName)
	if err := os.WriteFile(p, []byte("GGUF-fake-model"), 0o644); err != nil {
		t.Fatalf("write fake model: %v", err)
	}
	return p
}

func isolateRAGEnv(t *testing.T) (binDir, modelsDir, logPath string) {
	t.Helper()
	binDir, modelsDir = t.TempDir(), t.TempDir()
	logPath = filepath.Join(t.TempDir(), "spawn.log")
	for _, k := range []string{
		"VRN_RAG_EMBED_PROVIDER", "VRN_EMBED_PROVIDER",
		"VRN_RAG_EMBED_URL", "VRN_EMBED_URL", "OLLAMA_HOST",
		"VRN_RAG_EMBED_MODEL", "VRN_EMBED_MODEL",
		"VRN_RAG_EMBED_API_KEY", "VRN_EMBED_KEY", "OPENAI_API_KEY",
		"VRN_RAG_RERANK_PROVIDER", "VRN_RERANK_PROVIDER",
		"VRN_RAG_RERANK_URL", "VRN_RERANK_URL",
		"VRN_RAG_RERANK_MODEL", "VRN_RERANK_MODEL",
		"VRN_RAG_LLAMA_EMBED_MODEL", "VRN_RAG_LLAMA_RERANK_MODEL",
		"VRN_RAG_LLAMA_IDLE_TTL", "VRN_LLAMA_SERVER_BIN",
	} {
		t.Setenv(k, "")
	}
	t.Setenv("VRN_RAG_MODELS_DIR", modelsDir)
	return binDir, modelsDir, logPath
}

func TestRAGProviderAutoResolutionPriority(t *testing.T) {
	binDir, modelsDir, logPath := isolateRAGEnv(t)
	bin := writeFakeDeskLlamaBin(t, binDir, logPath)
	embedSpec, _ := rag.DefaultLlamaModelSpec(rag.LlamaRoleEmbed)
	rerankSpec, _ := rag.DefaultLlamaModelSpec(rag.LlamaRoleRerank)

	app := &App{}
	t.Cleanup(app.retrieval.Close)

	// 1. Binary present but GGUF missing -> auto falls back to ollama.
	t.Setenv("VRN_LLAMA_SERVER_BIN", bin)
	if emb := app.retrieval.RAG(app.db).Embedder(); emb == nil || emb.Provider() != "ollama" {
		t.Fatalf("expected ollama fallback when GGUF missing, got %v", emb)
	}
	if rer := app.retrieval.RAG(app.db).Reranker(); rer != nil {
		t.Fatalf("expected nil reranker when rerank GGUF missing, got %v", rer)
	}

	// 2. Binary + embed GGUF present -> auto selects cached LlamaManagedEmbedder.
	writeFakeDeskGGUF(t, modelsDir, embedSpec.FileName)
	emb1 := app.retrieval.RAG(app.db).Embedder()
	emb2 := app.retrieval.RAG(app.db).Embedder()
	if emb1 == nil || emb1.Provider() != "llama" {
		t.Fatalf("expected auto llama embedder, got %v", emb1)
	}
	if emb1 != emb2 {
		t.Fatalf("expected cached LlamaManagedEmbedder pointer reuse across calls")
	}

	// 3. Binary + rerank GGUF present -> auto selects cached LlamaManagedReranker.
	writeFakeDeskGGUF(t, modelsDir, rerankSpec.FileName)
	rer1 := app.retrieval.RAG(app.db).Reranker()
	rer2 := app.retrieval.RAG(app.db).Reranker()
	if _, ok := rer1.(*rag.LlamaManagedReranker); !ok || rer1 != rer2 {
		t.Fatalf("expected cached auto *rag.LlamaManagedReranker, got %T / %T", rer1, rer2)
	}

	// 4. Explicit VRN_RAG_EMBED_URL keeps Ollama/URL behavior under auto.
	t.Setenv("VRN_RAG_EMBED_URL", "http://127.0.0.1:11434")
	if emb := app.retrieval.RAG(app.db).Embedder(); emb == nil || emb.Provider() != "ollama" {
		t.Fatalf("expected ollama when VRN_RAG_EMBED_URL is set, got %v", emb)
	}
	t.Setenv("VRN_RAG_EMBED_URL", "")

	// 5. Explicit provider overrides: none, openai, ollama, rerank none & URL.
	t.Setenv("VRN_RAG_EMBED_PROVIDER", "none")
	if emb := app.retrieval.RAG(app.db).Embedder(); emb != nil {
		t.Fatalf("expected nil embedder for provider=none, got %v", emb)
	}
	t.Setenv("VRN_RAG_EMBED_PROVIDER", "openai")
	if emb := app.retrieval.RAG(app.db).Embedder(); emb == nil || emb.Provider() != "openai" {
		t.Fatalf("expected openai embedder, got %v", emb)
	}
	t.Setenv("VRN_RAG_EMBED_PROVIDER", "ollama")
	if emb := app.retrieval.RAG(app.db).Embedder(); emb == nil || emb.Provider() != "ollama" {
		t.Fatalf("expected ollama embedder, got %v", emb)
	}
	t.Setenv("VRN_RAG_RERANK_PROVIDER", "none")
	if rer := app.retrieval.RAG(app.db).Reranker(); rer != nil {
		t.Fatalf("expected nil reranker for provider=none, got %v", rer)
	}
	t.Setenv("VRN_RAG_RERANK_PROVIDER", "")
	t.Setenv("VRN_RAG_RERANK_URL", "http://127.0.0.1:8081")
	if rer, ok := app.retrieval.RAG(app.db).Reranker().(*rag.LlamaReranker); !ok || rer == nil {
		t.Fatalf("expected URL-backed *rag.LlamaReranker, got %T", app.retrieval.RAG(app.db).Reranker())
	}

	// Verify nothing spawned llama-server during discovery/resolution.
	if _, err := os.Stat(logPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected zero llama-server spawns during resolution, log stat err=%v", err)
	}
}

func TestRAGSourcesRuntimeStatusWithoutSpawn(t *testing.T) {
	binDir, modelsDir, logPath := isolateRAGEnv(t)
	bin := writeFakeDeskLlamaBin(t, binDir, logPath)
	embedSpec, _ := rag.DefaultLlamaModelSpec(rag.LlamaRoleEmbed)
	writeFakeDeskGGUF(t, modelsDir, embedSpec.FileName)
	t.Setenv("VRN_LLAMA_SERVER_BIN", bin)
	t.Setenv("VRN_RAG_LLAMA_IDLE_TTL", "180s")

	f := setupRAGFixture(t)
	f.app.SetRAGEmbedder(nil) // allow auto-resolution to pick local llama-server
	t.Cleanup(f.app.retrieval.Close)

	rec := f.do(t, http.MethodGet, "/api/rag/sources", "agent", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/rag/sources: got %d (%s)", rec.Code, rec.Body.String())
	}
	var resp struct {
		Sources  []testRAGSourceDTO `json:"sources"`
		Embedder struct {
			Provider  string `json:"provider"`
			Model     string `json:"model"`
			Available bool   `json:"available"`
			Mode      string `json:"mode"`
		} `json:"embedder"`
		Runtime knowledge.RuntimeStatus `json:"runtime"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Embedder.Provider != "llama" || !resp.Embedder.Available || resp.Embedder.Mode != "hybrid" {
		t.Fatalf("unexpected embedder status: %+v", resp.Embedder)
	}
	if !resp.Runtime.LlamaBinaryFound || resp.Runtime.LlamaBinarySource != "env" || resp.Runtime.ModelsDir != modelsDir || resp.Runtime.IdleTTLSeconds != 180 {
		t.Fatalf("unexpected runtime metadata: %+v", resp.Runtime)
	}
	if !resp.Runtime.EmbedModel.Installed || resp.Runtime.EmbedModel.Running || resp.Runtime.EmbedModel.ID != embedSpec.ID || resp.Runtime.EmbedModel.SizeMB != embedSpec.SizeMB {
		t.Fatalf("unexpected embed_model status: %+v", resp.Runtime.EmbedModel)
	}
	if resp.Runtime.RerankModel.Installed || resp.Runtime.RerankModel.Running {
		t.Fatalf("expected rerank_model not installed and not running, got %+v", resp.Runtime.RerankModel)
	}
	if _, err := os.Stat(logPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("GET /api/rag/sources must NOT spawn llama-server, log stat err=%v", err)
	}
}

func TestRAGPullModelACLAndActivation(t *testing.T) {
	binDir, _, logPath := isolateRAGEnv(t)
	bin := writeFakeDeskLlamaBin(t, binDir, logPath)
	t.Setenv("VRN_LLAMA_SERVER_BIN", bin)

	f := setupRAGFixture(t)
	f.app.SetRAGEmbedder(nil)
	t.Cleanup(f.app.retrieval.Close)

	var pulledRoles []string
	f.app.retrieval.RAG(f.app.db).SetModelPullFunc(func(_ context.Context, spec rag.LlamaModelSpec, dir string, _ func(rag.LlamaDownloadProgress)) (string, error) {
		pulledRoles = append(pulledRoles, spec.Role)
		return writeFakeDeskGGUF(t, dir, spec.FileName), nil
	})

	// 1. Agent MUST receive 403 on POST /api/rag/models/pull.
	rec := f.do(t, http.MethodPost, "/api/rag/models/pull", "agent", map[string]any{"role": "embed"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("agent POST /api/rag/models/pull: got %d, want 403 (%s)", rec.Code, rec.Body.String())
	}
	if len(pulledRoles) != 0 {
		t.Fatalf("pull hook must not run for forbidden agent")
	}

	// 2. Operator invalid role returns 400.
	rec = f.do(t, http.MethodPost, "/api/rag/models/pull", "operator", map[string]any{"role": "invalid"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid role: got %d, want 400 (%s)", rec.Code, rec.Body.String())
	}

	// 3. Operator pulls embed model (default role when empty body) -> activates llama immediately.
	rec = f.do(t, http.MethodPost, "/api/rag/models/pull", "operator", map[string]any{})
	if rec.Code != http.StatusOK {
		t.Fatalf("operator pull embed: got %d (%s)", rec.Code, rec.Body.String())
	}
	var pullResp struct {
		Role     string                  `json:"role"`
		Runtime  knowledge.RuntimeStatus `json:"runtime"`
		Embedder struct {
			Provider  string `json:"provider"`
			Available bool   `json:"available"`
			Mode      string `json:"mode"`
		} `json:"embedder"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &pullResp); err != nil {
		t.Fatalf("decode pull response: %v", err)
	}
	if pullResp.Role != "embed" || !pullResp.Runtime.EmbedModel.Installed || pullResp.Embedder.Provider != "llama" || !pullResp.Embedder.Available || pullResp.Embedder.Mode != "hybrid" {
		t.Fatalf("unexpected pull embed response: %+v", pullResp)
	}

	// 4. Operator pulls rerank model -> reranker activates immediately.
	rec = f.do(t, http.MethodPost, "/api/rag/models/pull", "operator", map[string]any{"role": "rerank"})
	if rec.Code != http.StatusOK {
		t.Fatalf("operator pull rerank: got %d (%s)", rec.Code, rec.Body.String())
	}
	if rer, ok := f.app.retrieval.RAG(f.app.db).Reranker().(*rag.LlamaManagedReranker); !ok || rer == nil {
		t.Fatalf("expected auto *rag.LlamaManagedReranker after pull, got %T", f.app.retrieval.RAG(f.app.db).Reranker())
	}
}

func TestRAGAppCloseShutsDownManagedLlamaProcess(t *testing.T) {
	binDir, modelsDir, logPath := isolateRAGEnv(t)
	bin := writeFakeDeskLlamaBin(t, binDir, logPath)
	embedSpec, _ := rag.DefaultLlamaModelSpec(rag.LlamaRoleEmbed)
	writeFakeDeskGGUF(t, modelsDir, embedSpec.FileName)
	t.Setenv("VRN_LLAMA_SERVER_BIN", bin)
	t.Setenv("VRN_RAG_LLAMA_IDLE_TTL", "2m")

	app := &App{}
	emb, ok := app.retrieval.RAG(app.db).Embedder().(*rag.LlamaManagedEmbedder)
	if !ok || emb == nil {
		t.Fatalf("expected *rag.LlamaManagedEmbedder, got %T", app.retrieval.RAG(app.db).Embedder())
	}
	vecs, err := emb.Embed(t.Context(), []string{"hello vernier"})
	if err != nil || len(vecs) != 1 {
		t.Fatalf("Embed failed: vecs=%v err=%v", vecs, err)
	}
	st := emb.Status()
	if !st.Running || st.PID <= 0 {
		t.Fatalf("expected running llama-server after Embed, got %+v", st)
	}
	pid := st.PID

	// App.Close() must terminate child llama-server process and release the app service.
	app.Close()

	if emb.Status().Running {
		t.Fatalf("expected llama-server stopped after App.Close()")
	}
	stillRegistered := app.retrieval.HasRAG()
	if stillRegistered {
		t.Fatalf("expected RAG service released after App.Close()")
	}

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("orphan llama-server process pid=%d still alive after App.Close()", pid)
}

func setRAGRuntimeProfile(t *testing.T, yaml string) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	configDir := filepath.Join(home, ".vernier")
	if err := os.Mkdir(configDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "runtime.yaml"), []byte(yaml), 0600); err != nil {
		t.Fatal(err)
	}
	return home
}

func TestRAGManagedLlamaUsesRuntimeStartupTimeout(t *testing.T) {
	_, modelsDir, _ := isolateRAGEnv(t)
	home := setRAGRuntimeProfile(t, "integrations:\n  llama_startup_timeout: 1s\n")
	bin := filepath.Join(home, "llama-server")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexec /bin/sleep 8\n"), 0700); err != nil {
		t.Fatal(err)
	}
	spec, _ := rag.DefaultLlamaModelSpec(rag.LlamaRoleEmbed)
	writeFakeDeskGGUF(t, modelsDir, spec.FileName)
	t.Setenv("VRN_LLAMA_SERVER_BIN", bin)
	t.Setenv("VRN_RAG_EMBED_PROVIDER", "llama")
	app := &App{}
	t.Cleanup(app.Close)
	embedder := app.retrieval.RAG(app.db).Embedder()
	if embedder == nil {
		t.Fatal("configured model is unavailable")
	}
	start := time.Now()
	_, err := embedder.Embed(t.Context(), []string{"test"})
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 7*time.Second {
		t.Fatalf("expected the configured startup deadline, got %v after %v", err, time.Since(start))
	}
}

func TestRAGReindexAppliesRuntimeFileAndPDFLimits(t *testing.T) {
	setRAGRuntimeProfile(t, "integrations:\n  max_file_bytes: 32\n  pdf_timeout: 1s\n")
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "pdftotext"), []byte("#!/bin/sh\nexec /bin/sleep 6\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	f := setupRAGFixture(t)
	source := t.TempDir()
	for name, content := range map[string]string{
		"keep.md":  "# Local fixture",
		"large.md": strings.Repeat("x", 33),
		"slow.pdf": "%PDF-fixture",
	} {
		if err := os.WriteFile(filepath.Join(source, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	rec := f.do(t, http.MethodPost, "/api/rag/sources", "operator", map[string]any{
		"source_key": "runtime-profile", "title": "Fixtures", "root_path": source, "authority": 1, "trust": "trusted",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("mount source: got %d: %s", rec.Code, rec.Body.String())
	}
	rec = f.do(t, http.MethodPost, "/api/rag/reindex", "operator", map[string]any{"source_key": "runtime-profile"})
	if rec.Code != http.StatusOK {
		t.Fatalf("reindex with bounded PDF: got %d: %s", rec.Code, rec.Body.String())
	}
	var result knowledge.RAGReindexResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.IndexedDocs != 1 || result.SkippedTooLarge != 1 || result.SkippedPDFTimeout != 1 {
		t.Fatalf("expected one indexed doc and two distinct skip reasons, got %+v", result)
	}
}

func TestRAGBatchUsesRuntimeTimeout(t *testing.T) {
	isolateRAGEnv(t)
	setRAGRuntimeProfile(t, "integrations:\n  embed_timeout: 1s\n")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
			_, _ = w.Write([]byte(`{"embeddings":[[1,2]]}`))
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("VRN_RAG_EMBED_PROVIDER", "ollama")
	t.Setenv("VRN_RAG_EMBED_URL", srv.URL)
	app := &App{}
	t.Cleanup(app.Close)
	embedder := app.retrieval.RAG(app.db).Embedder()
	if embedder == nil {
		t.Fatal("configured Ollama embedder is unavailable")
	}
	start := time.Now()
	_, err := embedder.Embed(t.Context(), []string{"test"})
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 8*time.Second {
		t.Fatalf("expected the configured embedding deadline, got %v after %v", err, time.Since(start))
	}
}
