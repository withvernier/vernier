package knowledge

import (
	"context"
	"errors"
	"testing"

	"vernier/internal/rag"
)

func TestModelPullInvalidatesOnlyLocalCacheOnSuccess(t *testing.T) {
	service, other := NewRAGService(nil), NewRAGService(nil)
	service.vecLoaded, other.vecLoaded = true, true
	failed := errors.New("offline")
	var result error = failed
	service.SetModelPullFunc(func(_ context.Context, spec rag.LlamaModelSpec, dir string, _ func(rag.LlamaDownloadProgress)) (string, error) {
		return dir + "/" + spec.ID, result
	})
	spec := rag.LlamaModelSpec{ID: "embed"}
	if _, err := service.PullModel(t.Context(), spec, "models"); !errors.Is(err, failed) || !service.vecLoaded {
		t.Fatalf("failed pull lost cache or error: %v", err)
	}
	result = nil
	if dest, err := service.PullModel(t.Context(), spec, "models"); err != nil || dest != "models/embed" || service.vecLoaded || !other.vecLoaded {
		t.Fatalf("pull %q: %v, cache states %v %v", dest, err, service.vecLoaded, other.vecLoaded)
	}
}
