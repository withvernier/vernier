package agentcli

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"vernier/internal/eval"
)

func writeArtifactPNG(t *testing.T, dir, name string) (string, []byte) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	img.SetRGBA(0, 0, color.RGBA{R: 12, G: 34, B: 56, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, buf.Bytes(), 0644); err != nil {
		t.Fatalf("write png: %v", err)
	}
	return p, buf.Bytes()
}

func startArtifactMockDesk(t *testing.T, repoDir, commitSHA string) (*httptest.Server, func() []map[string]any) {
	t.Helper()
	var mu sync.Mutex
	var uploaded []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/hook/binding":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"rev": 55, "project": "proj-1", "repo_root": repoDir,
				"binding": map[string]any{
					"run_id": 573, "task_id": "task-437", "task_key": "VRN-437", "task_number": 437,
					"part": "R1", "plan": 2, "phase": "implement", "verdict": "approve",
					"worktree_path": repoDir, "branch": "feat/eval-outcome", "base_sha": commitSHA, "holder": "agent",
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/check-outcome":
			_ = json.NewEncoder(w).Encode(map[string]any{"recorded": 1, "passed": true, "rev": 56, "run": 573, "part": "R1"})
		case r.Method == http.MethodPost && r.URL.Path == "/api/review-artifacts":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode review-artifacts body: %v", err)
			}
			mu.Lock()
			uploaded = append(uploaded, body)
			id := len(uploaded)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "content_url": "/api/review-artifacts/1/content"})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, func() []map[string]any {
		mu.Lock()
		defer mu.Unlock()
		out := make([]map[string]any, len(uploaded))
		copy(out, uploaded)
		return out
	}
}

func TestArtifactAttachUploadsPNGAndLog(t *testing.T) {
	repoDir, commitSHA, treeSHA := initEvalTestRepo(t)
	srv, getUploaded := startArtifactMockDesk(t, repoDir, commitSHA)
	t.Setenv("VRN_PORT", strings.TrimPrefix(srv.URL, "http://127.0.0.1:"))

	tmpDir := t.TempDir()
	pngPath, pngRaw := writeArtifactPNG(t, tmpDir, "screen.png")
	var out bytes.Buffer
	err := RunAgent(t.Context(), "vrn", []string{
		"agent", "artifact", "attach",
		"-run", "573", "-task", "VRN-437", "-part", "R1",
		"-kind", "screenshot", "-file", pngPath,
		"-caption", "After layout fix", "-group", "header", "-variant", "after", "-dir", repoDir,
	}, strings.NewReader(""), &out)
	if err != nil {
		t.Fatalf("artifact attach PNG failed: %v", err)
	}
	ups := getUploaded()
	if len(ups) != 1 || ups[0]["provenance"] != "agent_uploaded" || ups[0]["tree_sha"] != treeSHA || ups[0]["media_type"] != "image/png" {
		t.Fatalf("unexpected uploaded PNG metadata: %+v", ups)
	}
	decoded, decErr := base64.StdEncoding.DecodeString(ups[0]["content_base64"].(string))
	if decErr != nil || !bytes.Equal(decoded, pngRaw) {
		t.Fatalf("uploaded PNG bytes mismatch: err=%v", decErr)
	}

	logPath := filepath.Join(tmpDir, "run.log")
	_ = os.WriteFile(logPath, []byte("PASS ok\n"), 0644)
	out.Reset()
	if err := RunAgent(t.Context(), "vrn", []string{
		"agent", "artifact", "attach", "-request", "845", "-kind", "command_log", "-file", logPath, "-dir", repoDir,
	}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("artifact attach log failed: %v", err)
	}

	out.Reset()
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "artifact", "--help"}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("artifact --help failed: %v", err)
	}
	if !strings.Contains(out.String(), "vrn agent artifact attach") {
		t.Fatalf("unexpected artifact help:\n%s", out.String())
	}
}

func TestArtifactAttachRejectsSVGHTMLSpoofAndOversize(t *testing.T) {
	repoDir, _, _ := initEvalTestRepo(t)
	tmpDir := t.TempDir()
	svgPath := filepath.Join(tmpDir, "evil.svg")
	_ = os.WriteFile(svgPath, []byte(`<svg onload="alert(1)"/>`), 0644)
	spoofPNG := filepath.Join(tmpDir, "fake.png")
	_ = os.WriteFile(spoofPNG, []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`), 0644)
	htmlPath := filepath.Join(tmpDir, "page.html")
	_ = os.WriteFile(htmlPath, []byte(`<html><body>x</body></html>`), 0644)
	bigLog := filepath.Join(tmpDir, "huge.log")
	_ = os.WriteFile(bigLog, bytes.Repeat([]byte("a"), artifactMaxTextBytes+10), 0644)

	for _, tc := range []struct {
		name string
		args []string
	}{
		{"svg", []string{"agent", "artifact", "attach", "-run", "573", "-kind", "screenshot", "-file", svgPath, "-dir", repoDir}},
		{"spoof_png", []string{"agent", "artifact", "attach", "-run", "573", "-kind", "screenshot", "-file", spoofPNG, "-dir", repoDir}},
		{"html", []string{"agent", "artifact", "attach", "-run", "573", "-kind", "command_log", "-file", htmlPath, "-dir", repoDir}},
		{"big_log", []string{"agent", "artifact", "attach", "-run", "573", "-kind", "command_log", "-file", bigLog, "-dir", repoDir}},
	} {
		var out bytes.Buffer
		if err := RunAgent(t.Context(), "vrn", tc.args, strings.NewReader(""), &out); err == nil {
			t.Fatalf("%s: expected error, got nil", tc.name)
		}
	}
}

func TestArtifactEvaluateAutoCapturesSanitizedHarnessLog(t *testing.T) {
	repoDir, commitSHA, treeSHA := initEvalTestRepo(t)
	srv, getUploaded := startArtifactMockDesk(t, repoDir, commitSHA)
	c := mockEvalOutcomeClient(srv)

	var out bytes.Buffer
	err := c.evaluateCommand(t.Context(), []string{
		"-ref", "HEAD", "-dir", repoDir,
		"-cmd", "printf 'PASS ghp_1234567890abcdefghijklmnopqrstuvwxyz\\n'",
	}, &out)
	if err != nil {
		t.Fatalf("evaluateCommand failed: %v", err)
	}
	var cliOut evalCLIReport
	if err := json.Unmarshal(out.Bytes(), &cliOut); err != nil || !cliOut.OutcomeRecorded || !cliOut.ArtifactRecorded {
		t.Fatalf("unexpected evalCLIReport (err=%v): outcome=%v artifact=%v", err, cliOut.OutcomeRecorded, cliOut.ArtifactRecorded)
	}
	ups := getUploaded()
	if len(ups) != 1 {
		t.Fatalf("expected 1 harness artifact upload, got %d", len(ups))
	}
	art := ups[0]
	if art["kind"] != "command_log" || art["provenance"] != "harness_captured" || art["media_type"] != "text/plain" || art["tree_sha"] != treeSHA || art["task_key"] != "VRN-437" || art["part_key"] != "R1" {
		t.Fatalf("unexpected harness artifact: %+v", art)
	}
	rawLog, err := base64.StdEncoding.DecodeString(art["content_base64"].(string))
	if err != nil {
		t.Fatalf("decode content_base64: %v", err)
	}
	logStr := string(rawLog)
	if strings.Contains(logStr, "ghp_1234567890abcdefghijklmnopqrstuvwxyz") || !strings.Contains(logStr, "[REDACTED:") || !strings.Contains(logStr, "PASS") {
		t.Fatalf("unexpected sanitized log:\n%s", logStr)
	}

	huge := strings.Repeat("head-line\n", 35000) + "FINAL_TAIL_MARKER\n"
	trimmed := trimTailUTF8(huge, artifactMaxTextBytes)
	if len(trimmed) > artifactMaxTextBytes || !strings.Contains(trimmed, "FINAL_TAIL_MARKER") {
		t.Fatalf("bad tail truncation: len=%d", len(trimmed))
	}

	srv.Close()
	out.Reset()
	if err := c.evaluateCommand(t.Context(), []string{"-ref", "HEAD", "-dir", repoDir, "-cmd", "echo ok"}, &out); err != nil {
		t.Fatalf("evaluate must stay green when Desk is unreachable: %v", err)
	}
	var offlineOut evalCLIReport
	if err := json.Unmarshal(out.Bytes(), &offlineOut); err != nil || offlineOut.ArtifactRecorded {
		t.Fatalf("expected artifact_recorded=false offline (err=%v): %+v", err, offlineOut)
	}
	if c.recordEvalReportArtifact(t.Context(), repoDir, eval.Report{CommitSHA: commitSHA, TreeSHA: treeSHA, DirtyAfterEval: true, Checks: []eval.CheckResult{{Command: "echo hi", Output: "hi"}}}) {
		t.Fatal("dirty report must not record harness artifact")
	}
}
