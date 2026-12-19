package artifacts

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestPlanPDFDigestExcludesContent(t *testing.T) {
	repo := t.TempDir()
	dir := filepath.Join(repo, "output", "pdf")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	const content = "%PDF-1.7\nprivate document"
	if err := os.WriteFile(filepath.Join(dir, "plan.pdf"), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	files, err := ReadPDFs(repo, []string{"plan.pdf"})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || string(files[0].Content) != content {
		t.Fatal("missing PDF content for storage")
	}
	// The plan digest includes the original metadata shape, never the PDF bytes.
	b, err := json.Marshal(files)
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf(`[{"Name":"plan.pdf","Digest":"%x"}]`, sha256.Sum256([]byte(content)))
	if string(b) != want {
		t.Fatalf("plan metadata changed: %s", b)
	}
	for _, names := range [][]string{{"plan.pdf", "plan.pdf"}, {"../plan.pdf"}} {
		if _, err := ReadPDFs(repo, names); err == nil {
			t.Errorf("accepted invalid names %v", names)
		}
	}
}
