package rag

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestEmbedderOllamaProtocol(t *testing.T) {
	var gotPath, gotModel string
	var gotInputs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		var req struct {
			Model string   `json:"model"`
			Input []string `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		gotModel = req.Model
		gotInputs = req.Input
		_ = json.NewEncoder(w).Encode(map[string]any{
			"embeddings": [][]float32{{0.1, 0.2, 0.3}, {0.4, 0.5, 0.6}},
		})
	}))
	defer srv.Close()

	emb, err := NewHTTPEmbedder(HTTPEmbedderConfig{
		BaseURL:  srv.URL,
		Model:    "bge-m3",
		Provider: EmbedProviderOllama,
	})
	if err != nil {
		t.Fatalf("NewHTTPEmbedder failed: %v", err)
	}
	if emb.ModelID() != "ollama:bge-m3" {
		t.Fatalf("unexpected ModelID: %q", emb.ModelID())
	}
	vecs, err := emb.Embed(t.Context(), []string{"первый", "второй"})
	if err != nil {
		t.Fatalf("Embed failed: %v", err)
	}
	if gotPath != "/api/embed" || gotModel != "bge-m3" || len(gotInputs) != 2 {
		t.Fatalf("unexpected ollama request: path=%q model=%q inputs=%v", gotPath, gotModel, gotInputs)
	}
	if len(vecs) != 2 || len(vecs[0]) != 3 || vecs[1][2] != 0.6 {
		t.Fatalf("unexpected vectors: %+v", vecs)
	}
}

func TestEmbedderOpenAIProtocolAndOrdering(t *testing.T) {
	var gotAuth, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		// Return out of order to verify index sorting.
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{"index": 1, "embedding": []float32{0.9, 0.1}},
				{"index": 0, "embedding": []float32{0.2, 0.8}},
			},
		})
	}))
	defer srv.Close()

	emb, err := NewHTTPEmbedder(HTTPEmbedderConfig{
		BaseURL:  srv.URL + "/v1",
		Model:    "text-embedding-3-small",
		APIKey:   "test-key-value",
		Provider: EmbedProviderAuto,
	})
	if err != nil {
		t.Fatalf("NewHTTPEmbedder failed: %v", err)
	}
	if emb.Provider() != EmbedProviderOpenAI {
		t.Fatalf("expected auto-detected openai provider, got %q", emb.Provider())
	}
	vecs, err := emb.Embed(t.Context(), []string{"a", "b"})
	if err != nil {
		t.Fatalf("Embed failed: %v", err)
	}
	if gotPath != "/v1/embeddings" || gotAuth != "Bearer test-key-value" {
		t.Fatalf("unexpected request: path=%q auth=%q", gotPath, gotAuth)
	}
	if vecs[0][0] != 0.2 || vecs[1][0] != 0.9 {
		t.Fatalf("vectors not ordered by index: %+v", vecs)
	}
}

func TestEmbedderRejectsInsecureNonLoopbackHTTPByDefault(t *testing.T) {
	if _, err := NewHTTPEmbedder(HTTPEmbedderConfig{
		BaseURL: "http://ollama:11434",
		Model:   "bge-m3",
	}); err == nil {
		t.Fatal("expected non-loopback HTTP to be rejected without AllowInsecureHTTP")
	}
	emb, err := NewHTTPEmbedder(HTTPEmbedderConfig{
		BaseURL:           "http://ollama:11434",
		Model:             "bge-m3",
		AllowInsecureHTTP: true,
	})
	if err != nil {
		t.Fatalf("expected AllowInsecureHTTP=true to allow internal docker host, got %v", err)
	}
	if emb.Provider() != EmbedProviderOllama {
		t.Fatalf("expected port 11434 to auto-detect ollama, got %q", emb.Provider())
	}
}

func TestEmbedderFromEnvUnsetReturnsNil(t *testing.T) {
	t.Setenv("VRN_EMBED_URL", "")
	t.Setenv("VRN_EMBED_MODEL", "")
	emb, err := HTTPEmbedderFromEnv()
	if err != nil || emb != nil {
		t.Fatalf("expected (nil, nil) when unset, got (%v, %v)", emb, err)
	}
}

func TestHTTPEmbedderLoadsRuntimeTimeout(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("VRN_EMBED_URL", "https://embeddings.example.invalid/v1")
	t.Setenv("VRN_EMBED_MODEL", "test-model")
	dir := filepath.Join(home, ".vernier")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	config := []byte("integrations:\n  embed_http_timeout: 4s\n")
	if err := os.WriteFile(filepath.Join(dir, "runtime.yaml"), config, 0600); err != nil {
		t.Fatal(err)
	}
	e, err := HTTPEmbedderFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if e.client.Timeout != 4*time.Second {
		t.Fatalf("unexpected HTTP embeddings timeout %v", e.client.Timeout)
	}
}
