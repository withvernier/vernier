package knowledge

import (
	"context"
	"io"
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
	ragCfg            *runtimeconfig.RAG
	intCfg            *runtimeconfig.Integrations
}

// SetRuntimeConfig injects validated runtimeconfig RAG and Integrations subconfigs into RAGService.
func (st *RAGService) SetRuntimeConfig(ragCfg runtimeconfig.RAG, intCfg runtimeconfig.Integrations) {
	ragCopy := ragCfg
	intCopy := intCfg
	st.mu.Lock()
	st.runtime.ragCfg = &ragCopy
	st.runtime.intCfg = &intCopy
	st.pgvec.resetCache()
	st.mu.Unlock()
}

func (st *RAGService) loadEffectiveConfigs() (runtimeconfig.RAG, runtimeconfig.Integrations, error) {
	st.mu.RLock()
	ragCfg, intCfg := st.runtime.ragCfg, st.runtime.intCfg
	st.mu.RUnlock()
	if ragCfg != nil {
		if intCfg != nil {
			return *ragCfg, *intCfg, nil
		}
		return *ragCfg, runtimeconfig.Defaults().Integrations, nil
	}
	if snap := runtimeconfig.CurrentSnapshot(); snap != nil {
		return snap.Config.RAG, snap.Config.Integrations, nil
	}
	profile, err := runtimeconfig.Load()
	if err != nil {
		return runtimeconfig.Defaults().RAG, runtimeconfig.Defaults().Integrations, err
	}
	return profile.RAG, profile.Integrations, nil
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
	ragCfg, cfg, err := st.loadEffectiveConfigs()
	if err != nil {
		return nil
	}
	provider := strings.ToLower(strings.TrimSpace(ragCfg.EmbedProvider))
	switch provider {
	case "none", "off", "disabled":
		return nil
	case "openai":
		return rag.NewOpenAIEmbedder(rag.OpenAIConfig{
			BaseURL: strings.TrimSpace(ragCfg.EmbedURL),
			Model:   strings.TrimSpace(ragCfg.EmbedModel),
			APIKey:  strings.TrimSpace(ragCfg.EmbedAPIKey),
			Timeout: cfg.EmbedTimeout,
		})
	case "ollama":
		return newRAGOllamaEmbedder(ragCfg, cfg.EmbedTimeout)
	case "llama", "llama-server":
		bin, src := rag.FindLlamaServerWithConfig(ragCfg)
		modelsDir := rag.DefaultModelsDirFromConfig(ragCfg)
		model := rag.ResolveModelPathWithConfig(modelsDir, rag.LlamaRoleEmbed, ragCfg)
		return st.cachedLlamaEmbedder(bin, src, modelsDir, model, ragCfg, cfg)
	case "", "auto":
		if strings.TrimSpace(ragCfg.EmbedURL) != "" {
			return newRAGOllamaEmbedder(ragCfg, cfg.EmbedTimeout)
		}
		bin, src := rag.FindLlamaServerWithConfig(ragCfg)
		modelsDir := rag.DefaultModelsDirFromConfig(ragCfg)
		if model := rag.ResolveModelPathWithConfig(modelsDir, rag.LlamaRoleEmbed, ragCfg); bin != "" && model != "" {
			return st.cachedLlamaEmbedder(bin, src, modelsDir, model, ragCfg, cfg)
		}
		return newRAGOllamaEmbedder(ragCfg, cfg.EmbedTimeout)
	default:
		return newRAGOllamaEmbedder(ragCfg, cfg.EmbedTimeout)
	}
}

func newRAGOllamaEmbedder(ragCfg runtimeconfig.RAG, timeout time.Duration) rag.Embedder {
	return rag.NewOllamaEmbedder(rag.OllamaConfig{
		BaseURL: strings.TrimSpace(ragCfg.EmbedURL),
		Model:   strings.TrimSpace(ragCfg.EmbedModel),
		Timeout: timeout,
	})
}

func (st *RAGService) cachedLlamaEmbedder(bin, src, modelsDir, modelPath string, ragCfg runtimeconfig.RAG, cfg runtimeconfig.Integrations) *rag.LlamaManagedEmbedder {
	idleTTL := rag.DefaultLlamaIdleTTLFromConfig(ragCfg)
	modelID := strings.TrimSpace(ragCfg.EmbedModel)
	key := strings.Join([]string{bin, modelsDir, modelPath, modelID, idleTTL.String(), cfg.LlamaStartupTimeout.String(), cfg.EmbedTimeout.String()}, "|")

	st.mu.Lock()
	if st.runtime.llamaEmbedder != nil && st.runtime.llamaEmbedKey == key {
		emb := st.runtime.llamaEmbedder
		st.mu.Unlock()
		return emb
	}
	prev := st.runtime.llamaEmbedder
	ragCopy := ragCfg
	emb := rag.NewLlamaManagedEmbedder(rag.LlamaServerConfig{
		BinaryPath:     bin,
		BinarySource:   src,
		ModelsDir:      modelsDir,
		ModelPath:      modelPath,
		ModelID:        modelID,
		IdleTTL:        idleTTL,
		StartupTimeout: cfg.LlamaStartupTimeout,
		RequestTimeout: cfg.EmbedTimeout,
		RAGConfig:      &ragCopy,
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
	ragCfg, intCfg, err := st.loadEffectiveConfigs()
	if err != nil {
		return nil
	}
	provider := strings.ToLower(strings.TrimSpace(ragCfg.RerankProvider))
	switch provider {
	case "none", "off", "disabled":
		return nil
	case "llama", "llama-server":
		bin, src := rag.FindLlamaServerWithConfig(ragCfg)
		modelsDir := rag.DefaultModelsDirFromConfig(ragCfg)
		model := rag.ResolveModelPathWithConfig(modelsDir, rag.LlamaRoleRerank, ragCfg)
		return st.cachedLlamaReranker(bin, src, modelsDir, model, ragCfg, intCfg.LlamaStartupTimeout)
	default:
		if url := strings.TrimSpace(ragCfg.RerankURL); url != "" {
			return rag.NewLlamaReranker(rag.LlamaRerankerConfig{
				BaseURL: url,
				Model:   strings.TrimSpace(ragCfg.RerankModel),
				APIKey:  strings.TrimSpace(ragCfg.RerankAPIKey),
			})
		}
		bin, src := rag.FindLlamaServerWithConfig(ragCfg)
		modelsDir := rag.DefaultModelsDirFromConfig(ragCfg)
		if model := rag.ResolveModelPathWithConfig(modelsDir, rag.LlamaRoleRerank, ragCfg); bin != "" && model != "" {
			return st.cachedLlamaReranker(bin, src, modelsDir, model, ragCfg, intCfg.LlamaStartupTimeout)
		}
		return nil
	}
}

func (st *RAGService) cachedLlamaReranker(bin, src, modelsDir, modelPath string, ragCfg runtimeconfig.RAG, startupTimeout time.Duration) *rag.LlamaManagedReranker {
	idleTTL := rag.DefaultLlamaIdleTTLFromConfig(ragCfg)
	modelID := strings.TrimSpace(ragCfg.RerankModel)
	key := strings.Join([]string{bin, modelsDir, modelPath, modelID, idleTTL.String(), startupTimeout.String()}, "|")

	st.mu.Lock()
	if st.runtime.llamaReranker != nil && st.runtime.llamaRerankKey == key {
		rer := st.runtime.llamaReranker
		st.mu.Unlock()
		return rer
	}
	prev := st.runtime.llamaReranker
	ragCopy := ragCfg
	rer := rag.NewLlamaManagedReranker(rag.LlamaServerConfig{
		BinaryPath:     bin,
		BinarySource:   src,
		ModelsDir:      modelsDir,
		ModelPath:      modelPath,
		ModelID:        modelID,
		IdleTTL:        idleTTL,
		StartupTimeout: startupTimeout,
		RAGConfig:      &ragCopy,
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
	ragCfg, _, _ := st.loadEffectiveConfigs()
	bin, src := rag.FindLlamaServerWithConfig(ragCfg)
	modelsDir := rag.DefaultModelsDirFromConfig(ragCfg)
	idleTTLSeconds := int(rag.DefaultLlamaIdleTTLFromConfig(ragCfg).Seconds())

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
		EmbedModel:        buildRAGLlamaModelStatus(modelsDir, rag.LlamaRoleEmbed, ragCfg, embedRunning),
		RerankModel:       buildRAGLlamaModelStatus(modelsDir, rag.LlamaRoleRerank, ragCfg, rerankRunning),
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

func buildRAGLlamaModelStatus(modelsDir, role string, ragCfg runtimeconfig.RAG, running bool) LlamaModelStatus {
	spec, _ := rag.DefaultLlamaModelSpec(role)
	modelPath := rag.ResolveModelPathWithConfig(modelsDir, role, ragCfg)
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
