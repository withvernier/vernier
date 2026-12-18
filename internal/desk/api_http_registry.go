package desk

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"vernier/internal/openspec"
)

const httpRegistryPath = "/api/graph/http"

func init() {
	RegisterFeatureMux("http-registry", func(mux *http.ServeMux, a *App) {
		mux.HandleFunc("GET "+httpRegistryPath, a.handleHTTPRegistry)
	})
	RegisterRouteACL(RouteACLRule{Method: http.MethodGet, Path: httpRegistryPath, AllowedRoles: []PrincipalRole{RoleOperator}})
}

func (a *App) handleHTTPRegistry(w http.ResponseWriter, r *http.Request) {
	repo, ok := a.repos[a.project]
	if !ok || repo.Path == "" {
		http.Error(w, "Нет активного репозитория", http.StatusNotFound)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	registry, err := openspec.BuildHTTPRegistry(ctx, repo.Path, "")
	if err != nil {
		http.Error(w, "Не удалось построить реестр. Проверьте .vernier/http-routes.json и доступ к проекту.", http.StatusUnprocessableEntity)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(registry)
}
