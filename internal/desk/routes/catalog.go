package routes

import (
	"context"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/deskkit"
	"vernier/internal/openspec"
)

type httpCatalogOutput struct {
	CacheControl string                `header:"Cache-Control"`
	Body         openspec.HTTPRegistry
}

// RegisterCatalogAPI mounts GET /api/graph/http on the Huma v2 router.
func RegisterCatalogAPI(api huma.API, repoPath func() string) {
	huma.Register(api, huma.Operation{
		OperationID: "get-http-registry",
		Method:      http.MethodGet,
		Path:        "/api/graph/http",
		Summary:     "Build and read the repository HTTP route catalog",
		Errors: []int{
			http.StatusNotFound,
			http.StatusUnprocessableEntity,
			http.StatusForbidden,
		},
	}, func(ctx context.Context, _ *struct{}) (*httpCatalogOutput, error) {
		path := ""
		if repoPath != nil {
			path = repoPath()
		}
		if path == "" {
			return nil, huma.Error404NotFound("Нет активного репозитория")
		}
		buildCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		registry, err := openspec.BuildHTTPRegistry(buildCtx, path, "")
		if err != nil {
			return nil, huma.Error422UnprocessableEntity("Не удалось построить реестр. Проверьте .vernier/http-routes.json и доступ к проекту.")
		}
		return &httpCatalogOutput{
			CacheControl: "no-store",
			Body:         registry,
		}, nil
	})
}

func ServeCatalog(w http.ResponseWriter, r *http.Request, repoPath string) {
	if repoPath == "" {
		http.Error(w, "Нет активного репозитория", http.StatusNotFound)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	registry, err := openspec.BuildHTTPRegistry(ctx, repoPath, "")
	if err != nil {
		http.Error(w, "Не удалось построить реестр. Проверьте .vernier/http-routes.json и доступ к проекту.", http.StatusUnprocessableEntity)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	deskkit.WriteJSON(w, http.StatusOK, registry)
}
