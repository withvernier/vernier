package desk

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestOpenAPISync(t *testing.T) {
	raw, err := OpenAPISpecJSON()
	if err != nil {
		t.Fatalf("OpenAPISpecJSON: %v", err)
	}
	var want bytes.Buffer
	if err := json.Indent(&want, raw, "", "  "); err != nil {
		t.Fatalf("json.Indent: %v", err)
	}
	want.WriteByte('\n')

	specPath := filepath.Join("..", "..", "web", "openapi.json")
	got, err := os.ReadFile(specPath)
	if err != nil {
		t.Fatalf("read %s: %v", specPath, err)
	}
	if !bytes.Equal(bytes.TrimSpace(got), bytes.TrimSpace(want.Bytes())) {
		t.Fatalf("web/openapi.json is out of sync with desk.OpenAPISpecJSON(); run `make generate-api`")
	}
}
