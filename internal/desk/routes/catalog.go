package routes

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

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
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(registry)
}
