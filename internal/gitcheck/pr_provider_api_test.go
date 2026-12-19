package gitcheck

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type prRemoteParseCase struct {
	name, url, override string
	wantProv            PRProvider
	wantHost, wantNS    string
	wantRepo, wantPath  string
	wantBase            string
}

var prRemoteParseCases = []prRemoteParseCase{
	{"gitlab ssh nested subgroup", "git@gitlab.corp.local:platform/core/service.git", "", PRProviderGitLab, "gitlab.corp.local", "platform/core", "service", "platform/core/service", "https://gitlab.corp.local"},
	{"gitlab https web mr url", "https://git.corp.local/team/app/-/merge_requests/12", "", PRProviderGitLab, "git.corp.local", "team", "app", "team/app", "https://git.corp.local"},
	{"gitlab ssh scheme", "ssh://git@git.corp.local/group/repo.git", "", PRProviderGitLab, "git.corp.local", "group", "repo", "group/repo", "https://git.corp.local"},
	{"bitbucket scm https", "https://bb.corp.local:8443/scm/PROJ/service.git", "", PRProviderBitbucket, "bb.corp.local:8443", "PROJ", "service", "PROJ/service", "https://bb.corp.local:8443"},
	{"bitbucket projects repos web url", "https://stash.corp.local/projects/CORE/repos/api/browse", "", PRProviderBitbucket, "stash.corp.local", "CORE", "api", "CORE/api", "https://stash.corp.local"},
	{"bitbucket ssh port 7999", "ssh://git@git.corp.local:7999/FIN/ledger.git", "", PRProviderBitbucket, "git.corp.local", "FIN", "ledger", "FIN/ledger", "https://git.corp.local"},
	{"corporate ssh explicit bitbucket override", "git@code.corp.local:CORE/service.git", "bitbucket", PRProviderBitbucket, "code.corp.local", "CORE", "service", "CORE/service", "https://code.corp.local"},
	{"github https", "https://github.com/octocat/hello-world.git", "", PRProviderGitHub, "github.com", "octocat", "hello-world", "octocat/hello-world", "https://api.github.com"},
	{"github enterprise override", "git@ghe.corp.local:org/tool.git", "github", PRProviderGitHub, "ghe.corp.local", "org", "tool", "org/tool", "https://ghe.corp.local/api/v3"},
}

func TestPRProviderAPIParseRemote(t *testing.T) {
	for _, tc := range prRemoteParseCases {
		t.Run(tc.name, func(t *testing.T) {
			var (
				got PRAPIRemoteInfo
				err error
			)
			if tc.override == "" {
				got, err = ParsePRRemote(tc.url)
			} else {
				got, err = ParsePRRemoteWithProvider(tc.url, tc.override)
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got.Provider != tc.wantProv || got.Host != tc.wantHost || got.Namespace != tc.wantNS ||
				got.Repo != tc.wantRepo || got.ProjectPath != tc.wantPath || got.APIBaseURL != tc.wantBase {
				t.Fatalf("got %+v, want provider=%s host=%s ns=%s repo=%s path=%s base=%s",
					got, tc.wantProv, tc.wantHost, tc.wantNS, tc.wantRepo, tc.wantPath, tc.wantBase)
			}
		})
	}

	if _, err := ParsePRRemoteWithProvider("git@host:org/repo.git", "svn"); err == nil {
		t.Fatal("expected error for unsupported provider override")
	}
	if _, err := ParsePRRemote("https://github.com/only-owner"); err == nil {
		t.Fatal("expected error for incomplete repository path")
	}
}

func TestPRProviderAPITokenLoaderHardening(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("VRN_PR_TOKEN", "")

	if _, err := LoadOperatorPRToken("gitlab.corp.local"); !errors.Is(err, ErrPRTokenNotConfigured) {
		t.Fatalf("expected ErrPRTokenNotConfigured when empty, got %v", err)
	}
	if HasOperatorPRToken("gitlab.corp.local") {
		t.Fatal("expected HasOperatorPRToken=false when unconfigured")
	}

	// Env fallback works when token file does not exist.
	t.Setenv("VRN_PR_TOKEN", "env-pat-secret-999")
	tok, err := LoadOperatorPRToken("gitlab.corp.local")
	if err != nil || tok != "env-pat-secret-999" {
		t.Fatalf("env fallback: tok=%q err=%v", tok, err)
	}

	// Create ~/.vernier/pr-tokens.json with insecure 0644 permissions -> MUST fail closed!
	vernierDir := filepath.Join(home, ".vernier")
	if err := os.MkdirAll(vernierDir, 0700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	tokenFile := filepath.Join(vernierDir, "pr-tokens.json")
	rawJSON := `{"gitlab.corp.local":"file-pat-secret-123","*":"wildcard-pat-456"}`
	if err := os.WriteFile(tokenFile, []byte(rawJSON), 0644); err != nil {
		t.Fatalf("write 0644: %v", err)
	}
	if err := os.Chmod(tokenFile, 0644); err != nil {
		t.Fatalf("chmod 0644: %v", err)
	}
	if _, err := LoadOperatorPRToken("gitlab.corp.local"); err == nil {
		t.Fatal("expected 0644 token file to be rejected fail-closed even with env set")
	} else if strings.Contains(err.Error(), "file-pat-secret-123") || strings.Contains(err.Error(), "env-pat-secret-999") {
		t.Fatalf("token leaked in permission error: %v", err)
	}

	// Tighten permissions to 0600 -> accepted.
	if err := os.Chmod(tokenFile, 0600); err != nil {
		t.Fatalf("chmod 0600: %v", err)
	}
	tok, err = LoadOperatorPRToken("gitlab.corp.local:8443")
	if err != nil || tok != "file-pat-secret-123" {
		t.Fatalf("0600 host lookup: tok=%q err=%v", tok, err)
	}
	tok, err = LoadOperatorPRToken("other.corp.local")
	if err != nil || tok != "wildcard-pat-456" {
		t.Fatalf("0600 wildcard lookup: tok=%q err=%v", tok, err)
	}
	if !HasOperatorPRToken("gitlab.corp.local") {
		t.Fatal("expected HasOperatorPRToken=true for valid 0600 file")
	}

	// Symlink token file -> MUST fail closed.
	target := filepath.Join(home, "real-tokens.json")
	if err := os.WriteFile(target, []byte(rawJSON), 0600); err != nil {
		t.Fatalf("write target: %v", err)
	}
	if err := os.Remove(tokenFile); err != nil {
		t.Fatalf("remove file: %v", err)
	}
	if err := os.Symlink(target, tokenFile); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if _, err := LoadOperatorPRToken("gitlab.corp.local"); err == nil {
		t.Fatal("expected symlink token file to be rejected fail-closed")
	}
}

func TestPRProviderAPIGitLab(t *testing.T) {
	const secretToken = "glpat-super-secret-xyz987"
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("PRIVATE-TOKEN") != secretToken {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		rawPath := r.URL.RawPath
		if rawPath == "" {
			rawPath = r.URL.Path
		}
		switch {
		case r.Method == http.MethodPost && rawPath == "/api/v4/projects/platform%2Fcore%2Fapp/merge_requests":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, "bad json", http.StatusBadRequest)
				return
			}
			if body["source_branch"] != "feat/vrn-440" || body["target_branch"] != "main" {
				http.Error(w, "bad branches", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": 9001, "iid": 42, "state": "opened",
				"title": body["title"], "web_url": "https://gitlab.corp.local/platform/core/app/-/merge_requests/42",
				"source_branch": "feat/vrn-440", "target_branch": "main",
			})
		case r.Method == http.MethodGet && rawPath == "/api/v4/projects/platform%2Fcore%2Fapp/merge_requests/42":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"state": "opened", "title": "VRN-440 API",
				"web_url":       "https://gitlab.corp.local/platform/core/app/-/merge_requests/42",
				"head_pipeline": map[string]any{"status": "success"},
			})
		case r.Method == http.MethodGet && rawPath == "/api/v4/projects/platform%2Fcore%2Fapp/merge_requests/42/approvals":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"approved_by": []map[string]any{{"user": map[string]any{"username": "lead"}}, {"user": map[string]any{"username": "sec"}}},
			})
		case r.Method == http.MethodGet && rawPath == "/api/v4/projects/platform%2Fcore%2Fapp/merge_requests/42/discussions":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"notes": []map[string]any{
						{"id": 100, "body": "assigned to @dev", "system": true},
						{
							"id": 101, "body": "Check error wrapping here.", "system": false,
							"created_at": "2026-12-17T10:00:00Z",
							"author":     map[string]any{"username": "reviewer1"},
							"position":   map[string]any{"new_path": "internal/api.go", "new_line": 77},
						},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	remote, err := ParsePRRemote("git@gitlab.corp.local:platform/core/app.git")
	if err != nil {
		t.Fatalf("ParsePRRemote: %v", err)
	}
	client, err := NewPRProviderClient(remote, secretToken, PRProviderClientConfig{
		BaseURL:          srv.URL,
		HTTPClient:       srv.Client(),
		AllowHTTPForTest: true,
	})
	if err != nil {
		t.Fatalf("NewPRProviderClient: %v", err)
	}

	ctx := context.Background()
	created, err := client.CreatePR(ctx, CreatePRRequest{
		SourceBranch: "feat/vrn-440", TargetBranch: "main", Title: "VRN-440 API", Draft: true,
	})
	if err != nil {
		t.Fatalf("CreatePR: %v", err)
	}
	if created.Number != 42 || created.State != "open" || !strings.HasPrefix(created.Title, "Draft: ") {
		t.Fatalf("unexpected created MR: %+v", created)
	}

	status, err := client.GetPRStatus(ctx, PRRef{Number: 42})
	if err != nil {
		t.Fatalf("GetPRStatus: %v", err)
	}
	if status.State != "open" || status.Approvals != 2 || status.CIStatus != "success" {
		t.Fatalf("unexpected GitLab status: %+v", status)
	}

	comments, err := client.ListPRComments(ctx, PRRef{Number: 42})
	if err != nil {
		t.Fatalf("ListPRComments: %v", err)
	}
	if len(comments) != 1 || comments[0].CommentID != "101" || comments[0].Author != "reviewer1" ||
		comments[0].FilePath != "internal/api.go" || comments[0].Line != 77 {
		t.Fatalf("unexpected GitLab comments: %+v", comments)
	}
}

func TestPRProviderAPIBitbucket(t *testing.T) {
	const secretToken = "bb-token-secret-4242"
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secretToken {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/1.0/projects/CORE/repos/service/pull-requests":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": 7, "state": "OPEN", "title": "VRN-440 BB",
				"links": map[string]any{"self": []map[string]any{{"href": "https://bb.corp.local/projects/CORE/repos/service/pull-requests/7"}}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/1.0/projects/CORE/repos/service/pull-requests/7":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": 7, "state": "OPEN", "title": "VRN-440 BB",
				"fromRef": map[string]any{"latestCommit": "deadbeef1234"},
				"reviewers": []map[string]any{
					{"approved": true, "status": "APPROVED"},
					{"approved": false, "status": "UNAPPROVED"},
				},
				"links": map[string]any{"self": []map[string]any{{"href": "https://bb.corp.local/projects/CORE/repos/service/pull-requests/7"}}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/rest/build-status/1.0/commits/deadbeef1234":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"values": []map[string]any{
					{"state": "SUCCESSFUL"},
					{"state": "INPROGRESS"},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/1.0/projects/CORE/repos/service/pull-requests/7/activities":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"values": []map[string]any{
					{"action": "APPROVED"},
					{
						"action":        "COMMENTED",
						"commentAnchor": map[string]any{"path": "pkg/handler.go", "line": 31},
						"comment": map[string]any{
							"id": 501, "text": "Please handle context timeout.", "createdDate": int64(1734430000000),
							"author": map[string]any{"slug": "alice"},
							"comments": []map[string]any{
								{"id": 502, "text": "Agreed, add test too.", "createdDate": int64(1734430060000), "author": map[string]any{"slug": "bob"}},
							},
						},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	remote, err := ParsePRRemote("https://bb.corp.local/scm/CORE/service.git")
	if err != nil {
		t.Fatalf("ParsePRRemote: %v", err)
	}
	client, err := NewPRProviderClient(remote, secretToken, PRProviderClientConfig{
		BaseURL:          srv.URL,
		HTTPClient:       srv.Client(),
		AllowHTTPForTest: true,
	})
	if err != nil {
		t.Fatalf("NewPRProviderClient: %v", err)
	}

	ctx := context.Background()
	created, err := client.CreatePR(ctx, CreatePRRequest{
		SourceBranch: "feat/x", TargetBranch: "main", Title: "VRN-440 BB",
	})
	if err != nil || created.Number != 7 || created.State != "open" {
		t.Fatalf("CreatePR Bitbucket: got %+v err=%v", created, err)
	}

	status, err := client.GetPRStatus(ctx, PRRef{Number: 7})
	if err != nil {
		t.Fatalf("GetPRStatus Bitbucket: %v", err)
	}
	if status.State != "open" || status.Approvals != 1 || status.CIStatus != "running" {
		t.Fatalf("unexpected Bitbucket status: %+v", status)
	}

	comments, err := client.ListPRComments(ctx, PRRef{Number: 7})
	if err != nil {
		t.Fatalf("ListPRComments Bitbucket: %v", err)
	}
	if len(comments) != 2 || comments[0].Author != "alice" || comments[0].FilePath != "pkg/handler.go" || comments[1].Author != "bob" {
		t.Fatalf("unexpected Bitbucket comments: %+v", comments)
	}
}

func TestPRProviderAPIGitHub(t *testing.T) {
	const secretToken = "ghp_mockTokenSecret1234567890abcdef"
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secretToken {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/repos/octo/vernier/pulls":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": 99001, "number": 15, "state": "open", "merged": false,
				"title": "VRN-440 GH", "html_url": "https://github.com/octo/vernier/pull/15",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/octo/vernier/pulls/15":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"number": 15, "state": "closed", "merged": true,
				"title": "VRN-440 GH", "html_url": "https://github.com/octo/vernier/pull/15",
				"head": map[string]any{"sha": "cafebabe5678"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/octo/vernier/pulls/15/reviews":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"state": "APPROVED", "user": map[string]any{"login": "alice"}},
				{"state": "CHANGES_REQUESTED", "user": map[string]any{"login": "alice"}},
				{"state": "APPROVED", "user": map[string]any{"login": "bob"}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/octo/vernier/commits/cafebabe5678/status":
			_ = json.NewEncoder(w).Encode(map[string]any{"state": "failure"})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/octo/vernier/pulls/15/comments":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": 701, "path": "cmd/main.go", "line": 12, "body": "Nit: rename var", "created_at": "2026-12-17T11:00:00Z", "user": map[string]any{"login": "bob"}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/octo/vernier/issues/15/comments":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": 702, "body": "General feedback", "created_at": "2026-12-17T11:05:00Z", "user": map[string]any{"login": "alice"}},
			})
		default:
			http.NotFound(w, r)
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	remote, err := ParsePRRemote("https://github.com/octo/vernier.git")
	if err != nil {
		t.Fatalf("ParsePRRemote: %v", err)
	}
	client, err := NewPRProviderClient(remote, secretToken, PRProviderClientConfig{
		BaseURL:          srv.URL,
		HTTPClient:       srv.Client(),
		AllowHTTPForTest: true,
	})
	if err != nil {
		t.Fatalf("NewPRProviderClient: %v", err)
	}

	ctx := context.Background()
	created, err := client.CreatePR(ctx, CreatePRRequest{
		SourceBranch: "feat/gh", TargetBranch: "main", Title: "VRN-440 GH",
	})
	if err != nil || created.Number != 15 || created.State != "open" {
		t.Fatalf("CreatePR GitHub: got %+v err=%v", created, err)
	}

	status, err := client.GetPRStatus(ctx, PRRef{Number: 15})
	if err != nil {
		t.Fatalf("GetPRStatus GitHub: %v", err)
	}
	if status.State != "merged" || status.Approvals != 1 || status.CIStatus != "failed" {
		t.Fatalf("unexpected GitHub status: %+v", status)
	}

	comments, err := client.ListPRComments(ctx, PRRef{Number: 15})
	if err != nil {
		t.Fatalf("ListPRComments GitHub: %v", err)
	}
	if len(comments) != 2 || comments[0].FilePath != "cmd/main.go" || comments[1].Body != "General feedback" {
		t.Fatalf("unexpected GitHub comments: %+v", comments)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestPRProviderAPISecurityAndNoTokenLeak(t *testing.T) {
	remote, err := ParsePRRemote("git@gitlab.corp.local:org/repo.git")
	if err != nil {
		t.Fatalf("ParsePRRemote: %v", err)
	}

	// Production rejects plain HTTP.
	if _, err := NewPRProviderClient(remote, "tok-123", PRProviderClientConfig{
		BaseURL: "http://127.0.0.1:9999",
	}); err == nil {
		t.Fatal("expected http:// base URL to be rejected without AllowHTTPForTest")
	}

	// Non-loopback HTTP is rejected even with AllowHTTPForTest.
	if _, err := NewPRProviderClient(remote, "tok-123", PRProviderClientConfig{
		BaseURL:          "http://gitlab.corp.local",
		AllowHTTPForTest: true,
	}); err == nil {
		t.Fatal("expected non-loopback http:// base URL to be rejected")
	}

	// Token must never leak in transport or HTTP error messages.
	const leakedToken = "super-sensitive-pat-value-XYZ999"
	client, err := NewPRProviderClient(remote, leakedToken, PRProviderClientConfig{
		BaseURL: "https://gitlab.corp.local",
		HTTPClient: &http.Client{
			Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return nil, errors.New("upstream refused header " + leakedToken)
			}),
		},
	})
	if err != nil {
		t.Fatalf("NewPRProviderClient: %v", err)
	}
	_, err = client.GetPRStatus(context.Background(), PRRef{Number: 1})
	if err == nil {
		t.Fatal("expected transport error")
	}
	if strings.Contains(err.Error(), leakedToken) {
		t.Fatalf("token leaked in error string: %v", err)
	}

	// Oversized response body is rejected via io.LimitReader.
	bigSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"title":"` + strings.Repeat("a", 512) + `"}`))
	}))
	defer bigSrv.Close()
	boundedClient, err := NewPRProviderClient(remote, leakedToken, PRProviderClientConfig{
		BaseURL:          bigSrv.URL,
		HTTPClient:       bigSrv.Client(),
		AllowHTTPForTest: true,
		MaxBodyBytes:     128,
	})
	if err != nil {
		t.Fatalf("bounded client: %v", err)
	}
	if _, err := boundedClient.GetPRStatus(context.Background(), PRRef{Number: 1}); err == nil {
		t.Fatal("expected oversized response to fail")
	}
}

func TestPRProfileCannotRedirectCredentialsAndUnscopedTokenUsesOrigin(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("VRN_PR_TOKEN", "test-origin-pat")
	const origin = "gitlab.example.invalid"
	remote, err := ParsePRRemote("https://" + origin + "/owner/repo.git")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewPRProviderClient(remote, "test-pat", PRProviderClientConfig{
		BaseURL: "https://mirror.example.invalid/api/v4",
	}); err == nil {
		t.Fatal("expected credentials to remain bound to the resolved API host")
	}
	if _, err := LoadOperatorPRTokenForRemote("mirror.example.invalid", origin); !errors.Is(err, ErrPRTokenNotConfigured) {
		t.Fatalf("unscoped token should be unavailable for an unrelated host: %v", err)
	}
	if token, err := LoadOperatorPRTokenForRemote(origin, origin); err != nil || token == "" {
		t.Fatalf("origin should still accept the legacy environment fallback: %v", err)
	}
}
