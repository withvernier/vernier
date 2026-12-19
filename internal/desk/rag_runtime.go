package desk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"vernier/internal/rag"
	"vernier/internal/runtimeconfig"
)

type ragPullModelFunc func(ctx context.Context, spec rag.LlamaModelSpec, modelsDir string, onProgress func(rag.LlamaDownloadProgress)) (string, error)

type ragRuntimeState struct {
	reranker          rag.Reranker
	llamaEmbedder     *rag.LlamaManagedEmbedder
	llamaEmbedKey     string
	llamaReranker     *rag.LlamaManagedReranker
	llamaRerankKey    string
	pullModelOverride ragPullModelFunc
}

type ragLlamaModelStatusDTO struct {
	ID        string `json:"id"`
	File      string `json:"file"`
	Installed bool   `json:"installed"`
	Running   bool   `json:"running"`
	SizeMB    int    `json:"size_mb"`
}

type ragRuntimeStatusDTO struct {
	LlamaBinaryFound  bool                   `json:"llama_binary_found"`
	LlamaBinarySource string                 `json:"llama_binary_source"`
	ModelsDir         string                 `json:"models_dir"`
	IdleTTLSeconds    int                    `json:"idle_ttl_seconds"`
	EmbedModel        ragLlamaModelStatusDTO `json:"embed_model"`
	RerankModel       ragLlamaModelStatusDTO `json:"rerank_model"`
}

// SetRAGReranker overrides the RAG reranker for this App instance.
func (a *App) SetRAGReranker(r rag.Reranker) {
	st := a.ragState()
	st.mu.Lock()
	st.runtime.reranker = r
	st.mu.Unlock()
}

func (a *App) setRAGModelPullFunc(fn ragPullModelFunc) {
	st := a.ragState()
	st.mu.Lock()
	st.runtime.pullModelOverride = fn
	st.mu.Unlock()
}

func (a *App) closeRAGRuntime() {
	if a == nil {
		return
	}
	ragStatesMu.Lock()
	st, ok := ragStates[a]
	delete(ragStates, a)
	ragStatesMu.Unlock()
	if !ok || st == nil {
		return
	}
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

func (a *App) resetRAGLlamaInstances() {
	st := a.ragState()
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

func (a *App) resolveRAGEmbedderRuntime() rag.Embedder {
	st := a.ragState()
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
		return a.cachedLlamaEmbedder(bin, src, modelsDir, model, cfg)
	case "", "auto":
		if firstEnv("VRN_RAG_EMBED_URL", "VRN_EMBED_URL") != "" {
			return newRAGEnvOllamaEmbedder(cfg.EmbedTimeout)
		}
		bin, src := rag.FindLlamaServer()
		modelsDir := rag.DefaultModelsDir()
		if model := rag.ResolveModelPath(modelsDir, rag.LlamaRoleEmbed); bin != "" && model != "" {
			return a.cachedLlamaEmbedder(bin, src, modelsDir, model, cfg)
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

func (a *App) cachedLlamaEmbedder(bin, src, modelsDir, modelPath string, cfg runtimeconfig.Integrations) *rag.LlamaManagedEmbedder {
	idleTTL := rag.DefaultLlamaIdleTTLFromEnv()
	modelID := firstEnv("VRN_RAG_EMBED_MODEL", "VRN_EMBED_MODEL")
	key := strings.Join([]string{bin, modelsDir, modelPath, modelID, idleTTL.String(), cfg.LlamaStartupTimeout.String(), cfg.EmbedTimeout.String()}, "|")
	st := a.ragState()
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

func (a *App) resolveRAGReranker() rag.Reranker {
	st := a.ragState()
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
		return a.cachedLlamaReranker(bin, src, modelsDir, model, profile.Integrations.LlamaStartupTimeout)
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
			return a.cachedLlamaReranker(bin, src, modelsDir, model, profile.Integrations.LlamaStartupTimeout)
		}
		return nil
	}
}

func (a *App) cachedLlamaReranker(bin, src, modelsDir, modelPath string, startupTimeout time.Duration) *rag.LlamaManagedReranker {
	idleTTL := rag.DefaultLlamaIdleTTLFromEnv()
	modelID := firstEnv("VRN_RAG_RERANK_MODEL", "VRN_RERANK_MODEL")
	key := strings.Join([]string{bin, modelsDir, modelPath, modelID, idleTTL.String(), startupTimeout.String()}, "|")
	st := a.ragState()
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

func (a *App) fuseAndRerankRAGHits(ctx context.Context, query string, lexHits, denseHits []rag.SearchHit, limit int) []rag.SearchHit {
	reranker := a.resolveRAGReranker()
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

func (a *App) ragEmbedderStatusMap(ctx context.Context) map[string]any {
	embedder := map[string]any{"provider": "none", "model": "", "available": false, "mode": "lexical_only"}
	if emb := a.resolveRAGEmbedder(); emb != nil {
		avail := emb.Available(ctx)
		embedder["provider"], embedder["model"], embedder["available"] = emb.Provider(), emb.Model(), avail
		if avail {
			embedder["mode"] = "hybrid"
		}
	}
	return embedder
}

func (a *App) ragRuntimeStatus() ragRuntimeStatusDTO {
	bin, src := rag.FindLlamaServer()
	modelsDir := rag.DefaultModelsDir()
	idleTTLSeconds := int(rag.DefaultLlamaIdleTTLFromEnv().Seconds())
	st := a.ragState()
	st.mu.RLock()
	managedEmb, managedRer := st.runtime.llamaEmbedder, st.runtime.llamaReranker
	overrideEmb, overrideRer := st.embedder, st.runtime.reranker
	st.mu.RUnlock()

	embedRunning := (managedEmb != nil && managedEmb.Status().Running) || overrideLlamaRunning(overrideEmb)
	rerankRunning := (managedRer != nil && managedRer.Status().Running) || overrideLlamaRunning(overrideRer)
	return ragRuntimeStatusDTO{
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

func buildRAGLlamaModelStatus(modelsDir, role string, running bool) ragLlamaModelStatusDTO {
	spec, _ := rag.DefaultLlamaModelSpec(role)
	modelPath := rag.ResolveModelPath(modelsDir, role)
	id, file := spec.ID, spec.FileName
	if modelPath != "" {
		file = filepath.Base(modelPath)
		if file != spec.FileName {
			id = strings.TrimSuffix(file, filepath.Ext(file))
		}
	}
	return ragLlamaModelStatusDTO{
		ID:        id,
		File:      file,
		Installed: modelPath != "",
		Running:   running,
		SizeMB:    spec.SizeMB,
	}
}

func (a *App) handleRAGPullModel(w http.ResponseWriter, r *http.Request) {
	if a == nil {
		writeSecurityError(w, r, http.StatusServiceUnavailable, "Сервер недоступен.")
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(15 * time.Minute))
	var req struct {
		Role string `json:"role"`
	}
	if r.Body != nil {
		raw, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		if err != nil || (len(strings.TrimSpace(string(raw))) > 0 && json.Unmarshal(raw, &req) != nil) {
			writeSecurityError(w, r, http.StatusBadRequest, "Некорректный JSON-запрос.")
			return
		}
	}
	role := strings.ToLower(strings.TrimSpace(req.Role))
	if role == "" {
		role = rag.LlamaRoleEmbed
	}
	spec, ok := rag.DefaultLlamaModelSpec(role)
	if !ok {
		writeSecurityError(w, r, http.StatusBadRequest, "Поддерживаются только роли embed и rerank.")
		return
	}
	st := a.ragState()
	st.mu.RLock()
	pullFn := st.runtime.pullModelOverride
	st.mu.RUnlock()
	if pullFn == nil {
		pullFn = rag.DownloadLlamaModel
	}
	modelsDir := rag.DefaultModelsDir()
	destPath, err := pullFn(r.Context(), spec, modelsDir, nil)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, rag.ErrLlamaDownloadBlocked) {
			status = http.StatusBadRequest
		}
		writeSecurityError(w, r, status, fmt.Sprintf("Не удалось скачать модель %s: %v", spec.ID, err))
		return
	}
	a.resetRAGLlamaInstances()
	rt := a.ragRuntimeStatus()
	modelStatus := rt.EmbedModel
	if role == rag.LlamaRoleRerank {
		modelStatus = rt.RerankModel
	}
	writeArtifactJSON(w, http.StatusOK, map[string]any{
		"role": role,
		"model": map[string]any{
			"id":        modelStatus.ID,
			"file":      modelStatus.File,
			"path":      destPath,
			"installed": modelStatus.Installed,
			"running":   modelStatus.Running,
			"size_mb":   modelStatus.SizeMB,
		},
		"embedder": a.ragEmbedderStatusMap(r.Context()),
		"runtime":  rt,
	})
}
