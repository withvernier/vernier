package routes

import (
	"context"
	"net/http"
	"time"

	"vernier/internal/desk/deskkit"
	"vernier/internal/openspec"
)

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
