package integration_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vernier/internal/desk/artifacts"
)

func makeValidPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	if _, err := rand.Read(img.Pix); err != nil {
		t.Fatalf("rand pixels: %v", err)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

type artifactFixture struct {
	app       *App
	handler   http.Handler
	host      string
	taskID    string
	taskKey   string
	partKey   string
	runID     int64
	requestID int64
	treeSHA   string
}

func setupReviewArtifactsFixture(t *testing.T) artifactFixture {
	t.Helper()
	ctx := t.Context()
	pool, _ := initTempPGPool(t, "ctx-rev-art-")
	app := &App{db: pool, authRoot: t.TempDir()}
	if _, _, err := migrationsFor(app).migrateWithTrace(ctx); err != nil {
		t.Fatalf("migrateWithTrace: %v", err)
	}
	const (
		taskID  = "44444444-4444-4444-4444-444444444444"
		partKey = "R1"
		treeSHA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		shaHex  = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		repoKey = "repo-main"
	)
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.task(id, kind, title, owner_id) VALUES ($1, 'work', 'Artifacts Test', 'tester')", taskID)
	var num int
	if err := pool.QueryRow(ctx, "INSERT INTO ctx_next.item(task_id, repo, branch) VALUES ($1, $2, 'main') RETURNING number", taskID, repoKey).Scan(&num); err != nil {
		t.Fatalf("insert item: %v", err)
	}
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.criterion(task_id, code, revision, meaning) VALUES ($1, 'R1', 1, 'Proof')", taskID)
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.plan(task_id, rev, body_ref) VALUES ($1, 1, 'sha256:plan1')", taskID)
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.plan_part(task_id, plan_rev, part, target_branches) VALUES ($1, 1, $2, $3::jsonb)", taskID, partKey, `{"repo-main":"main"}`)
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.part_criterion(task_id, plan_rev, part, code, revision) VALUES ($1, 1, $2, 'R1', 1)", taskID, partKey)
	var planReqID int64
	if err := pool.QueryRow(ctx, "INSERT INTO ctx_next.review_request(task_id, plan_rev, part, reviewer, requested_by, artifact_ref) VALUES ($1, 1, NULL, 'operator', 'agent', 'sha256:plan1') RETURNING id", taskID).Scan(&planReqID); err != nil {
		t.Fatalf("insert plan request: %v", err)
	}
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.decision(request_id, actor_id, verdict) VALUES ($1, 'operator', 'approve')", planReqID)
	var subReqID int64
	if err := pool.QueryRow(ctx, "INSERT INTO ctx_next.review_request(task_id, plan_rev, part, reviewer, requested_by, artifact_ref, commits) VALUES ($1, 1, $2, 'operator', 'agent', 'sha256:sub1', $3::jsonb) RETURNING id", taskID, partKey, fmt.Sprintf(`{"repo-main":"%s"}`, shaHex)).Scan(&subReqID); err != nil {
		t.Fatalf("insert submit request: %v", err)
	}
	var runID int64
	if err := pool.QueryRow(ctx, "INSERT INTO ctx_next.work_run(task_id, plan_rev, part, root, branch, base_sha, ended_at, outcome, request_id) VALUES ($1, 1, $2, '/tmp/wt', 'feat/art', $3, clock_timestamp(), 'submitted', $4) RETURNING id", taskID, partKey, shaHex, subReqID).Scan(&runID); err != nil {
		t.Fatalf("insert work_run: %v", err)
	}
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.review_scenario_evidence(request_id, position, scenario, required, executed_test, status, code_sha, tree_sha, run_report) VALUES ($1, 0, 'check-1', true, 'go test', 'passed', $2, $3, 'ok')", subReqID, shaHex, treeSHA)

	const host = "127.0.0.1:8791"
	return artifactFixture{
		app:       app,
		handler:   app.Handler(host),
		host:      host,
		taskID:    taskID,
		taskKey:   fmt.Sprintf("VRN-%d", num),
		partKey:   partKey,
		runID:     runID,
		requestID: subReqID,
		treeSHA:   treeSHA,
	}
}

func (f artifactFixture) do(t *testing.T, method, path, caller string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var rdr *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		rdr = bytes.NewReader(raw)
	} else {
		rdr = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, "http://"+f.host+path, rdr)
	req.Host = f.host
	req.Header.Set("Origin", "http://"+f.host)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	switch caller {
	case "agent":
		req.Header.Set("X-VRN-Desk", "1")
		req.Header.Set("X-VRN-Actor", "agent")
	case "operator":
		req.Header.Set("Authorization", "Bearer "+f.app.OperatorToken())
	case "operator-img":
		req.AddCookie(&http.Cookie{Name: operatorSessionCookieName, Value: credentials(f.app).ExpectedSessionCookie(f.host)})
	case "connector":
		req.Header.Set("Authorization", "Bearer "+f.app.ConnectorToken())
	case "cross-site":
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		req.AddCookie(&http.Cookie{Name: operatorSessionCookieName, Value: credentials(f.app).ExpectedSessionCookie(f.host)})
	case "unknown":
		req.Header.Set("X-VRN-Desk", "1")
	default:
		t.Fatalf("unknown caller %q", caller)
	}
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

func (f artifactFixture) mustPostArtifact(t *testing.T, caller string, body map[string]any) artifacts.Record {
	t.Helper()
	rec := f.do(t, http.MethodPost, "/api/review-artifacts", caller, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/review-artifacts (%s): got %d (%s)", caller, rec.Code, rec.Body.String())
	}
	var dto artifacts.Record
	if err := json.Unmarshal(rec.Body.Bytes(), &dto); err != nil {
		t.Fatalf("decode artifacts.Record: %v", err)
	}
	return dto
}

func TestReviewArtifactsLifecycleLinkingAndHeaders(t *testing.T) {
	f := setupReviewArtifactsFixture(t)
	pngBytes := makeValidPNG(t, 16, 16)
	pngB64 := base64.StdEncoding.EncodeToString(pngBytes)

	logDTO := f.mustPostArtifact(t, "agent", map[string]any{
		"run_id": f.runID, "tree_sha": f.treeSHA, "kind": "command_log",
		"provenance": "harness_captured", "caption": "go test -race ./internal/desk: PASS",
		"media_type": "text/plain", "content_text": "ok  vernier/internal/desk 0.42s\n",
	})
	if logDTO.ID <= 0 || logDTO.Provenance != "harness_captured" || logDTO.TaskKey != f.taskKey || logDTO.PartKey != f.partKey || logDTO.ContentURL != fmt.Sprintf("/api/review-artifacts/%d/content", logDTO.ID) {
		t.Fatalf("unexpected logDTO: %+v", logDTO)
	}
	beforeDTO := f.mustPostArtifact(t, "agent", map[string]any{
		"request_id": f.requestID, "tree_sha": f.treeSHA, "kind": "screenshot",
		"provenance": "agent_uploaded", "caption": "Header before",
		"group_key": "header-layout", "variant": "before", "media_type": "image/png", "content_base64": pngB64,
	})
	afterDTO := f.mustPostArtifact(t, "operator", map[string]any{
		"task_key": f.taskKey, "part_key": f.partKey, "tree_sha": f.treeSHA, "kind": "screenshot",
		"provenance": "agent_uploaded", "caption": "Header after",
		"group_key": "header-layout", "variant": "after", "media_type": "image/png", "content_base64": pngB64,
	})
	if beforeDTO.BlobSHA256 != afterDTO.BlobSHA256 {
		t.Fatalf("content-addressed dedup mismatch: %s vs %s", beforeDTO.BlobSHA256, afterDTO.BlobSHA256)
	}

	recList := f.do(t, http.MethodGet, fmt.Sprintf("/api/review-artifacts?request_id=%d", f.requestID), "operator", nil)
	if recList.Code != http.StatusOK {
		t.Fatalf("GET list by request_id: got %d (%s)", recList.Code, recList.Body.String())
	}
	var listResp struct {
		Artifacts []artifacts.Record `json:"artifacts"`
	}
	if err := json.Unmarshal(recList.Body.Bytes(), &listResp); err != nil || len(listResp.Artifacts) != 3 {
		t.Fatalf("listResp err=%v len=%d", err, len(listResp.Artifacts))
	}

	recImg := f.do(t, http.MethodGet, beforeDTO.ContentURL, "operator-img", nil)
	if recImg.Code != http.StatusOK || !bytes.Equal(recImg.Body.Bytes(), pngBytes) {
		t.Fatalf("GET content operator-img: code=%d len=%d", recImg.Code, recImg.Body.Len())
	}
	for k, want := range map[string]string{
		"Content-Type":            "image/png",
		"X-Content-Type-Options":  "nosniff",
		"Content-Security-Policy": "default-src 'none'",
		"Cache-Control":           "private, max-age=300",
	} {
		if got := recImg.Header().Get(k); got != want {
			t.Fatalf("%s = %q, want %q", k, got, want)
		}
	}

	for _, tc := range [][3]string{
		{http.MethodGet, beforeDTO.ContentURL, "connector"},
		{http.MethodGet, beforeDTO.ContentURL, "unknown"},
		{http.MethodGet, beforeDTO.ContentURL, "cross-site"},
		{http.MethodPost, "/api/review-artifacts", "connector"},
		{http.MethodPost, "/api/review-artifacts", "unknown"},
	} {
		if rec := f.do(t, tc[0], tc[1], tc[2], nil); rec.Code != http.StatusForbidden {
			t.Fatalf("%s %s (%s): got %d, want 403", tc[0], tc[1], tc[2], rec.Code)
		}
	}
}

func TestReviewArtifactsSecurityMIMEAndScrubbing(t *testing.T) {
	f := setupReviewArtifactsFixture(t)

	// 1. Reject SVG, HTML, spoofed PNG magic bytes, invalid JSON, bad tree_sha.
	badPayloads := []struct {
		name string
		body map[string]any
	}{
		{"svg_mime", map[string]any{"run_id": f.runID, "tree_sha": f.treeSHA, "kind": "screenshot", "media_type": "image/svg+xml", "content_base64": base64.StdEncoding.EncodeToString([]byte(`<svg onload="alert(1)"/>`))}},
		{"html_mime", map[string]any{"run_id": f.runID, "tree_sha": f.treeSHA, "kind": "command_log", "media_type": "text/html", "content_text": "<script>alert(1)</script>"}},
		{"spoofed_png", map[string]any{"run_id": f.runID, "tree_sha": f.treeSHA, "kind": "screenshot", "media_type": "image/png", "content_base64": base64.StdEncoding.EncodeToString([]byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`))}},
		{"spoofed_jpeg", map[string]any{"run_id": f.runID, "tree_sha": f.treeSHA, "kind": "screenshot", "media_type": "image/jpeg", "content_base64": base64.StdEncoding.EncodeToString([]byte("<html>not jpeg</html>"))}},
		{"spoofed_webp", map[string]any{"run_id": f.runID, "tree_sha": f.treeSHA, "kind": "screenshot", "media_type": "image/webp", "content_base64": base64.StdEncoding.EncodeToString([]byte("RIFFxxxxNOTW"))}},
		{"invalid_json", map[string]any{"run_id": f.runID, "tree_sha": f.treeSHA, "kind": "http_trace", "media_type": "application/json", "content_text": "{broken"}},
		{"bad_tree_sha", map[string]any{"run_id": f.runID, "tree_sha": "not-a-sha", "kind": "command_log", "media_type": "text/plain", "content_text": "ok"}},
		{"text_over_256k", map[string]any{"run_id": f.runID, "tree_sha": f.treeSHA, "kind": "command_log", "media_type": "text/plain", "content_text": strings.Repeat("a", artifacts.MaxTextBytes+1)}},
	}
	for _, tc := range badPayloads {
		rec := f.do(t, http.MethodPost, "/api/review-artifacts", "agent", tc.body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: got %d, want 400 (body=%s)", tc.name, rec.Code, rec.Body.String())
		}
	}

	// 2. Large (>128 KiB, <=2 MiB) valid PNG succeeds through securityMiddleware 4 MiB cap.
	bigPNG := makeValidPNG(t, 420, 420)
	if len(bigPNG) <= maxAPIBodyBytes {
		t.Fatalf("expected test PNG > 128 KiB, got %d bytes", len(bigPNG))
	}
	recBig := f.do(t, http.MethodPost, "/api/review-artifacts", "agent", map[string]any{
		"run_id":         f.runID,
		"tree_sha":       f.treeSHA,
		"kind":           "screenshot",
		"provenance":     "agent_uploaded",
		"caption":        "Large screenshot",
		"media_type":     "image/png",
		"content_base64": base64.StdEncoding.EncodeToString(bigPNG),
	})
	if recBig.Code != http.StatusOK {
		t.Fatalf("POST >128KiB PNG: got %d (%s)", recBig.Code, recBig.Body.String())
	}

	// 3. IFC secret & PII scrubbing BEFORE persisting to desk_blobs (plain text + JSON).
	secretLog := strings.Join([]string{
		"Authorization: Bearer super_secret_bearer_token_987654321",
		"Cookie: ctx_operator_session=deadbeefcafe123456",
		"GITHUB_TOKEN=ghp_1234567890abcdefghijklmnopqrstuvwxyz",
		"DSN=postgres://admin:hunter2@db.internal:5432/app",
		"contact=alice.smith@corp.example.com",
		"PASS ok",
	}, "\n")
	recScrub := f.do(t, http.MethodPost, "/api/review-artifacts", "agent", map[string]any{
		"run_id":       f.runID,
		"tree_sha":     f.treeSHA,
		"kind":         "http_trace",
		"provenance":   "agent_uploaded",
		"caption":      "Trace for alice.smith@corp.example.com",
		"media_type":   "text/plain",
		"content_text": secretLog,
	})
	if recScrub.Code != http.StatusOK {
		t.Fatalf("POST secretLog: got %d (%s)", recScrub.Code, recScrub.Body.String())
	}
	var scrubDTO artifacts.Record
	if err := json.Unmarshal(recScrub.Body.Bytes(), &scrubDTO); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(scrubDTO.Caption, "alice.smith@corp.example.com") {
		t.Fatalf("caption PII not scrubbed: %q", scrubDTO.Caption)
	}
	var storedRaw []byte
	if err := f.app.db.QueryRow(context.Background(), "SELECT data FROM ctx_next.desk_blobs WHERE sha256 = $1", scrubDTO.BlobSHA256).Scan(&storedRaw); err != nil {
		t.Fatalf("query desk_blobs: %v", err)
	}
	storedText := string(storedRaw)
	for _, leak := range []string{"super_secret_bearer_token_987654321", "deadbeefcafe123456", "ghp_1234567890abcdefghijklmnopqrstuvwxyz", "hunter2", "alice.smith@corp.example.com"} {
		if strings.Contains(storedText, leak) {
			t.Fatalf("secret/PII leaked into desk_blobs (%q):\n%s", leak, storedText)
		}
	}
	if !strings.Contains(storedText, "[REDACTED:") || !strings.Contains(storedText, "PASS ok") {
		t.Fatalf("unexpected scrubbed text:\n%s", storedText)
	}

	// JSON trace remains valid JSON after scrubbing.
	recJSON := f.do(t, http.MethodPost, "/api/review-artifacts", "agent", map[string]any{
		"run_id":       f.runID,
		"tree_sha":     f.treeSHA,
		"kind":         "http_trace",
		"provenance":   "agent_uploaded",
		"media_type":   "application/json",
		"content_text": `{"status":200,"password":"my-secret-password","authorization":"Bearer abcdef123456789","user":"bob@example.org"}`,
	})
	if recJSON.Code != http.StatusOK {
		t.Fatalf("POST json trace: got %d (%s)", recJSON.Code, recJSON.Body.String())
	}
	var jsonDTO artifacts.Record
	_ = json.Unmarshal(recJSON.Body.Bytes(), &jsonDTO)
	recJSONContent := f.do(t, http.MethodGet, jsonDTO.ContentURL, "operator", nil)
	if recJSONContent.Code != http.StatusOK || !json.Valid(recJSONContent.Body.Bytes()) {
		t.Fatalf("scrubbed JSON invalid (code=%d): %s", recJSONContent.Code, recJSONContent.Body.String())
	}
	for _, leak := range []string{"my-secret-password", "abcdef123456789", "bob@example.org"} {
		if strings.Contains(recJSONContent.Body.String(), leak) {
			t.Fatalf("JSON secret/PII leaked (%q): %s", leak, recJSONContent.Body.String())
		}
	}
}

func TestReviewArtifactsPerScopeLimit12(t *testing.T) {
	f := setupReviewArtifactsFixture(t)
	for i := 1; i <= artifacts.MaxPerScope; i++ {
		rec := f.do(t, http.MethodPost, "/api/review-artifacts", "agent", map[string]any{
			"request_id":   f.requestID,
			"tree_sha":     f.treeSHA,
			"kind":         "terminal_capture",
			"provenance":   "agent_uploaded",
			"caption":      fmt.Sprintf("Artifact #%d", i),
			"media_type":   "text/plain",
			"content_text": fmt.Sprintf("line %d\n", i),
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("upload #%d failed: got %d (%s)", i, rec.Code, rec.Body.String())
		}
	}
	rec13 := f.do(t, http.MethodPost, "/api/review-artifacts", "agent", map[string]any{
		"request_id":   f.requestID,
		"tree_sha":     f.treeSHA,
		"kind":         "terminal_capture",
		"provenance":   "agent_uploaded",
		"caption":      "Artifact #13",
		"media_type":   "text/plain",
		"content_text": "overflow\n",
	})
	if rec13.Code != http.StatusTooManyRequests {
		t.Fatalf("13th artifact: got %d, want 429 (%s)", rec13.Code, rec13.Body.String())
	}
}
