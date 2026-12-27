package rag

import "vernier/internal/runtimeconfig"

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	LlamaRoleEmbed, LlamaRoleRerank                                          = "embed", "rerank"
	DefaultLlamaStartupTimeout, DefaultLlamaIdleTTL, DefaultLlamaStopTimeout = 30 * time.Second, 5 * time.Minute, 5 * time.Second
	DefaultLlamaGPULayers                                                    = 99
	DefaultLlamaCtxSize                                                      = 8192
	DefaultLlamaBatchSize                                                    = 4096
	DefaultLlamaUBatchSize                                                   = 4096
)

var (
	ErrLlamaBinaryNotFound, ErrLlamaModelNotFound, ErrLlamaRuntimeClosed = errors.New("rag: llama-server binary not found"), errors.New("rag: gguf model file not found"), errors.New("rag: llama runtime is closed")
	ErrLlamaDownloadBlocked, ErrLlamaChecksumMismatch                    = errors.New("rag: model download blocked by security policy"), errors.New("rag: downloaded model sha256 mismatch")
	ErrLlamaStartup                                                      = errors.New("rag: llama-server startup failed")
	downloadCGNATPrefix                                                  = netip.MustParsePrefix("100.64.0.0/10")
	llamaDefaultCatalog                                                  = []LlamaModelSpec{
		{Role: LlamaRoleEmbed, ID: "qwen3-embedding-0.6b", FileName: "qwen3-embedding-0.6b-q8_0.gguf", DownloadURL: "https://huggingface.co/Qwen/Qwen3-Embedding-0.6B-GGUF/resolve/main/Qwen3-Embedding-0.6B-Q8_0.gguf", SizeMB: 640},
		{Role: LlamaRoleRerank, ID: "bge-reranker-v2-m3", FileName: "bge-reranker-v2-m3-q8_0.gguf", DownloadURL: "https://huggingface.co/gpustack/bge-reranker-v2-m3-GGUF/resolve/main/bge-reranker-v2-m3-Q8_0.gguf", SizeMB: 610},
	}
	_ Embedder = (*LlamaManagedEmbedder)(nil)
	_ Reranker = (*LlamaManagedReranker)(nil)
)

// LlamaModelSpec describes a curated local GGUF model for llama-server.
type LlamaModelSpec struct {
	Role        string `json:"role"`
	ID          string `json:"id"`
	FileName    string `json:"file_name"`
	DownloadURL string `json:"download_url"`
	SHA256      string `json:"sha256,omitempty"`
	SizeMB      int    `json:"size_mb"`
}

// DefaultLlamaModelSpec and DefaultLlamaIdleTTLFromEnv expose catalog and env defaults.
func DefaultLlamaModelSpec(role string) (LlamaModelSpec, bool) {
	for _, s := range llamaDefaultCatalog {
		if s.Role == strings.ToLower(strings.TrimSpace(role)) {
			return s, true
		}
	}
	return LlamaModelSpec{}, false
}
// DefaultLlamaIdleTTLFromConfig resolves idle TTL from runtimeconfig.RAG with DefaultLlamaIdleTTL fallback.
func DefaultLlamaIdleTTLFromConfig(cfg runtimeconfig.RAG) time.Duration {
	if cfg.LlamaIdleTTL > 0 {
		return cfg.LlamaIdleTTL
	}
	return DefaultLlamaIdleTTL
}
func DefaultLlamaIdleTTLFromEnv() time.Duration { return DefaultLlamaIdleTTLFromConfig(loadRAGConfig()) }

// LlamaServerConfig, LlamaRuntimeStatus, and LlamaServerProcess manage on-demand llama-server instances.
type (
	LlamaServerConfig struct {
		Role, BinaryPath, BinarySource, ModelsDir, ModelPath, ModelID string
		GPULayers, MaxCandidates                                      int
		BatchSize                                                     int // Overrides both the server batch size and the embedding HTTP batch size.
		CtxSize, UBatchSize                                           int
		StartupTimeout, IdleTTL, StopTimeout, RequestTimeout          time.Duration
		DisableAuthorityBoost, StrictErrors                           bool
		OnStatus                                                      RerankStatusFunc
		ExtraArgs, Env                                                []string
		HTTPClient                                                    *http.Client
		RAGConfig                                                     *runtimeconfig.RAG
	}
	LlamaRuntimeStatus struct {
		Role           string `json:"role"`
		BinaryPath     string `json:"binary_path,omitempty"`
		BinarySource   string `json:"binary_source,omitempty"`
		ModelID        string `json:"model_id,omitempty"`
		ModelPath      string `json:"model_path,omitempty"`
		ModelInstalled bool   `json:"model_installed"`
		Available      bool   `json:"available"`
		Running        bool   `json:"running"`
		PID            int    `json:"pid,omitempty"`
		Port           int    `json:"port,omitempty"`
		IdleTTLSeconds int    `json:"idle_ttl_seconds"`
		LastError      string `json:"last_error,omitempty"`
	}
	runningLlamaProc struct {
		cmd       *exec.Cmd
		pid, port int
		url       string
		done      chan struct{}
		err       error
		stderr    *boundedBuffer
	}
	LlamaServerProcess struct {
		cfg         LlamaServerConfig
		lifeCtx     context.Context
		lifeCancel  context.CancelFunc
		startMu, mu sync.Mutex
		closed      bool
		proc        *runningLlamaProc
		inFlight    int
		idleTimer   *time.Timer
		lastErr     string
	}
)

// NewLlamaServerProcess constructs a lazy process supervisor without starting llama-server.
func NewLlamaServerProcess(cfg LlamaServerConfig) *LlamaServerProcess {
	cfg.Role, cfg.HTTPClient = cmp.Or(strings.ToLower(strings.TrimSpace(cfg.Role)), LlamaRoleEmbed), cmp.Or(cfg.HTTPClient, &http.Client{})
	lifeCtx, lifeCancel := context.WithCancel(context.Background())
	return &LlamaServerProcess{cfg: cfg, lifeCtx: lifeCtx, lifeCancel: lifeCancel}
}

func (p *LlamaServerProcess) Provider() string                 { return "llama" }
func (p *LlamaServerProcess) Model() string                    { _, _, m := p.resolvePaths(); return p.modelID(m) }
func (p *LlamaServerProcess) Available(_ context.Context) bool { return p.Status().Available }

// Status returns a snapshot of binary/model discovery and child process state.
func (p *LlamaServerProcess) Status() LlamaRuntimeStatus {
	bin, src, model := p.resolvePaths()
	ttl := p.effectiveIdleTTL()
	p.mu.Lock()
	closed, proc, lastErr := p.closed, p.proc, p.lastErr
	p.mu.Unlock()
	st := LlamaRuntimeStatus{Role: p.cfg.Role, BinaryPath: bin, BinarySource: src, ModelID: p.modelID(model), ModelPath: model, ModelInstalled: model != "", Available: !closed && bin != "" && model != "", IdleTTLSeconds: int(ttl.Seconds()), LastError: lastErr}
	if proc != nil && !proc.exited() {
		st.Running, st.PID, st.Port = true, proc.pid, proc.port
	}
	return st
}

// Close idempotently cancels startup, stops the idle timer, and terminates the child process group.
func (p *LlamaServerProcess) Close() error {
	p.mu.Lock()
	p.closed = true
	p.stopTimerLocked()
	p.lifeCancel()
	p.mu.Unlock()
	p.startMu.Lock()
	defer p.startMu.Unlock()
	p.mu.Lock()
	proc := p.proc
	p.proc = nil
	p.mu.Unlock()
	p.terminateProcess(proc)
	return nil
}

func (p *LlamaServerProcess) stopTimerLocked() {
	if p.idleTimer != nil {
		p.idleTimer.Stop()
		p.idleTimer = nil
	}
}
func (p *LlamaServerProcess) acquire(ctx context.Context) (string, func(), error) {
	if ctx.Err() != nil {
		return "", nil, ctx.Err()
	}
	p.startMu.Lock()
	defer p.startMu.Unlock()
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return "", nil, ErrLlamaRuntimeClosed
	} else if p.proc != nil && !p.proc.exited() {
		p.stopTimerLocked()
		p.inFlight++
		u := p.proc.url
		p.mu.Unlock()
		return u, p.release, nil
	}
	p.proc = nil
	p.mu.Unlock()
	proc, err := p.launchAndWait(ctx)
	if err != nil {
		p.setLastError(err)
		return "", nil, fmt.Errorf("%w: %w", ErrLlamaStartup, err)
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		p.terminateProcess(proc)
		return "", nil, ErrLlamaRuntimeClosed
	}
	p.proc, p.lastErr, p.inFlight = proc, "", p.inFlight+1
	p.mu.Unlock()
	return proc.url, p.release, nil
}
func (p *LlamaServerProcess) release() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.inFlight = max(0, p.inFlight-1); p.inFlight != 0 || p.closed || p.proc == nil || p.proc.exited() {
		return
	}
	p.stopTimerLocked()
	if ttl, gen := p.effectiveIdleTTL(), p.proc; ttl > 0 {
		p.idleTimer = time.AfterFunc(ttl, func() {
			p.startMu.Lock()
			defer p.startMu.Unlock()
			p.mu.Lock()
			if !p.closed && p.inFlight == 0 && p.proc == gen {
				p.stopTimerLocked()
				p.proc = nil
				p.mu.Unlock()
				p.terminateProcess(gen)
				return
			}
			p.mu.Unlock()
		})
	}
}
func (p *LlamaServerProcess) launchAndWait(ctx context.Context) (*runningLlamaProc, error) {
	bin, _, model := p.resolvePaths()
	if p.lifeCtx.Err() != nil {
		return nil, ErrLlamaRuntimeClosed
	} else if bin == "" {
		return nil, ErrLlamaBinaryNotFound
	} else if model == "" {
		return nil, ErrLlamaModelNotFound
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("rag: allocate loopback port: %w", err)
	}
	port, gpu := ln.Addr().(*net.TCPAddr).Port, cmp.Or(max(p.cfg.GPULayers, 0), DefaultLlamaGPULayers)
	_ = ln.Close()
	if p.cfg.GPULayers < 0 {
		gpu = 0
	}
	args := []string{
		"--model", model, "--host", "127.0.0.1", "--port", strconv.Itoa(port),
		"--n-gpu-layers", strconv.Itoa(gpu),
		"--ctx-size", strconv.Itoa(cmp.Or(max(p.cfg.CtxSize, 0), DefaultLlamaCtxSize)),
		"--batch-size", strconv.Itoa(cmp.Or(max(p.cfg.BatchSize, 0), DefaultLlamaBatchSize)),
		"--ubatch-size", strconv.Itoa(cmp.Or(max(p.cfg.UBatchSize, 0), DefaultLlamaUBatchSize)),
	}
	if p.cfg.Role == LlamaRoleRerank {
		args = append(args, "--reranking")
	} else {
		args = append(args, "--embeddings", "--pooling", "mean")
	}
	cmd, stderr := exec.Command(bin, append(args, p.cfg.ExtraArgs...)...), &boundedBuffer{limit: 8 * 1024}
	cmd.SysProcAttr, cmd.Stdout, cmd.Stderr = &syscall.SysProcAttr{Setpgid: true}, io.Discard, stderr
	if len(p.cfg.Env) > 0 {
		cmd.Env = append(os.Environ(), p.cfg.Env...)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("rag: start llama-server: %w", err)
	}
	proc := &runningLlamaProc{cmd: cmd, pid: cmd.Process.Pid, port: port, url: fmt.Sprintf("http://127.0.0.1:%d", port), done: make(chan struct{}), stderr: stderr}
	go func() { proc.err = cmd.Wait(); close(proc.done) }()
	if err := p.waitReady(ctx, proc); err != nil {
		p.terminateProcess(proc)
		if !errors.Is(err, ErrLlamaRuntimeClosed) && proc.exited() && strings.TrimSpace(proc.stderr.buf.String()) != "" {
			return nil, fmt.Errorf("%w (%s)", err, strings.TrimSpace(proc.stderr.buf.String()))
		}
		return nil, err
	}
	return proc, nil
}
func (p *LlamaServerProcess) waitReady(ctx context.Context, proc *runningLlamaProc) error {
	readyCtx, cancel := context.WithTimeout(ctx, cmp.Or(max(p.cfg.StartupTimeout, 0), DefaultLlamaStartupTimeout))
	defer cancel()
	defer context.AfterFunc(p.lifeCtx, cancel)()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	probe := func(path string) int {
		pCtx, pCancel := context.WithTimeout(readyCtx, time.Second)
		defer pCancel()
		req, _ := http.NewRequestWithContext(pCtx, http.MethodGet, proc.url+path, nil)
		if resp, err := p.cfg.HTTPClient.Do(req); err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			return resp.StatusCode
		}
		return 0
	}
	for {
		if c := probe("/health"); c/100 == 2 || ((c == 404 || c == 405) && probe("/v1/models")/100 == 2) {
			return nil
		}
		select {
		case <-proc.done:
			return fmt.Errorf("rag: llama-server exited during startup: %w", proc.err)
		case <-readyCtx.Done():
			if p.lifeCtx.Err() != nil {
				return ErrLlamaRuntimeClosed
			}
			return fmt.Errorf("rag: llama-server readiness timeout: %w", readyCtx.Err())
		case <-ticker.C:
		}
	}
}
func (p *LlamaServerProcess) terminateProcess(proc *runningLlamaProc) {
	if proc == nil || proc.cmd == nil || proc.cmd.Process == nil || proc.exited() {
		return
	}
	waits := []time.Duration{cmp.Or(max(p.cfg.StopTimeout, 0), DefaultLlamaStopTimeout), 2 * time.Second}
	for i, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
		if err := syscall.Kill(-proc.pid, sig); err != nil && !errors.Is(err, syscall.ESRCH) {
			_ = proc.cmd.Process.Signal(sig)
		}
		select {
		case <-proc.done:
			return
		case <-time.After(waits[i]):
		}
	}
}

func (p *LlamaServerProcess) effectiveIdleTTL() time.Duration {
	if p.cfg.IdleTTL > 0 {
		return p.cfg.IdleTTL
	}
	if p.cfg.RAGConfig != nil {
		return DefaultLlamaIdleTTLFromConfig(*p.cfg.RAGConfig)
	}
	return DefaultLlamaIdleTTLFromEnv()
}

func (p *LlamaServerProcess) resolvePaths() (bin, src, model string) {
	if exp := strings.TrimSpace(p.cfg.BinaryPath); exp == "" {
		if p.cfg.RAGConfig != nil {
			bin, src = FindLlamaServerWithConfig(*p.cfg.RAGConfig)
		} else {
			bin, src = FindLlamaServer()
		}
	} else if c := expandHomePath(exp); isFile(c, true) {
		bin, src = c, cmp.Or(strings.TrimSpace(p.cfg.BinarySource), "config")
	}
	if exp := strings.TrimSpace(p.cfg.ModelPath); exp == "" {
		if p.cfg.RAGConfig != nil {
			model = ResolveModelPathWithConfig(p.cfg.ModelsDir, p.cfg.Role, *p.cfg.RAGConfig)
		} else {
			model = ResolveModelPath(p.cfg.ModelsDir, p.cfg.Role)
		}
	} else if c := expandHomePath(exp); isFile(c, false) {
		model = c
	}
	return bin, src, model
}
func (p *LlamaServerProcess) modelID(modelPath string) string {
	if id := strings.TrimSpace(p.cfg.ModelID); id != "" {
		return id
	}
	if spec, ok := DefaultLlamaModelSpec(p.cfg.Role); ok && (modelPath == "" || filepath.Base(modelPath) == spec.FileName) {
		return spec.ID
	}
	return strings.TrimSuffix(filepath.Base(modelPath), filepath.Ext(modelPath))
}
func (p *LlamaServerProcess) setLastError(err error) {
	p.mu.Lock()
	if p.lastErr = ""; err != nil {
		p.lastErr = err.Error()
	}
	p.mu.Unlock()
}

// LlamaManagedEmbedder and LlamaManagedReranker run llama-server on demand behind Embedder and Reranker.
type (
	LlamaManagedEmbedder struct{ *LlamaServerProcess }
	LlamaManagedReranker struct{ *LlamaServerProcess }
)

func NewLlamaManagedEmbedder(cfg LlamaServerConfig) *LlamaManagedEmbedder {
	cfg.Role = LlamaRoleEmbed
	return &LlamaManagedEmbedder{NewLlamaServerProcess(cfg)}
}
func NewLlamaManagedReranker(cfg LlamaServerConfig) *LlamaManagedReranker {
	cfg.Role = LlamaRoleRerank
	return &LlamaManagedReranker{NewLlamaServerProcess(cfg)}
}
func (e *LlamaManagedEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	baseURL, release, err := e.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	vecs, err := NewOpenAIEmbedder(OpenAIConfig{BaseURL: baseURL, Model: e.Model(), BatchSize: e.cfg.BatchSize, Timeout: e.cfg.RequestTimeout, HTTPClient: e.cfg.HTTPClient}).Embed(ctx, texts)
	e.setLastError(err)
	return vecs, err
}
func (r *LlamaManagedReranker) Rerank(ctx context.Context, query string, hits []SearchHit, topK int) ([]SearchHit, error) {
	if len(hits) == 0 || strings.TrimSpace(query) == "" {
		return copyTopKHits(hits, topK), nil
	}
	start, baseURL, release, err := time.Now(), "", (func())(nil), error(nil)
	if baseURL, release, err = r.acquire(ctx); err != nil {
		if r.cfg.StrictErrors {
			return nil, err
		}
		out := copyTopKHits(hits, topK)
		if r.cfg.OnStatus != nil {
			r.cfg.OnStatus(RerankStatus{Provider: "llama", Model: r.Model(), Fallback: true, Reason: err.Error(), Candidates: len(hits), Returned: len(out), Duration: time.Since(start)})
		}
		return out, nil
	}
	defer release()
	out, err := NewLlamaReranker(LlamaRerankerConfig{BaseURL: baseURL, Model: r.Model(), Timeout: r.cfg.RequestTimeout, MaxCandidates: r.cfg.MaxCandidates, DisableAuthorityBoost: r.cfg.DisableAuthorityBoost, StrictErrors: r.cfg.StrictErrors, OnStatus: r.cfg.OnStatus, HTTPClient: r.cfg.HTTPClient}).Rerank(ctx, query, hits, topK)
	r.setLastError(err)
	return out, err
}

// LlamaDownloadProgress and LlamaDownloadOptions configure GGUF model downloads.
type (
	LlamaDownloadProgress struct{ DownloadedBytes, TotalBytes int64 }
	LlamaDownloadOptions  struct {
		HTTPClient    *http.Client
		AllowTestHTTP bool
		AllowedHosts  []string
		MaxRedirects  int
	}
)

// DownloadLlamaModel downloads a GGUF model from allowlisted HuggingFace HTTPS hosts into modelsDir.
func DownloadLlamaModel(ctx context.Context, spec LlamaModelSpec, modelsDir string, onProgress func(LlamaDownloadProgress)) (string, error) {
	return downloadLlamaModel(ctx, spec, modelsDir, onProgress, LlamaDownloadOptions{})
}
func downloadLlamaModel(ctx context.Context, spec LlamaModelSpec, modelsDir string, onProgress func(LlamaDownloadProgress), opts LlamaDownloadOptions) (string, error) {
	name, dir := strings.TrimSpace(spec.FileName), cmp.Or(strings.TrimSpace(modelsDir), DefaultModelsDir())
	if name == "" || name == "." || name == ".." || filepath.Base(name) != name || strings.ContainsRune(name, 0) {
		return "", fmt.Errorf("%w: invalid model file name %q", ErrLlamaDownloadBlocked, spec.FileName)
	} else if err := validateDownloadURL(spec.DownloadURL, opts.AllowTestHTTP, opts.AllowedHosts); err != nil {
		return "", err
	} else if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("rag: create models dir: %w", err)
	}
	client := http.Client{
		Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, DialContext: safeDownloadDialContext, TLSHandshakeTimeout: 15 * time.Second, ResponseHeaderTimeout: 30 * time.Second},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= cmp.Or(max(opts.MaxRedirects, 0), 10) {
				return fmt.Errorf("%w: too many redirects", ErrLlamaDownloadBlocked)
			}
			return validateDownloadURL(req.URL.String(), opts.AllowTestHTTP, opts.AllowedHosts)
		},
	}
	if opts.HTTPClient != nil {
		client.Transport, client.Timeout, client.Jar = opts.HTTPClient.Transport, opts.HTTPClient.Timeout, opts.HTTPClient.Jar
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, spec.DownloadURL, nil)
	if err != nil {
		return "", fmt.Errorf("rag: build download request: %w", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		return "", fmt.Errorf("rag: download model failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return "", fmt.Errorf("rag: download model status %d", resp.StatusCode)
	}
	totalBytes := resp.ContentLength
	dest := filepath.Join(dir, name)
	f, err := os.CreateTemp(dir, "."+name+".tmp-*")
	if err != nil {
		return "", fmt.Errorf("rag: create temp model file: %w", err)
	}
	tmpPath := f.Name()
	_ = f.Chmod(0o644)
	closed, renamed, hasher, written, lastReport := false, false, sha256.New(), int64(0), int64(0)
	defer func() {
		if !closed {
			_ = f.Close()
		}
		if !renamed {
			_ = os.Remove(tmpPath)
		}
	}()
	w := io.MultiWriter(f, hasher)
	if onProgress != nil {
		w = io.MultiWriter(w, writerFunc(func(p []byte) (int, error) {
			if written += int64(len(p)); written-lastReport >= 256*1024 {
				lastReport = written
				onProgress(LlamaDownloadProgress{DownloadedBytes: written, TotalBytes: totalBytes})
			}
			return len(p), ctx.Err()
		}))
	}
	n, copyErr := io.Copy(w, resp.Body)
	if copyErr != nil {
		return "", fmt.Errorf("rag: write model file: %w", copyErr)
	}
	if want, got := strings.ToLower(strings.TrimSpace(spec.SHA256)), hex.EncodeToString(hasher.Sum(nil)); want != "" && got != want {
		return "", fmt.Errorf("%w: got %s, want %s", ErrLlamaChecksumMismatch, got, want)
	}
	syncErr := f.Sync()
	closeErr := f.Close()
	closed = true
	if err := cmp.Or(syncErr, closeErr); err != nil {
		return "", fmt.Errorf("rag: write model file: %w", err)
	}
	if err := os.Rename(tmpPath, dest); err != nil {
		return "", fmt.Errorf("rag: finalize model file: %w", err)
	}
	renamed = true
	if onProgress != nil {
		onProgress(LlamaDownloadProgress{DownloadedBytes: n, TotalBytes: totalBytes})
	}
	return dest, nil
}
func validateDownloadURL(rawURL string, allowTestHTTP bool, extraHosts []string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.User != nil {
		return fmt.Errorf("%w: invalid url", ErrLlamaDownloadBlocked)
	} else if scheme := strings.ToLower(u.Scheme); scheme != "https" && !(allowTestHTTP && scheme == "http") {
		return fmt.Errorf("%w: scheme %q not allowed", ErrLlamaDownloadBlocked, u.Scheme)
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	allowed := host == "huggingface.co" || strings.HasSuffix(host, ".huggingface.co") || host == "hf.co" || strings.HasSuffix(host, ".hf.co")
	for _, extra := range extraHosts {
		allowed = allowed || strings.EqualFold(strings.TrimSpace(extra), host)
	}
	if host == "" || !allowed {
		return fmt.Errorf("%w: host %q not in allowlist", ErrLlamaDownloadBlocked, host)
	}
	return nil
}
func safeDownloadDialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid dial address", ErrLlamaDownloadBlocked)
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil || len(ips) == 0 {
		return nil, cmp.Or(err, fmt.Errorf("%w: no ip resolved for %s", ErrLlamaDownloadBlocked, host))
	}
	for _, ip := range ips {
		if isBlockedDownloadIP(ip.IP) {
			return nil, fmt.Errorf("%w: ip %s is blocked", ErrLlamaDownloadBlocked, ip.IP.String())
		}
	}
	dialer, lastErr := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}, error(nil)
	for _, ip := range ips {
		if conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port)); err == nil {
			return conn, nil
		} else {
			lastErr = err
		}
	}
	return nil, lastErr
}
func isBlockedDownloadIP(ip net.IP) bool {
	if addr, ok := netip.AddrFromSlice(ip); ok {
		addr = addr.Unmap()
		return !addr.IsValid() || addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() || addr.IsInterfaceLocalMulticast() || (addr.Is4() && downloadCGNATPrefix.Contains(addr))
	}
	return true
}

type writerFunc func([]byte) (int, error)

func (fn writerFunc) Write(p []byte) (int, error) { return fn(p) }
func (p *runningLlamaProc) exited() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}
