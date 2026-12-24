package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"vernier/internal/desk/deskkit"
)

const (
	mcpTestChannel     = "726bd2aa5ae7017bd0ad69d09e783167"
	mcpTestResourceURI = "vernier://c-" + mcpTestChannel + "/-/results/QA-17"
)

type mcpExternalReaderStub struct {
	get     func(ExternalConsumerPolicy, PublishedResultQuery) (ResultLookupResponse, error)
	read    func(ExternalConsumerPolicy, string, string, int64) (ResultLookupResponse, error)
	changes func(ExternalConsumerPolicy, string, string, int) (ChangeFeedPage, error)
}

func (s mcpExternalReaderStub) GetResult(_ context.Context, policy ExternalConsumerPolicy, query PublishedResultQuery, _ time.Time) (ResultLookupResponse, error) {
	return s.get(policy, query)
}

func (s mcpExternalReaderStub) GetChannelResult(_ context.Context, policy ExternalConsumerPolicy, channel, ref string, revision int64, _ time.Time) (ResultLookupResponse, error) {
	return s.read(policy, channel, ref, revision)
}

func (s mcpExternalReaderStub) ListChanges(_ context.Context, policy ExternalConsumerPolicy, consumer, cursor string, limit int, _ time.Time) (ChangeFeedPage, error) {
	return s.changes(policy, consumer, cursor, limit)
}

func mcpTestExternalPolicy(scopes ...ConsumerScope) ExternalConsumerPolicy {
	return ExternalConsumerPolicy{
		ProjectID: "internal-project", AudienceID: "support", ConnectionID: "connection-1",
		ConsumerKind: ConsumerKindService, Scopes: scopes,
	}
}

func mcpTestExternalRequest(t *testing.T, h http.Handler, policy ExternalConsumerPolicy, body string) *httptest.ResponseRecorder {
	t.Helper()
	ctx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: mcpExternalConsumerRole, ID: "consumer-1"})
	r := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	r = r.WithContext(WithMCPExternalConsumer(ctx, policy, mcpTestChannel))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func mcpTestDecodeResult[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var response struct {
		Result *T             `json:"result"`
		Error  *jsonrpc.Error `json:"error"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &response) != nil || response.Result == nil || response.Error != nil {
		t.Fatalf("expected MCP result, got HTTP %d: %s", w.Code, w.Body)
	}
	return *response.Result
}

func TestMCPExternalToolsDiscoveryAndAuthorization(t *testing.T) {
	h := (MCP[struct{}]{}).Handler()
	const list = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	revoked := mcpTestExternalPolicy()
	revoked.Revoked = true
	for _, tc := range []struct {
		policy ExternalConsumerPolicy
		want   []string
	}{
		{mcpTestExternalPolicy(), []string{MCPToolGetResult, MCPToolListChanges}},
		{mcpTestExternalPolicy(ScopeResultRead), []string{MCPToolGetResult}},
		{mcpTestExternalPolicy(ScopeChangesRead), []string{MCPToolListChanges}},
		{revoked, nil},
		{ExternalConsumerPolicy{}, nil},
	} {
		got := mcpTestDecodeResult[mcp.ListToolsResult](t, mcpTestExternalRequest(t, h, tc.policy, list))
		var names []string
		for _, tool := range got.Tools {
			names = append(names, tool.Name)
		}
		if !slices.Equal(names, tc.want) {
			t.Fatalf("scopes %v: got tools %v, want %v", tc.policy.Scopes, names, tc.want)
		}
	}
	for _, name := range []string{"sdd_get_spec", "sdd_get_adr", "sdd_list_adrs", "sdd_get_context_pack", "sdd_search_context", "sdd_propose_note", "sdd_propose_signal", "unknown", MCPToolListChanges} {
		call := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"` + name + `","arguments":{}}}`
		for _, body := range []string{call, `[` + list + `,` + call + `]`} {
			w := mcpTestExternalRequest(t, h, mcpTestExternalPolicy(ScopeResultRead), body)
			if w.Code != http.StatusForbidden || w.Body.String() != "Forbidden\n" {
				t.Fatalf("%s: expected neutral HTTP 403, got %d: %s", name, w.Code, w.Body)
			}
		}
	}
	const get = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"sdd_get_result","arguments":{"result_ref":"QA-17"}}}`
	if w := mcpTestExternalRequest(t, h, revoked, get); w.Code != http.StatusForbidden {
		t.Fatalf("revoked lookup: HTTP %d %s", w.Code, w.Body)
	}
	if w := mcpTestExternalRequest(t, h, mcpTestExternalPolicy(), list+strings.Repeat(" ", MCPMaxBodyBytes)); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized external request: HTTP %d %s", w.Code, w.Body)
	}
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(list))
	req = req.WithContext(WithMCPExternalConsumer(t.Context(), mcpTestExternalPolicy(), mcpTestChannel))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	internal := mcpTestDecodeResult[mcp.ListToolsResult](t, w)
	if len(internal.Tools) != 6 || slices.ContainsFunc(internal.Tools, func(tool *mcp.Tool) bool {
		return tool.Name == MCPToolGetResult || tool.Name == MCPToolListChanges
	}) {
		t.Fatalf("unexpected internal discovery result: %s", w.Body)
	}
}

func TestMCPExternalToolsResultsAndChanges(t *testing.T) {
	policy := mcpTestExternalPolicy()
	result := mustProjectResult(t, basePublishedResultInput(time.Now()))
	h := (MCP[struct{}]{ExternalStore: mcpExternalReaderStub{
		get: func(p ExternalConsumerPolicy, query PublishedResultQuery) (ResultLookupResponse, error) {
			if !reflect.DeepEqual(p, policy) {
				t.Errorf("unexpected result policy: %+v", p)
			}
			switch {
			case query.ResultRef == result.ResultRef || query.ExternalKey == result.ExternalKey && query.ExternalKey != "":
				return ResultLookupResponse{Available: true, Result: &result}, nil
			case query.ResultRef == "storage-error":
				return ResultLookupResponse{}, errors.New("private storage diagnostics")
			default:
				return NeutralUnavailableResultResponse(), nil
			}
		},
		changes: func(p ExternalConsumerPolicy, consumer, cursor string, limit int) (ChangeFeedPage, error) {
			if !reflect.DeepEqual(p, policy) || consumer != "consumer-1" {
				t.Errorf("unexpected feed policy %+v or consumer %q", p, consumer)
			}
			switch cursor {
			case "":
				if limit != 0 {
					t.Errorf("default page limit: %d", limit)
				}
				return ChangeFeedPage{Mode: "snapshot", NextCursor: "opaque", Entries: []ChangeFeedEntry{}}, nil
			case "opaque":
				if limit != 5 {
					t.Errorf("requested page limit: %d", limit)
				}
				return resetRequiredPage("permissions_changed"), nil
			default:
				return ChangeFeedPage{}, errors.New("private cursor storage diagnostics")
			}
		},
	}}).Handler()
	call := func(name, args string) json.RawMessage {
		t.Helper()
		w := mcpTestExternalRequest(t, h, policy, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"`+name+`","arguments":`+args+`}}`)
		return mcpTestDecodeResult[json.RawMessage](t, w)
	}
	for _, args := range []string{`{"result_ref":"` + result.ResultRef + `"}`, `{"external_key":"` + result.ExternalKey + `"}`} {
		var got struct{ StructuredContent ResultLookupResponse }
		raw := call(MCPToolGetResult, args)
		if err := json.Unmarshal(raw, &got); err != nil || !got.StructuredContent.Available || !reflect.DeepEqual(got.StructuredContent.Result, &result) {
			t.Fatalf("lookup %s: %s (%v)", args, raw, err)
		}
	}
	unknown := call(MCPToolGetResult, `{"result_ref":"unknown"}`)
	for _, ref := range []string{"other-audience", "withdrawn", "storage-error"} {
		if got := call(MCPToolGetResult, `{"result_ref":"`+ref+`"}`); string(got) != string(unknown) {
			t.Fatalf("%s lookup differed from unknown: %s", ref, got)
		}
	}
	for args, want := range map[string]ChangeFeedPage{
		`{}`:                            {Mode: "snapshot", NextCursor: "opaque", Entries: []ChangeFeedEntry{}},
		`{"cursor":"opaque","limit":5}`: resetRequiredPage("permissions_changed"),
	} {
		var got struct{ StructuredContent ChangeFeedPage }
		raw := call(MCPToolListChanges, args)
		if err := json.Unmarshal(raw, &got); err != nil || !reflect.DeepEqual(got.StructuredContent, want) {
			t.Fatalf("feed %s: %s (%v)", args, raw, err)
		}
	}
	if got := string(call(MCPToolListChanges, `{"cursor":"broken"}`)); !strings.Contains(got, `"isError":true`) || !strings.Contains(got, `"changes_unavailable"`) || strings.Contains(got, "diagnostics") {
		t.Fatalf("expected a neutral feed error, got %s", got)
	}
}

func TestMCPExternalToolsResources(t *testing.T) {
	policy := mcpTestExternalPolicy(ScopeResultRead)
	result := mustProjectResult(t, basePublishedResultInput(time.Now()))
	reads := 0
	h := (MCP[struct{}]{ExternalStore: mcpExternalReaderStub{
		read: func(p ExternalConsumerPolicy, channel, ref string, revision int64) (ResultLookupResponse, error) {
			reads++
			if !reflect.DeepEqual(p, policy) || channel != mcpTestChannel {
				t.Errorf("read escaped scope: policy=%+v channel=%q", p, channel)
			}
			if ref != "QA-17" || revision > 3 {
				return NeutralUnavailableResultResponse(), errors.New("private revision storage diagnostics")
			}
			selected := result
			if revision != 0 {
				selected.Revision = revision
			}
			return ResultLookupResponse{Available: true, Result: &selected}, nil
		},
	}}).Handler()
	const templatesRequest = `{"jsonrpc":"2.0","id":1,"method":"resources/templates/list"}`
	list := mcpTestDecodeResult[mcp.ListResourceTemplatesResult](t, mcpTestExternalRequest(t, h, policy, templatesRequest))
	base := "vernier://c-" + mcpTestChannel + "/-/results/{result_ref}"
	if len(list.ResourceTemplates) != 2 || list.ResourceTemplates[0].URITemplate != base || list.ResourceTemplates[1].URITemplate != base+"/revisions/{revision}" {
		t.Fatalf("unexpected templates: %+v", list)
	}
	changesOnly := mcpTestExternalPolicy(ScopeChangesRead)
	list = mcpTestDecodeResult[mcp.ListResourceTemplatesResult](t, mcpTestExternalRequest(t, h, changesOnly, templatesRequest))
	if len(list.ResourceTemplates) != 0 {
		t.Fatalf("feed-only consumer saw result templates: %+v", list)
	}
	read := func(p ExternalConsumerPolicy, uri string) *httptest.ResponseRecorder {
		return mcpTestExternalRequest(t, h, p, `{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{"uri":"`+uri+`"}}`)
	}
	for _, tc := range []struct {
		uri, canonical string
		revision       int64
	}{
		{mcpTestResourceURI, mcpTestResourceURI, result.Revision},
		{mcpTestResourceURI + "/revisions/3", mcpTestResourceURI + "/revisions/3", 3},
		{"vernier://results/QA-17/revisions/3", mcpTestResourceURI + "/revisions/3", 3},
	} {
		got := mcpTestDecodeResult[mcp.ReadResourceResult](t, read(policy, tc.uri))
		var payload PublishedResult
		if len(got.Contents) != 1 || got.Contents[0].URI != tc.canonical || got.Contents[0].MIMEType != "application/json" ||
			json.Unmarshal([]byte(got.Contents[0].Text), &payload) != nil || payload.Revision != tc.revision || payload.Summary != result.Summary {
			t.Fatalf("%s: unexpected resource result %+v and projection %+v", tc.uri, got, payload)
		}
	}
	unknown := read(policy, strings.Replace(mcpTestResourceURI, "QA-17", "unknown", 1))
	var response struct{ Error *jsonrpc.Error }
	if unknown.Code != http.StatusOK || json.Unmarshal(unknown.Body.Bytes(), &response) != nil || response.Error == nil ||
		response.Error.Code != mcp.CodeResourceNotFound || response.Error.Message != NeutralResultUnavailableMessage || len(response.Error.Data) != 0 {
		t.Fatalf("unexpected neutral resource error: HTTP %d %s", unknown.Code, unknown.Body)
	}
	if got := read(policy, mcpTestResourceURI+"/revisions/4"); got.Body.String() != unknown.Body.String() {
		t.Fatalf("unavailable revision differed from unknown: %s", got.Body)
	}
	beforeDenied := reads
	revoked := policy
	revoked.Revoked = true
	for _, tc := range []struct {
		policy ExternalConsumerPolicy
		uri    string
	}{
		{revoked, mcpTestResourceURI},
		{changesOnly, mcpTestResourceURI},
		{policy, strings.Replace(mcpTestResourceURI, mcpTestChannel, strings.Repeat("1", 32), 1)},
		{policy, "vernier://self/this/-/results/QA-17"},
		{policy, mcpTestResourceURI + "/revisions/0"},
		{policy, mcpTestResourceURI + "%2Fprivate"},
	} {
		if got := read(tc.policy, tc.uri); got.Code != unknown.Code || got.Body.String() != unknown.Body.String() {
			t.Fatalf("%s: denied resource differed from unknown: HTTP %d %s", tc.uri, got.Code, got.Body)
		}
	}
	if reads != beforeDenied {
		t.Fatalf("rejected requests reached the store: %d calls", reads-beforeDenied)
	}
}
