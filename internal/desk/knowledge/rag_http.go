package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/rag"
	"vernier/internal/runtimeconfig"
	"vernier/internal/security"
	"vernier/internal/vernieruri"
)

const ragReindexWriteTimeout = 10 * time.Minute

var ragSourceKeyRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// RAGPathPolicy restricts allowed RAG source root directories in remote server mode.
type RAGPathPolicy struct {
	Remote       bool
	RepoRoot     string
	AllowedRoots []string
}

type ragPathPolicyCtxKey struct{}

// WithRAGPathPolicy attaches RAGPathPolicy to ctx.
func WithRAGPathPolicy(ctx context.Context, policy RAGPathPolicy) context.Context {
	return context.WithValue(ctx, ragPathPolicyCtxKey{}, policy)
}

// RAGPathPolicyFromContext returns the RAGPathPolicy from ctx if present.
func RAGPathPolicyFromContext(ctx context.Context) (RAGPathPolicy, bool) {
	if ctx == nil {
		return RAGPathPolicy{}, false
	}
	p, ok := ctx.Value(ragPathPolicyCtxKey{}).(RAGPathPolicy)
	return p, ok
}

// RAGHandler serves authorized requests with the project's managed runtime.
type RAGHandler struct {
	Service         *RAGService
	Policy          *RAGPathPolicy
	BinaryExtractor func() rag.BinaryExtractor
}

func (a *RAGHandler) effectivePathPolicy(ctx context.Context) RAGPathPolicy {
	if p, ok := RAGPathPolicyFromContext(ctx); ok {
		return p
	}
	if a != nil && a.Policy != nil {
		return *a.Policy
	}
	return RAGPathPolicy{}
}

func resolveAllowedRAGRoot(cleanRoot string, policy RAGPathPolicy) (string, bool) {
	resolvedTarget, err := filepath.EvalSymlinks(cleanRoot)
	if err != nil {
		return "", false
	}
	candidates := make([]string, 0, 1+len(policy.AllowedRoots))
	if r := strings.TrimSpace(policy.RepoRoot); r != "" {
		candidates = append(candidates, r)
	}
	candidates = append(candidates, policy.AllowedRoots...)
	for _, rawRoot := range candidates {
		trimmed := strings.TrimSpace(rawRoot)
		if trimmed == "" || !filepath.IsAbs(trimmed) {
			continue
		}
		resolvedAllowed, err := filepath.EvalSymlinks(filepath.Clean(trimmed))
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(resolvedAllowed, resolvedTarget)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return resolvedTarget, true
		}
	}
	return "", false
}

func (a *RAGHandler) ListSources(w http.ResponseWriter, r *http.Request) {
	params, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Invalid query string.")
		return
	}
	if params.Has("documents_for") {
		a.listSourceDocuments(w, r, params)
		return
	}
	rows, err := dbgen.New(a.Service.db).RagListSources(r.Context())
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		return
	}
	sources := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		sources = append(sources, ragSourceToMap(row))
	}
	deskkit.WriteJSON(w, http.StatusOK, map[string]any{
		"sources":  sources,
		"embedder": a.Service.EmbedderStatus(r.Context()),
		"runtime":  a.Service.RuntimeStatus(),
	})
}

func (a *RAGHandler) UpsertSource(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SourceKey    string   `json:"source_key"`
		Title        string   `json:"title"`
		RootPath     string   `json:"root_path"`
		Authority    int      `json:"authority"`
		Trust        string   `json:"trust"`
		IncludeGlobs []string `json:"include_globs"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Некорректный JSON-запрос.")
		return
	}
	key, title, rootPath, trust := strings.TrimSpace(req.SourceKey), strings.TrimSpace(req.Title), strings.TrimSpace(req.RootPath), strings.ToLower(strings.TrimSpace(req.Trust))
	if title == "" {
		title = key
	}
	if trust == "" {
		trust = "trusted"
	}
	cleanRoot := filepath.Clean(rootPath)
	info, statErr := os.Stat(cleanRoot)
	if !ragSourceKeyRe.MatchString(key) || !filepath.IsAbs(rootPath) || statErr != nil || !info.IsDir() ||
		req.Authority < rag.AuthorityNormative || req.Authority > rag.AuthorityHistorical || (trust != "trusted" && trust != "untrusted") {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Проверьте source_key, существующий абсолютный root_path, authority (1..4) и trust.")
		return
	}
	if policy := a.effectivePathPolicy(r.Context()); policy.Remote {
		resolved, ok := resolveAllowedRAGRoot(cleanRoot, policy)
		if !ok {
			deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Путь root_path находится вне разрешённых каталогов в удалённом режиме.")
			return
		}
		cleanRoot = resolved
	}
	globs := slices.DeleteFunc(append([]string{}, req.IncludeGlobs...), func(s string) bool { return strings.TrimSpace(s) == "" })
	for i := range globs {
		globs[i] = strings.TrimSpace(globs[i])
	}
	globsJSON, _ := json.Marshal(globs)
	q := dbgen.New(a.Service.db)
	if _, err := q.RagUpsertSource(r.Context(), dbgen.RagUpsertSourceParams{
		SourceKey: key, Title: title, RootPath: cleanRoot, Authority: int16(req.Authority), Trust: trust, IncludeGlobs: globsJSON,
	}); err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		return
	}
	row, err := q.RagGetSource(r.Context(), key)
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		return
	}
	a.Service.ResetVectorCache()
	deskkit.WriteJSON(w, http.StatusOK, map[string]any{"source": ragSourceToMap(dbgen.RagListSourcesRow(row))})
}

func (a *RAGHandler) DeleteSource(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(r.PathValue("key"))
	if key == "" {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Укажите ключ источника.")
		return
	}
	if rows, err := dbgen.New(a.Service.db).RagDeleteSource(r.Context(), key); err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
	} else if rows == 0 {
		deskkit.WriteSecurityError(w, r, http.StatusNotFound, "Источник RAG не найден.")
	} else {
		a.Service.ResetVectorCache()
		deskkit.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true})
	}
}

func (a *RAGHandler) Reindex(w http.ResponseWriter, r *http.Request) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(ragReindexWriteTimeout))
	var req struct {
		SourceKey string `json:"source_key"`
		Force     bool   `json:"force"`
	}
	if r.Body != nil {
		if raw, err := io.ReadAll(io.LimitReader(r.Body, 64<<10)); err != nil || (len(strings.TrimSpace(string(raw))) > 0 && json.Unmarshal(raw, &req) != nil) {
			deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Некорректный JSON-запрос.")
			return
		}
	}
	profile, err := runtimeconfig.Load()
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	sources, err := dbgen.New(a.Service.db).RagListSources(r.Context())
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		return
	}
	if sk := strings.TrimSpace(req.SourceKey); sk != "" {
		sources = slices.DeleteFunc(sources, func(s dbgen.RagListSourcesRow) bool { return s.SourceKey != sk })
		if len(sources) == 0 {
			deskkit.WriteSecurityError(w, r, http.StatusNotFound, "Источник RAG не найден.")
			return
		}
	}
	emb := a.Service.Embedder()
	embedAvail := emb != nil && emb.Available(r.Context())
	pdf := rag.DefaultPDFToTextConverter()
	pdf.Timeout = profile.Integrations.PDFTimeout
	extract := rag.ExtractOptions{PDFConverter: pdf, MaxFileBytes: int64(profile.Integrations.MaxFileBytes)}
	if a.BinaryExtractor != nil {
		extract.BinaryExtractor = a.BinaryExtractor()
	}
	resp := RAGReindexResponse{Mode: "lexical_only"}
	for _, src := range sources {
		if err := a.Service.ReindexSource(r.Context(), src, req.Force, emb, &embedAvail, &resp, extract); err != nil {
			deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, fmt.Sprintf("Ошибка переиндексации %s: %v", src.SourceKey, err))
			return
		}
	}
	if embedAvail {
		resp.Mode = "hybrid"
	}
	a.Service.ResetVectorCache()
	deskkit.WriteJSON(w, http.StatusOK, resp)
}

func (a *RAGHandler) Search(w http.ResponseWriter, r *http.Request) {
	qVal, sourceKey := strings.TrimSpace(r.URL.Query().Get("q")), strings.TrimSpace(r.URL.Query().Get("source"))
	authority, aErr := parseRangeInt(r.URL.Query().Get("authority"), 1, 4, 0)
	limit, lErr := parseRangeInt(r.URL.Query().Get("limit"), 1, 50, 8)
	if qVal == "" || aErr != nil || lErr != nil {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Проверьте параметры q, authority (1..4) и limit (1..50).")
		return
	}
	candLimit := max(limit*4, 32)
	lexRows, err := dbgen.New(a.Service.db).RagSearchLexical(r.Context(), dbgen.RagSearchLexicalParams{
		Query: qVal, SourceKey: sourceKey, Authority: int16(authority), RowLimit: int32(candLimit),
	})
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		return
	}
	lexHits, metaByChunk := make([]rag.SearchHit, 0, len(lexRows)), make(map[string]RAGChunkMeta, len(lexRows))
	for _, row := range lexRows {
		cid := strconv.FormatInt(row.ID, 10)
		lexHits = append(lexHits, rag.SearchHit{
			ChunkID: cid, DocURI: row.Uri, SourceKey: row.SourceKey, Authority: int(row.Authority),
			SectionPath: row.SectionPath, Content: row.Content, Score: row.LexScore, LexicalScore: row.LexScore,
		})
		metaByChunk[cid] = RAGChunkMeta{Title: row.Title, ContentSHA256: row.ContentSha256, Trust: row.Trust}
	}
	mode, denseHits := a.Service.SearchDense(r.Context(), qVal, sourceKey, authority, candLimit, metaByChunk)
	fused := a.Service.FuseAndRerank(r.Context(), qVal, lexHits, denseHits, limit)
	hits := make([]map[string]any, 0, len(fused))
	for _, h := range fused {
		m := metaByChunk[h.ChunkID]
		title, _, _ := security.Redact(r.Context(), m.Title)
		clean := strings.Join(strings.Fields(h.Content), " ")
		if utf8.RuneCountInString(clean) > 320 {
			clean = string([]rune(clean)[:320]) + "..."
		}
		snip, _, _ := security.Redact(r.Context(), clean)
		hits = append(hits, map[string]any{
			"uri": h.DocURI, "source_key": h.SourceKey, "title": title, "section_path": h.SectionPath,
			"authority": h.Authority, "trust": m.Trust, "score": h.Score, "content_sha256": m.ContentSHA256, "snippet": snip,
		})
	}
	deskkit.WriteJSON(w, http.StatusOK, map[string]any{"mode": mode, "hits": hits})
}

func (a *RAGHandler) Read(w http.ResponseWriter, r *http.Request) {
	rawURI, section := r.URL.Query().Get("uri"), strings.TrimSpace(r.URL.Query().Get("section"))
	maxBytes, mErr := parseRangeInt(r.URL.Query().Get("max_bytes"), 1, 256<<10, 12000)
	if strings.TrimSpace(rawURI) == "" || mErr != nil {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Проверьте параметры uri и max_bytes.")
		return
	}
	address, err := resolveRAGDocumentAddress(r.Context(), rawURI)
	if err != nil {
		problem := knowledgeURIError(err)
		deskkit.WriteSecurityError(w, r, problem.HTTPStatus(), problem.Error())
		return
	}
	wantTOC := r.URL.Query().Get("toc") == "1" || strings.EqualFold(r.URL.Query().Get("toc"), "true")
	doc, fragment, err := readRAGDocument(r.Context(), dbgen.New(a.Service.db), address)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			detail := "Документ RAG не найден."
			if !address.legacy {
				detail = vernieruri.ResourceNotFound.Error()
			}
			deskkit.WriteSecurityError(w, r, http.StatusNotFound, detail)
		} else {
			deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		}
		return
	}
	content := truncateRAGUTF8(doc.RawMarkdown, maxBytes)
	switch {
	case section != "":
		secText, _, ok := rag.ReadSection(doc.RawMarkdown, section, maxBytes)
		if !ok {
			deskkit.WriteSecurityError(w, r, http.StatusNotFound, "Секция документа не найдена.")
			return
		}
		content = secText
	case wantTOC:
		content = ""
	case fragment != "":
		if secText, _, ok := rag.ReadSection(doc.RawMarkdown, fragment, maxBytes); ok {
			content = secText
		}
	}
	redTitle, _, _ := security.Redact(r.Context(), doc.Title)
	redContent, _, _ := security.Redact(r.Context(), content)
	if address.canonical == "" {
		address.canonical = doc.Uri
	}
	deskkit.WriteJSON(w, http.StatusOK, map[string]any{
		"uri": address.canonical, "title": redTitle, "content_sha256": doc.ContentSha256,
		"authority": int(doc.Authority), "trust": doc.Trust, "tainted": doc.Tainted,
		"toc": DecodeJSONSlice[rag.TOCEntry](doc.TocJson), "content": redContent,
	})
}

func readRAGDocument(ctx context.Context, q *dbgen.Queries, address ragDocumentAddress) (dbgen.RagGetDocumentByURIRow, string, error) {
	read := func(path string) (dbgen.RagGetDocumentByURIRow, error) {
		doc, err := q.RagGetDocumentByURI(ctx, "rag://"+address.sourceKey+"/"+path)
		if err == nil && (doc.SourceKey != address.sourceKey || doc.RelPath != path) {
			return dbgen.RagGetDocumentByURIRow{}, pgx.ErrNoRows
		}
		return doc, err
	}
	doc, err := read(address.path)
	if !address.legacy {
		return doc, address.fragment, err
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return doc, "", err
	}
	if base, _, hasFragment := strings.Cut(address.path, "#"); hasFragment {
		doc, err = read(base)
	}
	if address.decodedPath != "" && errors.Is(err, pgx.ErrNoRows) {
		doc, err = read(address.decodedPath)
	}
	return doc, address.fragment, err
}

func ragSourceToMap(row dbgen.RagListSourcesRow) map[string]any {
	m := map[string]any{
		"source_key": row.SourceKey, "title": row.Title, "root_path": row.RootPath,
		"authority": int(row.Authority), "trust": row.Trust,
		"include_globs": DecodeJSONSlice[string](row.IncludeGlobs),
		"doc_count":     row.DocCount, "chunk_count": row.ChunkCount, "embedded_count": row.EmbeddedCount,
	}
	if row.LastIndexedAt != nil && !row.LastIndexedAt.IsZero() {
		m["last_indexed_at"] = row.LastIndexedAt.UTC().Format(time.RFC3339)
	}
	return m
}

func parseRangeInt(raw string, minVal, maxVal, defVal int) (int, error) {
	if s := strings.TrimSpace(raw); s == "" {
		return defVal, nil
	} else if v, err := strconv.Atoi(s); err == nil && v >= minVal && v <= maxVal {
		return v, nil
	}
	return 0, errors.New("out of range")
}

func truncateRAGUTF8(s string, maxBytes int) string {
	const notice = "\n... [truncated]"
	if len(s) <= maxBytes {
		return s
	}
	budget, suffix := maxBytes-len(notice), notice
	if budget <= 0 {
		budget, suffix = maxBytes, ""
	}
	for budget > 0 && !utf8.RuneStart(s[budget]) {
		budget--
	}
	return strings.TrimRight(s[:budget], " \t\n") + suffix
}
func (a *RAGHandler) PullModel(w http.ResponseWriter, r *http.Request) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(15 * time.Minute))
	var req struct {
		Role string `json:"role"`
	}
	if r.Body != nil {
		raw, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		if err != nil || (len(strings.TrimSpace(string(raw))) > 0 && json.Unmarshal(raw, &req) != nil) {
			deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Некорректный JSON-запрос.")
			return
		}
	}
	role := strings.ToLower(strings.TrimSpace(req.Role))
	if role == "" {
		role = rag.LlamaRoleEmbed
	}
	spec, ok := rag.DefaultLlamaModelSpec(role)
	if !ok {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Поддерживаются только роли embed и rerank.")
		return
	}
	st := a.Service
	modelsDir := rag.DefaultModelsDir()
	destPath, err := st.PullModel(r.Context(), spec, modelsDir)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, rag.ErrLlamaDownloadBlocked) {
			status = http.StatusBadRequest
		}
		deskkit.WriteSecurityError(w, r, status, fmt.Sprintf("Не удалось скачать модель %s: %v", spec.ID, err))
		return
	}
	rt := a.Service.RuntimeStatus()
	modelStatus := rt.EmbedModel
	if role == rag.LlamaRoleRerank {
		modelStatus = rt.RerankModel
	}
	deskkit.WriteJSON(w, http.StatusOK, map[string]any{
		"role": role,
		"model": map[string]any{
			"id":        modelStatus.ID,
			"file":      modelStatus.File,
			"path":      destPath,
			"installed": modelStatus.Installed,
			"running":   modelStatus.Running,
			"size_mb":   modelStatus.SizeMB,
		},
		"embedder": a.Service.EmbedderStatus(r.Context()),
		"runtime":  rt,
	})
}
