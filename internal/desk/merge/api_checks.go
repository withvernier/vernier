package merge

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/mergepolicy"
	"vernier/internal/gitcheck"
)

const mergeChecksReadOnlyDenyMsg = "Доступ к списку имён проверок A4 разрешён только агенту или оператору."

// AgentMergeChecksResponse exposes only registered A4 scenario names and wildcard
// metadata. Shell commands are intentionally omitted from the response model.
type AgentMergeChecksResponse struct {
	Repo                    string   `json:"repo,omitempty"`
	Names                   []string `json:"names"`
	HasWildcard             bool     `json:"has_wildcard"`
	AcceptVerifiedScenarios bool     `json:"accept_verified_scenarios,omitempty"`
	ConfigError             string   `json:"config_error,omitempty"`
}

type agentMergeChecksInput struct {
	Repo string `query:"repo" required:"false" doc:"Optional repository key (defaults to the active project repository)"`
}

type agentMergeChecksOutput struct {
	Body AgentMergeChecksResponse
}

func RegisterChecksAPI(api huma.API, primary func() (gitcheck.Repository, bool), repos map[string]gitcheck.Repository) {
	huma.Register(api, huma.Operation{
		OperationID: "get-agent-merge-checks",
		Method:      http.MethodGet,
		Path:        "/api/agent/merge-checks",
		Summary:     "List registered A4 merge-check scenario names and wildcard status without exposing shell commands",
		Errors: []int{
			http.StatusForbidden,
			http.StatusNotFound,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *agentMergeChecksInput) (*agentMergeChecksOutput, error) {
		p := deskkit.PrincipalFromContext(ctx)
		if !p.IsAgent() && !p.IsOperator() {
			return nil, huma.Error403Forbidden(mergeChecksReadOnlyDenyMsg)
		}
		resp, err := listMergeCheckNames(in.Repo, primary, repos)
		if err != nil {
			return nil, err
		}
		return &agentMergeChecksOutput{Body: resp}, nil
	})
}

func listMergeCheckNames(rawRepo string, primary func() (gitcheck.Repository, bool), repos map[string]gitcheck.Repository) (AgentMergeChecksResponse, error) {
	repoKey := strings.TrimSpace(rawRepo)
	repo, ok := primary()
	if repoKey != "" {
		repo, ok = repos[repoKey]
		if !ok {
			return AgentMergeChecksResponse{}, huma.Error404NotFound("Репозиторий проекта не найден.")
		}
	}
	if !ok {
		return AgentMergeChecksResponse{Names: []string{}}, nil
	}
	checks, err := ApprovedChecks(repo)
	if err != nil {
		msg := "Проверьте настройку проверок A4."
		var p deskkit.Problem
		if errors.As(err, &p) {
			msg = p.Error()
		}
		return AgentMergeChecksResponse{
			Repo:        repo.Key,
			Names:       []string{},
			ConfigError: msg,
		}, nil
	}
	names, hasWildcard, acceptVerified := RegisteredCheckNames(checks)
	return AgentMergeChecksResponse{
		Repo:                    repo.Key,
		Names:                   names,
		HasWildcard:             hasWildcard,
		AcceptVerifiedScenarios: acceptVerified,
	}, nil
}
func RegisteredCheckNames(checks map[string]mergepolicy.Check) (names []string, hasWildcard bool, acceptVerified bool) {
	names = make([]string, 0, len(checks))
	for name, check := range checks {
		if name == "*" {
			hasWildcard = true
			acceptVerified = check.AcceptVerified
			continue
		}
		names = append(names, name)
	}
	slices.Sort(names)
	return names, hasWildcard, acceptVerified
}
