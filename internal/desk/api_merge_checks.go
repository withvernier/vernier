package desk

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"
)

const mergeChecksReadOnlyDenyMsg = "Доступ к списку имён проверок L4 разрешён только агенту или оператору."

// AgentMergeChecksResponse exposes only registered L4 scenario names and wildcard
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

func (a *App) registerMergeChecksAPI(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "get-agent-merge-checks",
		Method:      http.MethodGet,
		Path:        "/api/agent/merge-checks",
		Summary:     "List registered L4 merge-check scenario names and wildcard status without exposing shell commands",
		Errors: []int{
			http.StatusForbidden,
			http.StatusNotFound,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *agentMergeChecksInput) (*agentMergeChecksOutput, error) {
		p := principalFromContext(ctx)
		if !p.IsAgent() && !p.IsOperator() {
			return nil, huma.Error403Forbidden(mergeChecksReadOnlyDenyMsg)
		}
		resp, err := a.listMergeCheckNames(in.Repo)
		if err != nil {
			return nil, err
		}
		return &agentMergeChecksOutput{Body: resp}, nil
	})
}

func (a *App) listMergeCheckNames(rawRepo string) (AgentMergeChecksResponse, error) {
	repoKey := strings.TrimSpace(rawRepo)
	repo, ok := a.primaryRepo()
	if repoKey != "" {
		repo, ok = a.repos[repoKey]
		if !ok {
			return AgentMergeChecksResponse{}, huma.Error404NotFound("Репозиторий проекта не найден.")
		}
	}
	if !ok {
		return AgentMergeChecksResponse{Names: []string{}}, nil
	}
	checks, err := approvedMergeChecks(repo)
	if err != nil {
		msg := "Проверьте настройку проверок L4."
		var p problem
		if errors.As(err, &p) {
			msg = p.Error()
		}
		return AgentMergeChecksResponse{
			Repo:        repo.Key,
			Names:       []string{},
			ConfigError: msg,
		}, nil
	}
	names, hasWildcard, acceptVerified := registeredMergeCheckNames(checks)
	return AgentMergeChecksResponse{
		Repo:                    repo.Key,
		Names:                   names,
		HasWildcard:             hasWildcard,
		AcceptVerifiedScenarios: acceptVerified,
	}, nil
}
