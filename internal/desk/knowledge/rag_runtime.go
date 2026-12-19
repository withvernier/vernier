package knowledge

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"vernier/internal/rag"
	"vernier/internal/runtimeconfig"
)

type PullModelFunc func(ctx context.Context, spec rag.LlamaModelSpec, modelsDir string, onProgress func(rag.LlamaDownloadProgress)) (string, error)

type ragRuntimeState struct {
	reranker          rag.Reranker
	llamaEmbedder     *rag.LlamaManagedEmbedder
	llamaEmbedKey     string
	llamaReranker     *rag.LlamaManagedReranker
	llamaRerankKey    string
	pullModelOverride PullModelFunc
}

type LlamaModelStatus struct {
	ID        string `json:"id"`
	File      string `json:"file"`
	Installed bool   `json:"installed"`
	Running   bool   `json:"running"`
	SizeMB    int    `json:"size_mb"`
}

type RuntimeStatus struct {
	LlamaBinaryFound  bool             `json:"llama_binary_found"`
	LlamaBinarySource string           `json:"llama_binary_source"`
	ModelsDir         string           `json:"models_dir"`
	IdleTTLSeconds    int              `json:"idle_ttl_seconds"`
	EmbedModel        LlamaModelStatus `json:"embed_model"`
	RerankModel       LlamaModelStatus `json:"rerank_model"`
}

// SetRAGReranker overrides the RAG reranker for this App instance.
func (st *RAGService) SetRAGReranker(r rag.Reranker) {
	st.mu.Lock()
	st.runtime.reranker = r
	st.mu.Unlock()
}

func (st *RAGService) SetModelPullFunc(fn PullModelFunc) {
	st.mu.Lock()
	st.runtime.pullModelOverride = fn
	st.mu.Unlock()
}

func (st *RAGService) Close() {
	st.mu.Lock()
	emb, rer := st.runtime.llamaEmbedder, st.runtime.llamaReranker
	overrideEmb, overrideRer := st.embedder, st.runtime.reranker
	st.runtime.llamaEmbedder, st.runtime.llamaEmbedKey = nil, ""
	st.runtime.llamaReranker, st.runtime.llamaRerankKey = nil, ""
	st.embedder, st.runtime.reranker = nil, nil
	st.vecLoaded, st.vecIndex, st.vecMeta, st.vecModel = false, nil, nil, ""
	st.mu.Unlock()
	if emb != nil {
		_ = emb.Close()
	}
	if rer != nil {
		_ = rer.Close()
	}
	if c, ok := overrideEmb.(io.Closer); ok {
		_ = c.Close()
	}
	if c, ok := overrideRer.(io.Closer); ok {
		_ = c.Close()
	}
}

func (st *RAGService) ResetLlamaInstances() {
	st.mu.Lock()
	emb, rer := st.runtime.llamaEmbedder, st.runtime.llamaReranker
	st.runtime.llamaEmbedder, st.runtime.llamaEmbedKey = nil, ""
	st.runtime.llamaReranker, st.runtime.llamaRerankKey = nil, ""
	st.vecLoaded, st.vecIndex, st.vecMeta, st.vecModel = false, nil, nil, ""
	st.mu.Unlock()
	if emb != nil {
		_ = emb.Close()
	}
	if rer != nil {
		_ = rer.Close()
	}
}

func (st *RAGService) Embedder() rag.Embedder {
	st.mu.RLock()
	override := st.embedder
	st.mu.RUnlock()
	if override != nil {
		return override
	}
	profile, err := runtimeconfig.Load()
	if err != nil {
		return nil
	}
	cfg := profile.Integrations
	provider := strings.ToLower(firstEnv("VRN_RAG_EMBED_PROVIDER", "VRN_EMBED_PROVIDER"))
	switch provider {
	case "none", "off", "disabled":
		return nil
	case "openai":
		return rag.NewOpenAIEmbedder(rag.OpenAIConfig{
			BaseURL: firstEnv("VRN_RAG_EMBED_URL", "VRN_EMBED_URL"),
			Model:   firstEnv("VRN_RAG_EMBED_MODEL", "VRN_EMBED_MODEL"),
			APIKey:  firstEnv("VRN_RAG_EMBED_API_KEY", "VRN_EMBED_KEY", "OPENAI_API_KEY"),
			Timeout: cfg.EmbedTimeout,
		})
	case "ollama":
		return newRAGEnvOllamaEmbedder(cfg.EmbedTimeout)
	case "llama", "llama-server":
		bin, src := rag.FindLlamaServer()
		modelsDir := rag.DefaultModelsDir()
		model := rag.ResolveModelPath(modelsDir, rag.LlamaRoleEmbed)
		return st.cachedLlamaEmbedder(bin, src, modelsDir, model, cfg)
	case "", "auto":
		if firstEnv("VRN_RAG_EMBED_URL", "VRN_EMBED_URL") != "" {
			return newRAGEnvOllamaEmbedder(cfg.EmbedTimeout)
		}
		bin, src := rag.FindLlamaServer()
		modelsDir := rag.DefaultModelsDir()
		if model := rag.ResolveModelPath(modelsDir, rag.LlamaRoleEmbed); bin != "" && model != "" {
			return st.cachedLlamaEmbedder(bin, src, modelsDir, model, cfg)
		}
		return newRAGEnvOllamaEmbedder(cfg.EmbedTimeout)
	default:
		return newRAGEnvOllamaEmbedder(cfg.EmbedTimeout)
	}
}

func newRAGEnvOllamaEmbedder(timeout time.Duration) rag.Embedder {
	return rag.NewOllamaEmbedder(rag.OllamaConfig{
		BaseURL: firstEnv("VRN_RAG_EMBED_URL", "VRN_EMBED_URL", "OLLAMA_HOST"),
		Model:   firstEnv("VRN_RAG_EMBED_MODEL", "VRN_EMBED_MODEL"),
		Timeout: timeout,
	})
}

func (st *RAGService) cachedLlamaEmbedder(bin, src, modelsDir, modelPath string, cfg runtimeconfig.Integrations) *rag.LlamaManagedEmbedder {
	idleTTL := rag.DefaultLlamaIdleTTLFromEnv()
	modelID := firstEnv("VRN_RAG_EMBED_MODEL", "VRN_EMBED_MODEL")
	key := strings.Join([]string{bin, modelsDir, modelPath, modelID, idleTTL.String(), cfg.LlamaStartupTimeout.String(), cfg.EmbedTimeout.String()}, "|")

	st.mu.Lock()
	if st.runtime.llamaEmbedder != nil && st.runtime.llamaEmbedKey == key {
		emb := st.runtime.llamaEmbedder
		st.mu.Unlock()
		return emb
	}
	prev := st.runtime.llamaEmbedder
	emb := rag.NewLlamaManagedEmbedder(rag.LlamaServerConfig{
		BinaryPath:     bin,
		BinarySource:   src,
		ModelsDir:      modelsDir,
		ModelPath:      modelPath,
		ModelID:        modelID,
		IdleTTL:        idleTTL,
		StartupTimeout: cfg.LlamaStartupTimeout,
		RequestTimeout: cfg.EmbedTimeout,
	})
	st.runtime.llamaEmbedder, st.runtime.llamaEmbedKey = emb, key
	st.mu.Unlock()
	if prev != nil {
		_ = prev.Close()
	}
	return emb
}

func (st *RAGService) Reranker() rag.Reranker {
	st.mu.RLock()
	override := st.runtime.reranker
	st.mu.RUnlock()
	if override != nil {
		return override
	}
	profile, err := runtimeconfig.Load()
	if err != nil {
		return nil
	}
	provider := strings.ToLower(firstEnv("VRN_RAG_RERANK_PROVIDER", "VRN_RERANK_PROVIDER"))
	switch provider {
	case "none", "off", "disabled":
		return nil
	case "llama", "llama-server":
		bin, src := rag.FindLlamaServer()
		modelsDir := rag.DefaultModelsDir()
		model := rag.ResolveModelPath(modelsDir, rag.LlamaRoleRerank)
		return st.cachedLlamaReranker(bin, src, modelsDir, model, profile.Integrations.LlamaStartupTimeout)
	default:
		if url := firstEnv("VRN_RAG_RERANK_URL", "VRN_RERANK_URL"); url != "" {
			return rag.NewLlamaReranker(rag.LlamaRerankerConfig{
				BaseURL: url,
				Model:   firstEnv("VRN_RAG_RERANK_MODEL", "VRN_RERANK_MODEL"),
				APIKey:  firstEnv("VRN_RAG_RERANK_API_KEY", "VRN_RERANK_API_KEY"),
			})
		}
		bin, src := rag.FindLlamaServer()
		modelsDir := rag.DefaultModelsDir()
		if model := rag.ResolveModelPath(modelsDir, rag.LlamaRoleRerank); bin != "" && model != "" {
			return st.cachedLlamaReranker(bin, src, modelsDir, model, profile.Integrations.LlamaStartupTimeout)
		}
		return nil
	}
}

func (st *RAGService) cachedLlamaReranker(bin, src, modelsDir, modelPath string, startupTimeout time.Duration) *rag.LlamaManagedReranker {
	idleTTL := rag.DefaultLlamaIdleTTLFromEnv()
	modelID := firstEnv("VRN_RAG_RERANK_MODEL", "VRN_RERANK_MODEL")
	key := strings.Join([]string{bin, modelsDir, modelPath, modelID, idleTTL.String(), startupTimeout.String()}, "|")

	st.mu.Lock()
	if st.runtime.llamaReranker != nil && st.runtime.llamaRerankKey == key {
		rer := st.runtime.llamaReranker
		st.mu.Unlock()
		return rer
	}
	prev := st.runtime.llamaReranker
	rer := rag.NewLlamaManagedReranker(rag.LlamaServerConfig{
		BinaryPath:     bin,
		BinarySource:   src,
		ModelsDir:      modelsDir,
		ModelPath:      modelPath,
		ModelID:        modelID,
		IdleTTL:        idleTTL,
		StartupTimeout: startupTimeout,
	})
	st.runtime.llamaReranker, st.runtime.llamaRerankKey = rer, key
	st.mu.Unlock()
	if prev != nil {
		_ = prev.Close()
	}
	return rer
}

func (st *RAGService) FuseAndRerank(ctx context.Context, query string, lexHits, denseHits []rag.SearchHit, limit int) []rag.SearchHit {
	reranker := st.Reranker()
	if reranker == nil {
		return rag.FuseRRF(lexHits, denseHits, rag.RRFOptions{TopK: limit, DedupeByDoc: true})
	}
	if av, ok := reranker.(interface{ Available(context.Context) bool }); ok && !av.Available(ctx) {
		return rag.FuseRRF(lexHits, denseHits, rag.RRFOptions{TopK: limit, DedupeByDoc: true})
	}
	candidates := rag.FuseRRF(lexHits, denseHits, rag.RRFOptions{TopK: max(limit*3, 20), DedupeByDoc: true})
	if len(candidates) <= 1 {
		return candidates[:min(len(candidates), limit)]
	}
	reranked, err := reranker.Rerank(ctx, query, candidates, limit)
	if err != nil || len(reranked) == 0 {
		return candidates[:min(len(candidates), limit)]
	}
	return reranked
}

func (st *RAGService) EmbedderStatus(ctx context.Context) map[string]any {
	embedder := map[string]any{"provider": "none", "model": "", "available": false, "mode": "lexical_only"}
	if emb := st.Embedder(); emb != nil {
		avail := emb.Available(ctx)
		embedder["provider"], embedder["model"], embedder["available"] = emb.Provider(), emb.Model(), avail
		if avail {
			embedder["mode"] = "hybrid"
		}
	}
	return embedder
}

func (st *RAGService) RuntimeStatus() RuntimeStatus {
	bin, src := rag.FindLlamaServer()
	modelsDir := rag.DefaultModelsDir()
	idleTTLSeconds := int(rag.DefaultLlamaIdleTTLFromEnv().Seconds())

	st.mu.RLock()
	managedEmb, managedRer := st.runtime.llamaEmbedder, st.runtime.llamaReranker
	overrideEmb, overrideRer := st.embedder, st.runtime.reranker
	st.mu.RUnlock()

	embedRunning := (managedEmb != nil && managedEmb.Status().Running) || overrideLlamaRunning(overrideEmb)
	rerankRunning := (managedRer != nil && managedRer.Status().Running) || overrideLlamaRunning(overrideRer)
	return RuntimeStatus{
		LlamaBinaryFound:  bin != "",
		LlamaBinarySource: src,
		ModelsDir:         modelsDir,
		IdleTTLSeconds:    idleTTLSeconds,
		EmbedModel:        buildRAGLlamaModelStatus(modelsDir, rag.LlamaRoleEmbed, embedRunning),
		RerankModel:       buildRAGLlamaModelStatus(modelsDir, rag.LlamaRoleRerank, rerankRunning),
	}
}

func overrideLlamaRunning(v any) bool {
	switch t := v.(type) {
	case *rag.LlamaManagedEmbedder:
		return t != nil && t.Status().Running
	case *rag.LlamaManagedReranker:
		return t != nil && t.Status().Running
	default:
		return false
	}
}

func buildRAGLlamaModelStatus(modelsDir, role string, running bool) LlamaModelStatus {
	spec, _ := rag.DefaultLlamaModelSpec(role)
	modelPath := rag.ResolveModelPath(modelsDir, role)
	id, file := spec.ID, spec.FileName
	if modelPath != "" {
		file = filepath.Base(modelPath)
		if file != spec.FileName {
			id = strings.TrimSuffix(file, filepath.Ext(file))
		}
	}
	return LlamaModelStatus{
		ID:        id,
		File:      file,
		Installed: modelPath != "",
		Running:   running,
		SizeMB:    spec.SizeMB,
	}
}

func firstEnv(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

func (st *RAGService) PullModel(ctx context.Context, spec rag.LlamaModelSpec, dir string) (string, error) {
	st.mu.RLock()
	pullFn := st.runtime.pullModelOverride
	st.mu.RUnlock()
	if pullFn == nil {
		pullFn = rag.DownloadLlamaModel
	}

	dest, err := pullFn(ctx, spec, dir, nil)
	if err == nil {
		st.ResetLlamaInstances()
	}
	return dest, err
}
