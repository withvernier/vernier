package prpublish

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vernier/internal/runtimeconfig"
)

func TestGiteaRemoteDetectionAndCreatePRURL(t *testing.T) {
	cases := []struct {
		name      string
		url       string
		override  string
		cfg       runtimeconfig.Integrations
		wantHost  string
		wantOwner string
		wantRepo  string
		wantAPI   string
	}{
		{
			name:      "gitea_auto_https",
			url:       "https://gitea.corp.local/platform/vernier.git",
			wantHost:  "gitea.corp.local",
			wantOwner: "platform",
			wantRepo:  "vernier",
			wantAPI:   "https://gitea.corp.local",
		},
		{
			name:      "codeberg_auto_ssh",
			url:       "git@codeberg.org:alice/demo.git",
			wantHost:  "codeberg.org",
			wantOwner: "alice",
			wantRepo:  "demo",
			wantAPI:   "https://codeberg.org",
		},
		{
			name:      "explicit_override",
			url:       "ssh://git@git.internal/team/service.git",
			override:  "gitea",
			wantHost:  "git.internal",
			wantOwner: "team",
			wantRepo:  "service",
			wantAPI:   "https://git.internal",
		},
		{
			name: "configured_pr_hosts",
			url:  "https://code.company.internal/core/api.git",
			cfg: runtimeconfig.Integrations{
				PRHosts: map[string]runtimeconfig.PRHost{
					"code.company.internal": {
						Provider: string(ProviderGitea),
						APIBase:  "https://code.company.internal/api/v1",
					},
				},
			},
			wantHost:  "code.company.internal",
			wantOwner: "core",
			wantRepo:  "api",
			wantAPI:   "https://code.company.internal/api/v1",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			info, err := ParsePRRemoteWithProfile(tc.url, tc.override, tc.cfg)
			if err != nil {
				t.Fatalf("ParsePRRemoteWithProfile(%q): %v", tc.url, err)
			}
			if info.Provider != ProviderGitea || info.Host != tc.wantHost || info.Namespace != tc.wantOwner || info.Repo != tc.wantRepo || info.APIBaseURL != tc.wantAPI {
				t.Fatalf("got %+v", info)
			}
		})
	}

	pubRemote := ParsePRRemoteURL("origin", "https://gitea.corp.local/platform/vernier.git")
	if pubRemote.Provider != PRProviderGitea || pubRemote.Project != "platform" || pubRemote.Repo != "vernier" {
		t.Fatalf("ParsePRRemoteURL = %+v", pubRemote)
	}
	createURL := BuildCreatePRURL(pubRemote, "feat/vrn-937", "main", "Title", "Desc")
	wantURL := "https://gitea.corp.local/platform/vernier/compare/main...feat/vrn-937"
	if createURL != wantURL {
		t.Fatalf("BuildCreatePRURL = %q, want %q", createURL, wantURL)
	}
}

func newMockGiteaServer(t *testing.T, wantTok string, seen *[]string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "token "+wantTok {
			t.Errorf("Authorization header = %q, want %q", got, "token "+wantTok)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		*seen = append(*seen, r.Method+" "+r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		handleMockGiteaRoute(t, w, r)
	}))
}

func handleMockGiteaRoute(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/repos/team/app/pulls":
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode create body: %v", err)
		}
		if body["head"] != "feat/identity" || body["base"] != "main" {
			t.Errorf("unexpected create payload: %+v", body)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": 901, "number": 42, "state": "open", "title": body["title"],
			"html_url": "https://gitea.local/team/app/pulls/42",
			"head":     map[string]any{"ref": "feat/identity", "sha": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
			"base":     map[string]any{"ref": "main"},
		})
	case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/repos/team/app/pulls/42":
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": 901, "number": 42, "state": "open", "title": body["title"],
			"html_url": "https://gitea.local/team/app/pulls/42",
			"head":     map[string]any{"ref": "feat/identity"},
			"base":     map[string]any{"ref": "main"},
		})
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/repos/team/app/pulls":
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{
				"id": 901, "number": 42, "state": "open", "title": "Updated PR",
				"html_url": "https://gitea.local/team/app/pulls/42",
				"head":     map[string]any{"ref": "feat/identity"},
				"base":     map[string]any{"ref": "main"},
			},
			{
				"id": 902, "number": 43, "state": "open", "title": "Other PR",
				"html_url": "https://gitea.local/team/app/pulls/43",
				"head":     map[string]any{"ref": "feat/other"},
				"base":     map[string]any{"ref": "main"},
			},
		})
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/repos/team/app/pulls/42":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": 901, "number": 42, "state": "open", "title": "Updated PR",
			"html_url": "https://gitea.local/team/app/pulls/42",
			"head":     map[string]any{"sha": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
		})
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/repos/team/app/pulls/42/reviews":
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"state": "APPROVED", "user": map[string]any{"username": "alice"}},
			{"state": "REQUEST_CHANGES", "user": map[string]any{"username": "bob"}},
		})
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/repos/team/app/commits/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/status":
		_ = json.NewEncoder(w).Encode(map[string]any{"state": "success"})
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/repos/team/app/issues/42/comments":
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"id": 77, "body": "Looks good!", "user": map[string]any{"username": "alice"}, "created_at": "2026-12-22T10:00:00Z"},
		})
	default:
		t.Errorf("unexpected Gitea request: %s %s", r.Method, r.URL.RequestURI())
		w.WriteHeader(http.StatusNotFound)
	}
}

func TestGiteaPRProviderClientCreateUpdateListStatusComments(t *testing.T) {
	const wantTok = "gitea_tok_abc123"
	var seen []string

	srv := newMockGiteaServer(t, wantTok, &seen)
	defer srv.Close()

	remote, err := ParsePRRemote("https://gitea.local/team/app.git")
	if err != nil {
		t.Fatalf("ParsePRRemote: %v", err)
	}
	client, err := NewPRProviderClient(remote, wantTok, PRProviderClientConfig{
		BaseURL:          srv.URL + "/api/v1",
		AllowHTTPForTest: true,
	})
	if err != nil {
		t.Fatalf("NewPRProviderClient: %v", err)
	}

	created, err := client.CreatePR(t.Context(), CreatePRRequest{
		SourceBranch: "feat/identity",
		TargetBranch: "main",
		Title:        "Identity support",
		Description:  "Adds Gitea",
		Draft:        true,
	})
	if err != nil {
		t.Fatalf("CreatePR: %v", err)
	}
	if created.Number != 42 || created.Provider != "gitea" || !strings.HasPrefix(created.Title, "WIP: ") {
		t.Fatalf("unexpected created PR: %+v", created)
	}

	updated, err := client.UpdatePR(t.Context(), PRRef{Number: 42}, UpdatePRRequest{Title: "Updated PR", Description: "Ready"})
	if err != nil || updated.Title != "Updated PR" {
		t.Fatalf("UpdatePR = (%+v, %v)", updated, err)
	}

	listed, err := client.ListPRs(t.Context(), ListPRsOptions{State: "open", SourceBranch: "feat/identity"})
	if err != nil || len(listed) != 1 || listed[0].Number != 42 {
		t.Fatalf("ListPRs = (%+v, %v)", listed, err)
	}

	status, err := client.GetPRStatus(t.Context(), PRRef{Number: 42})
	if err != nil || status.Approvals != 1 || status.CIStatus != "success" || status.State != "open" {
		t.Fatalf("GetPRStatus = (%+v, %v)", status, err)
	}

	comments, err := client.ListPRComments(t.Context(), PRRef{Number: 42})
	if err != nil || len(comments) != 1 || comments[0].Author != "alice" || comments[0].Body != "Looks good!" {
		t.Fatalf("ListPRComments = (%+v, %v)", comments, err)
	}

	if len(seen) != 7 {
		t.Fatalf("expected 7 Gitea API calls, got %d: %v", len(seen), seen)
	}
}
