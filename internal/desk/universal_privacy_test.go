package desk

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vernier/internal/rag"
)

func TestUniversalSearchPrivateSourcesStayOutOfMCP(t *testing.T) {
	requireDeskPostgres(t)
	t.Setenv("VRN_EMBED_URL", "")
	repoDir := initTestGitRepo(t)
	writeAndCommit(t, repoDir, map[string]string{
		"openspec/specs/mail/spec.md": "# mail Specification\n\n## Layout\n\nQuasar public layout guide.\n",
	}, "seed public document")
	app, err := OpenProject(t.Context(), newTempDeskDir(t, "vrn-univ-private-"), repoDir, "main")
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	h := app.Handler(testHost)
	c := client{handler: h}
	c.read(t)
	c.post(t, Command{Action: "receive", Title: "Quasar correspondence", Body: "PrivateLetterMarker", Private: true}, http.StatusOK)
	if _, err := app.upsertContextZone(t.Context(), contextZoneUpsertRequest{
		Zone: ZonePrivate, EntityType: "memo", EntityKey: "quasar-zone",
		Title: "Quasar checklist", Body: "PrivateZoneMarker",
	}); err != nil {
		t.Fatal(err)
	}
	const query = `{"query":"quasar"}`
	code, resp := postUniversalSearch(t, h, query)
	if code != http.StatusOK || resp.Status != rag.StatusOK {
		t.Fatalf("operator HTTP %d: %+v", code, resp)
	}
	var letter, zone bool
	for _, hit := range resp.Hits {
		if hit.Private && strings.HasPrefix(hit.ID, "note:letter:") && strings.Contains(hit.Snippet, "PrivateLetterMarker") {
			letter = true
		}
		if hit.Private && hit.Code == "quasar-zone" && strings.Contains(hit.Snippet, "PrivateZoneMarker") {
			zone = true
		}
	}
	if !letter || !zone {
		t.Fatalf("expected private records for operator: %+v", resp.Hits)
	}

	assertPublic := func(body string) {
		t.Helper()
		for _, private := range []string{"PrivateLetterMarker", "PrivateZoneMarker", "Quasar correspondence", "Quasar checklist", "quasar-zone"} {
			if strings.Contains(body, private) {
				t.Fatalf("operator-only record returned outside universal search: %s", body)
			}
		}
	}
	req := httptest.NewRequest(http.MethodPost, origin+"/api/search/universal", strings.NewReader(query))
	req.Host = testHost
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("X-VRN-Actor", "agent")
	req.Header.Set("Origin", origin)
	req.Header.Set("Content-Type", "application/json")
	denied := httptest.NewRecorder()
	h.ServeHTTP(denied, req)
	if denied.Code != http.StatusForbidden {
		t.Fatalf("agent got HTTP %d", denied.Code)
	}
	assertPublic(denied.Body.String())

	rec := postMCP(t, h, map[string]any{
		"jsonrpc": "2.0", "id": 67, "method": "tools/call",
		"params": map[string]any{"name": "sdd_search_context", "arguments": map[string]any{"query": "quasar"}},
	})
	assertPublic(rec.Body.String())
	var response struct {
		Result struct {
			IsError bool           `json:"isError"`
			Content SearchResponse `json:"structuredContent"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	result := response.Result
	if rec.Code != http.StatusOK || result.IsError || result.Content.Status != rag.StatusOK || len(result.Content.Hits) == 0 || !strings.HasSuffix(result.Content.Hits[0].URI, "openspec/specs/mail/spec.md") {
		t.Fatalf("MCP missed public document: %s", rec.Body.String())
	}
}
