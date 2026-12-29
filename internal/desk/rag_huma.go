package desk

import (
	"context"
	"net/http"
	"net/url"
	"reflect"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/orchestration/search"
	"vernier/internal/research"
)

type retrievalRawQueryKey struct{}

func retrievalRawQueryMiddleware(ctx huma.Context, next func(huma.Context)) {
	u := ctx.URL()
	next(huma.WithValue(ctx, retrievalRawQueryKey{}, u.RawQuery))
}

func retrievalRawQuery(ctx context.Context) string {
	v, _ := ctx.Value(retrievalRawQueryKey{}).(string)
	return v
}

type (
	ragListSourcesInput struct {
		DocumentsFor string `query:"documents_for" doc:"List indexed documents for a specific RAG source key"`
		Q            string `query:"q" doc:"Filter documents by path or title"`
		Limit        string `query:"limit" doc:"Page size (1..200)"`
		Offset       string `query:"offset" doc:"Pagination offset"`
	}
	ragRawBodyInput struct {
		RawBody []byte `contentType:"application/json"`
	}
	ragKeyInput struct {
		Key string `path:"key" doc:"RAG source key"`
	}
	ragSearchInput struct {
		Q         string `query:"q" doc:"Search query text"`
		Source    string `query:"source" doc:"Optional source key filter"`
		Authority string `query:"authority" doc:"Minimum authority level (1..4)"`
		Limit     string `query:"limit" doc:"Maximum hits to return (1..50)"`
	}
	ragReadInput struct {
		URI      string `query:"uri" doc:"RAG or vernier:// document URI"`
		Section  string `query:"section" doc:"Optional section heading or path"`
		MaxBytes string `query:"max_bytes" doc:"Maximum response content bytes"`
		TOC      string `query:"toc" doc:"Set to 1 or true to return table of contents only"`
	}
	researchSearchInput struct {
		RawBody []byte `contentType:"application/json"`
	}
	researchSearchOutput struct {
		IFCIntegrity       string `header:"X-VRN-IFC-Integrity"`
		IFCConfidentiality string `header:"X-VRN-IFC-Confidentiality"`
		TrustLevel         string `header:"X-VRN-Trust-Level"`
		Body               research.SearchResult
	}
	researchFetchPaperInput struct {
		ID      string `path:"id" doc:"Canonical or upstream paper identifier (e.g. arxiv:2401.00001 or URL-encoded DOI)"`
		Offline string `query:"offline" doc:"Use offline PostgreSQL FTS cache only (1/true/yes)"`
		Refresh string `query:"refresh" doc:"Force refresh from upstream providers (1/true/yes)"`
		RunID   string `query:"run_id" doc:"Work run ID for taint accounting"`
		TaskID  string `query:"task_id" doc:"Task ID for taint accounting"`
	}
	researchFetchPaperOutput struct {
		IFCIntegrity       string `header:"X-VRN-IFC-Integrity"`
		IFCConfidentiality string `header:"X-VRN-IFC-Confidentiality"`
		TrustLevel         string `header:"X-VRN-Trust-Level"`
		Body               research.FetchResult
	}
	gitFilePreviewInput struct {
		Path string `query:"path" doc:"Exact relative file path inside the Git tree"`
		Head string `query:"head" doc:"Optional 40- or 64-character Git commit SHA"`
		Repo string `query:"repo" doc:"Optional repository key"`
	}
	ragSourcesOutput      struct{ Body knowledge.RAGSourcesListResponse }
	ragUpsertSourceOutput struct{ Body knowledge.RAGUpsertSourceResponse }
	ragDeleteSourceOutput struct{ Body knowledge.RAGDeleteSourceResponse }
	ragReindexOutput      struct{ Body knowledge.RAGReindexResponse }
	ragSearchOutput       struct{ Body knowledge.RAGSearchResponse }
	ragReadOutput         struct{ Body knowledge.RAGReadResponse }
	ragPullModelOutput    struct{ Body knowledge.RAGPullModelResponse }
	ragIngestOutput       struct{ Body knowledge.RAGIngestResponse }
	ragPluginIngestOutput struct{ Body knowledge.RAGPluginIngestResponse }
	gitFilePreviewOutput  struct{ Body knowledge.GitFilePreview }
)

func registerRetrievalFeatureRoutes(reg *RouteRegistry) {
	reg.MustRegisterAPI("rag", func(api huma.API, a *App) {
		registerRAGCoreAPI(api, a)
		registerRAGIngestAPI(api, a)
	})
	reg.MustRegisterAPI("research", registerResearchAPI)
	reg.MustRegisterAPI("git-file-preview", registerGitFilePreviewAPI)
}

func registerRAGCoreAPI(api huma.API, a *App) {
	errs := []int{http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusServiceUnavailable, http.StatusInternalServerError}
	huma.Register(api, huma.Operation{
		OperationID: "list-rag-sources", Method: http.MethodGet, Path: "/api/rag/sources",
		Summary:     "List registered RAG sources and runtime status, or paginate documents for one source",
		Middlewares: huma.Middlewares{retrievalRawQueryMiddleware}, Errors: errs,
	}, func(ctx context.Context, _ *ragListSourcesInput) (*ragSourcesOutput, error) {
		out, err := callRAGHandler[knowledge.RAGSourcesListResponse](ctx, a, http.MethodGet, "/api/rag/sources", retrievalRawQuery(ctx), nil, nil, (*knowledge.RAGHandler).ListSources)
		if err != nil {
			return nil, err
		}
		return &ragSourcesOutput{Body: out}, nil
	})

	upsertBody := &huma.RequestBody{}
	huma.Register(api, huma.Operation{
		OperationID: "upsert-rag-source", Method: http.MethodPost, Path: "/api/rag/sources",
		Summary: "Create or update a RAG knowledge source directory", MaxBodyBytes: deskkit.MaxAPIBodyBytes, SkipValidateBody: true,
		RequestBody: upsertBody, Errors: errs,
	}, func(ctx context.Context, in *ragRawBodyInput) (*ragUpsertSourceOutput, error) {
		out, err := callRAGHandler[knowledge.RAGUpsertSourceResponse](ctx, a, http.MethodPost, "/api/rag/sources", "", nil, in.RawBody, (*knowledge.RAGHandler).UpsertSource)
		if err != nil {
			return nil, err
		}
		return &ragUpsertSourceOutput{Body: out}, nil
	})
	setOptionalJSONSchema[knowledge.RAGUpsertSourceRequest](api, upsertBody, "RAGUpsertSourceRequest")

	huma.Register(api, huma.Operation{
		OperationID: "delete-rag-source", Method: http.MethodDelete, Path: "/api/rag/sources/{key}",
		Summary: "Delete a RAG knowledge source and its indexed documents", Errors: errs,
	}, func(ctx context.Context, in *ragKeyInput) (*ragDeleteSourceOutput, error) {
		out, err := callRAGHandler[knowledge.RAGDeleteSourceResponse](ctx, a, http.MethodDelete, "/api/rag/sources/"+url.PathEscape(in.Key), "", map[string]string{"key": in.Key}, nil, (*knowledge.RAGHandler).DeleteSource)
		if err != nil {
			return nil, err
		}
		return &ragDeleteSourceOutput{Body: out}, nil
	})

	reindexBody := &huma.RequestBody{}
	huma.Register(api, huma.Operation{
		OperationID: "reindex-rag", Method: http.MethodPost, Path: "/api/rag/reindex",
		Summary: "Reindex one or all RAG sources and refresh embeddings", MaxBodyBytes: 64 << 10, SkipValidateBody: true,
		RequestBody: reindexBody, Errors: errs,
	}, func(ctx context.Context, in *ragRawBodyInput) (*ragReindexOutput, error) {
		out, err := callRAGHandler[knowledge.RAGReindexResponse](ctx, a, http.MethodPost, "/api/rag/reindex", "", nil, in.RawBody, (*knowledge.RAGHandler).Reindex)
		if err != nil {
			return nil, err
		}
		return &ragReindexOutput{Body: out}, nil
	})
	setOptionalJSONSchema[knowledge.RAGReindexRequest](api, reindexBody, "RAGReindexRequest")

	huma.Register(api, huma.Operation{
		OperationID: "search-rag", Method: http.MethodGet, Path: "/api/rag/search",
		Summary:     "Search indexed RAG documents with hybrid lexical + vector retrieval",
		Middlewares: huma.Middlewares{retrievalRawQueryMiddleware}, Errors: errs,
	}, func(ctx context.Context, _ *ragSearchInput) (*ragSearchOutput, error) {
		out, err := callRAGHandler[knowledge.RAGSearchResponse](ctx, a, http.MethodGet, "/api/rag/search", retrievalRawQuery(ctx), nil, nil, (*knowledge.RAGHandler).Search)
		if err != nil {
			return nil, err
		}
		if out.Hits == nil {
			out.Hits = []knowledge.RAGSearchHitItem{}
		}
		return &ragSearchOutput{Body: out}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "read-rag-document", Method: http.MethodGet, Path: "/api/rag/read",
		Summary:     "Read a RAG document or section by rag:// or vernier:// URI",
		Middlewares: huma.Middlewares{retrievalRawQueryMiddleware}, Errors: errs,
	}, func(ctx context.Context, in *ragReadInput) (*ragReadOutput, error) {
		if a == nil || a.db == nil {
			return nil, huma.Error503ServiceUnavailable("База данных недоступна.")
		}
		reqCtx := ctx
		scope := vernierURIContext(a)
		if scope.SelectedProjectID != "" && isVernierV3URI(in.URI) {
			sources, err := vernierURISources(a, ctx)
			if err != nil {
				return nil, huma.Error500InternalServerError("Не удалось прочитать источники RAG.")
			}
			scope.Projects[0].Sources = sources
			reqCtx = knowledge.WithVernierURIContext(ctx, scope)
		}
		out, err := callRAGHandler[knowledge.RAGReadResponse](reqCtx, a, http.MethodGet, "/api/rag/read", retrievalRawQuery(ctx), nil, nil, (*knowledge.RAGHandler).Read)
		if err != nil {
			return nil, err
		}
		return &ragReadOutput{Body: out}, nil
	})

	pullBody := &huma.RequestBody{}
	huma.Register(api, huma.Operation{
		OperationID: "pull-rag-model", Method: http.MethodPost, Path: "/api/rag/models/pull",
		Summary: "Download the configured local llama.cpp embedding or rerank model", MaxBodyBytes: 64 << 10, SkipValidateBody: true,
		RequestBody: pullBody, Errors: []int{http.StatusBadRequest, http.StatusForbidden, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusInternalServerError},
	}, func(ctx context.Context, in *ragRawBodyInput) (*ragPullModelOutput, error) {
		if a == nil {
			return nil, huma.Error503ServiceUnavailable("Сервер недоступен.")
		}
		res := knowledge.InvokeKnowledgeHTTP(ctx, http.MethodPost, "/api/rag/models/pull", "", nil, in.RawBody, ragHandler(a).PullModel)
		out, status, errMsg := knowledge.DecodeKnowledgeJSON[knowledge.RAGPullModelResponse](res)
		if errMsg != "" {
			return nil, huma.NewError(status, errMsg)
		}
		return &ragPullModelOutput{Body: out}, nil
	})
	setOptionalJSONSchema[knowledge.RAGPullModelRequest](api, pullBody, "RAGPullModelRequest")
}

func registerRAGIngestAPI(api huma.API, a *App) {
	errs := []int{http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusInternalServerError}

	docsBody := &huma.RequestBody{}
	huma.Register(api, huma.Operation{
		OperationID: "ingest-rag-docs", Method: http.MethodPost, Path: "/api/rag/ingest/docs",
		Summary: "Crawl and index an external documentation URL into a managed RAG source", MaxBodyBytes: 64 << 10, SkipValidateBody: true,
		RequestBody: docsBody, Errors: errs,
	}, func(ctx context.Context, in *ragRawBodyInput) (*ragIngestOutput, error) {
		return callRAGIngest(ctx, a, http.MethodPost, "/api/rag/ingest/docs", nil, in.RawBody, (*knowledge.RAGIngestHandler).IngestDocs)
	})
	setOptionalJSONSchema[knowledge.RAGDocsIngestRequest](api, docsBody, "RAGDocsIngestRequest")

	huma.Register(api, huma.Operation{
		OperationID: "sync-rag-docs-by-key", Method: http.MethodPost, Path: "/api/rag/ingest/docs/{key}/sync",
		Summary: "Re-crawl and reindex an existing managed documentation RAG source", Errors: errs,
	}, func(ctx context.Context, in *ragKeyInput) (*ragIngestOutput, error) {
		return callRAGIngest(ctx, a, http.MethodPost, "/api/rag/ingest/docs/"+url.PathEscape(in.Key)+"/sync", map[string]string{"key": in.Key}, nil, (*knowledge.RAGIngestHandler).SyncDocs)
	})

	syncBody := &huma.RequestBody{}
	huma.Register(api, huma.Operation{
		OperationID: "sync-rag-docs", Method: http.MethodPost, Path: "/api/rag/sync/docs",
		Summary: "Synchronize one or all managed documentation RAG sources", MaxBodyBytes: knowledge.RAGSyncDocsMaxBody, SkipValidateBody: true,
		RequestBody: syncBody, Errors: errs,
	}, func(ctx context.Context, in *ragRawBodyInput) (*ragIngestOutput, error) {
		return callRAGIngest(ctx, a, http.MethodPost, "/api/rag/sync/docs", nil, in.RawBody, (*knowledge.RAGIngestHandler).SyncDocsBatch)
	})
	setOptionalJSONSchema[knowledge.RAGSyncDocsRequest](api, syncBody, "RAGSyncDocsRequest")

	huma.Register(api, huma.Operation{
		OperationID: "ingest-rag-packages", Method: http.MethodPost, Path: "/api/rag/ingest/packages",
		Summary: "Index installed dependency documentation from the active repository", Errors: errs,
	}, func(ctx context.Context, _ *struct{}) (*ragIngestOutput, error) {
		return callRAGIngest(ctx, a, http.MethodPost, "/api/rag/ingest/packages", nil, nil, (*knowledge.RAGIngestHandler).IngestPackages)
	})

	folderBody := &huma.RequestBody{}
	huma.Register(api, huma.Operation{
		OperationID: "ingest-rag-folder", Method: http.MethodPost, Path: "/api/rag/ingest/folder",
		Summary: "Ingest and index a local directory or uploaded files into a managed RAG source", MaxBodyBytes: knowledge.RAGIngestMaxBody, SkipValidateBody: true,
		RequestBody: folderBody, Errors: errs,
	}, func(ctx context.Context, in *ragRawBodyInput) (*ragIngestOutput, error) {
		return callRAGIngest(ctx, a, http.MethodPost, "/api/rag/ingest/folder", nil, in.RawBody, (*knowledge.RAGIngestHandler).IngestFolder)
	})
	setOptionalJSONSchema[knowledge.RAGFolderIngestRequest](api, folderBody, "RAGFolderIngestRequest")

	pluginBody := &huma.RequestBody{}
	pluginErrs := append(errs, http.StatusGatewayTimeout)
	huma.Register(api, huma.Operation{
		OperationID: "ingest-rag-plugin", Method: http.MethodPost, Path: "/api/rag/ingest/plugin",
		Summary: "Ingest and index items from a source.provide plugin into a managed RAG source", MaxBodyBytes: knowledge.RAGPluginIngestMaxBody, SkipValidateBody: true,
		RequestBody: pluginBody, Errors: pluginErrs,
	}, func(ctx context.Context, in *ragRawBodyInput) (*ragPluginIngestOutput, error) {
		return callRAGPluginIngest(ctx, a, in.RawBody)
	})
	setOptionalJSONSchema[knowledge.RAGPluginIngestRequest](api, pluginBody, "RAGPluginIngestRequest")
}

func registerResearchAPI(api huma.API, a *App) {
	searchBody := &huma.RequestBody{}
	huma.Register(api, huma.Operation{
		OperationID:      "search-agent-research",
		Method:           http.MethodPost,
		Path:             "/api/agent/research/search",
		Summary:          "Search scientific papers across configured research providers with IFC tainting",
		MaxBodyBytes:     deskkit.MaxAPIBodyBytes,
		SkipValidateBody: true,
		RequestBody:      searchBody,
		Errors: []int{
			http.StatusBadRequest, http.StatusForbidden, http.StatusRequestEntityTooLarge,
			http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *researchSearchInput) (*researchSearchOutput, error) {
		h := search.Research{ResearchService: researchService(a)}.Handler()
		out, hdrs, status, errMsg := h.SearchHTTP(ctx, in.RawBody)
		if errMsg != "" {
			return nil, huma.NewError(status, errMsg)
		}
		return &researchSearchOutput{
			IFCIntegrity: hdrs.IFCIntegrity, IFCConfidentiality: hdrs.IFCConfidentiality,
			TrustLevel: hdrs.TrustLevel, Body: out,
		}, nil
	})
	setOptionalJSONSchema[research.SearchRequest](api, searchBody, "ResearchSearchRequest")

	huma.Register(api, huma.Operation{
		OperationID: "get-agent-research-paper",
		Method:      http.MethodGet,
		Path:        "/api/agent/research/paper/{id}",
		Summary:     "Fetch a scientific paper by arXiv, OpenAlex, Semantic Scholar, or DOI identifier",
		Errors: []int{
			http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound,
			http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *researchFetchPaperInput) (*researchFetchPaperOutput, error) {
		h := search.Research{ResearchService: researchService(a)}.Handler()
		out, hdrs, status, errMsg := h.FetchPaperHTTP(ctx, in.ID, in.Offline, in.Refresh, in.RunID, in.TaskID)
		if errMsg != "" {
			return nil, huma.NewError(status, errMsg)
		}
		return &researchFetchPaperOutput{
			IFCIntegrity: hdrs.IFCIntegrity, IFCConfidentiality: hdrs.IFCConfidentiality,
			TrustLevel: hdrs.TrustLevel, Body: out,
		}, nil
	})
}

func registerGitFilePreviewAPI(api huma.API, a *App) {
	if knowledge.GitFilePreviewPath != "/api/git/file" {
		panic("unexpected GitFilePreviewPath: " + knowledge.GitFilePreviewPath)
	}
	huma.Register(api, huma.Operation{
		OperationID: "get-git-file-preview",
		Method:      http.MethodGet,
		Path:        knowledge.GitFilePreviewPath,
		Summary:     "Read a redacted UTF-8 file blob directly from a pinned Git commit tree",
		Middlewares: huma.Middlewares{retrievalRawQueryMiddleware},
		Errors: []int{
			http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound,
			http.StatusUnprocessableEntity, http.StatusServiceUnavailable,
		},
	}, func(ctx context.Context, _ *gitFilePreviewInput) (*gitFilePreviewOutput, error) {
		preview := knowledge.GitPreview{Repo: searchFor(a).KnowledgeRepo, Project: a.project}
		res, status, errMsg := preview.ReadRawQuery(ctx, retrievalRawQuery(ctx))
		if errMsg != "" {
			return nil, huma.NewError(status, errMsg)
		}
		return &gitFilePreviewOutput{Body: res}, nil
	})
}

func setOptionalJSONSchema[T any](api huma.API, reqBody *huma.RequestBody, name string) {
	reqBody.Content["application/json"].Schema = api.OpenAPI().Components.Schemas.Schema(reflect.TypeFor[T](), true, name)
	reqBody.Required = false
}

func callRAGHandler[T any](ctx context.Context, a *App, method, path, rawQuery string, pathVals map[string]string, body []byte, fn func(*knowledge.RAGHandler, http.ResponseWriter, *http.Request)) (T, error) {
	var zero T
	if a == nil || a.db == nil {
		return zero, huma.Error503ServiceUnavailable("База данных недоступна.")
	}
	h := ragHandler(a)
	res := knowledge.InvokeKnowledgeHTTP(ctx, method, path, rawQuery, pathVals, body, func(w http.ResponseWriter, r *http.Request) {
		fn(h, w, r)
	})
	out, status, errMsg := knowledge.DecodeKnowledgeJSON[T](res)
	if errMsg != "" {
		return zero, huma.NewError(status, errMsg)
	}
	return out, nil
}

func ragIngestHandler(a *App) *knowledge.RAGIngestHandler {
	return &knowledge.RAGIngestHandler{
		RAGHandler:    ragHandler(a),
		DataDir:       a.authRoot,
		ActiveRepo:    branchesFor(a).ActiveRepo,
		PluginSources: newAppPluginSourceProvider(a),
	}
}

func callRAGIngest(ctx context.Context, a *App, method, path string, pathVals map[string]string, body []byte, fn func(*knowledge.RAGIngestHandler, http.ResponseWriter, *http.Request)) (*ragIngestOutput, error) {
	if a == nil || a.db == nil {
		return nil, huma.Error503ServiceUnavailable("База данных недоступна.")
	}
	h := ragIngestHandler(a)
	res := knowledge.InvokeKnowledgeHTTP(ctx, method, path, "", pathVals, body, func(w http.ResponseWriter, r *http.Request) {
		fn(h, w, r)
	})
	out, status, errMsg := knowledge.DecodeKnowledgeJSON[knowledge.RAGIngestResponse](res)
	if errMsg != "" {
		return nil, huma.NewError(status, errMsg)
	}
	return &ragIngestOutput{Body: out}, nil
}

func callRAGPluginIngest(ctx context.Context, a *App, body []byte) (*ragPluginIngestOutput, error) {
	if a == nil || a.db == nil {
		return nil, huma.Error503ServiceUnavailable("База данных недоступна.")
	}
	h := ragIngestHandler(a)
	res := knowledge.InvokeKnowledgeHTTP(ctx, http.MethodPost, "/api/rag/ingest/plugin", "", nil, body, h.IngestPlugin)
	out, status, errMsg := knowledge.DecodeKnowledgeJSON[knowledge.RAGPluginIngestResponse](res)
	if errMsg != "" {
		return nil, huma.NewError(status, errMsg)
	}
	return &ragPluginIngestOutput{Body: out}, nil
}
