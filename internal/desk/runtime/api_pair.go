package runtime

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/deskkit"
)

type PairStartRequest struct {
	Title   string   `json:"title"`
	Paths   []string `json:"paths"`
	Root    string   `json:"root"`
	Branch  string   `json:"branch"`
	BaseSHA string   `json:"base_sha"`
	Repo    string   `json:"repo,omitempty"`
	Holder  string   `json:"holder,omitempty"`
}

type PairStartResponse struct {
	Rev          int64    `json:"rev"`
	TaskID       string   `json:"task_id"`
	TaskKey      string   `json:"task_key"`
	RunID        int64    `json:"run_id"`
	Part         string   `json:"part"`
	AllowedPaths []string `json:"allowed_paths"`
	Branch       string   `json:"branch"`
	Root         string   `json:"root"`
	BaseSHA      string   `json:"base_sha"`
}

type PairFinishRequest struct {
	RunID              int64  `json:"run_id"`
	SHA                string `json:"sha,omitempty"`
	Summary            string `json:"summary,omitempty"`
	ChecksPassed       bool   `json:"checks_passed"`
	EscalationOverride bool   `json:"escalation_override,omitempty"`
	AutoMerge          bool   `json:"auto_merge,omitempty"`
	ReflexionOK        *bool  `json:"reflexion_ok,omitempty"`
}

type PairFinishResponse struct {
	Rev               int64    `json:"rev"`
	Status            string   `json:"status"`
	EscalationReasons []string `json:"escalation_reasons,omitempty"`
	PolicyProfile     string   `json:"policy_profile,omitempty"`
	EscalationLevel   string   `json:"escalation_level,omitempty"`
	ReadyToMerge      bool     `json:"ready_to_merge,omitempty"`
	Merged            bool     `json:"merged,omitempty"`
	MergeKind         string   `json:"merge_kind,omitempty"`
	MergeError        string   `json:"merge_error,omitempty"`
	RequestID         int64    `json:"request_id"`
	TaskID            string   `json:"task_id"`
	TaskKey           string   `json:"task_key"`
	RunID             int64    `json:"run_id"`
}

type PairAbortRequest struct {
	RunID int64 `json:"run_id"`
}

type PairAbortResponse struct {
	Rev     int64  `json:"rev"`
	RunID   int64  `json:"run_id"`
	TaskID  string `json:"task_id"`
	TaskKey string `json:"task_key"`
	Status  string `json:"status"`
}

// PairService executes operator-only pair fast-track session transitions.
type PairService interface {
	PairStart(context.Context, PairStartRequest) (PairStartResponse, error)
	PairFinish(context.Context, PairFinishRequest) (PairFinishResponse, error)
	PairAbort(context.Context, PairAbortRequest) (PairAbortResponse, error)
}

type pairStartInput struct{ Body PairStartRequest }
type pairStartOutput struct{ Body PairStartResponse }
type pairFinishInput struct{ Body PairFinishRequest }
type pairFinishOutput struct{ Body PairFinishResponse }
type pairAbortInput struct{ Body PairAbortRequest }
type pairAbortOutput struct{ Body PairAbortResponse }

func RegisterPairAPI(api huma.API, service PairService) {
	errs := []int{http.StatusBadRequest, http.StatusForbidden, http.StatusConflict, http.StatusInternalServerError}
	huma.Register(api, huma.Operation{
		OperationID: "post-pair-start", Method: http.MethodPost, Path: "/api/pair/start",
		Summary: "Start an operator-only pair fast-track session", MaxBodyBytes: deskkit.MaxAPIBodyBytes, SkipValidateBody: true, Errors: errs,
	}, func(ctx context.Context, in *pairStartInput) (*pairStartOutput, error) {
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden("Режим pair доступен только оператору.")
		}
		resp, err := service.PairStart(ctx, in.Body)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &pairStartOutput{Body: resp}, nil
	})
	huma.Register(api, huma.Operation{
		OperationID: "post-pair-finish", Method: http.MethodPost, Path: "/api/pair/finish",
		Summary: "Finish an operator-only pair fast-track session", MaxBodyBytes: deskkit.MaxAPIBodyBytes, SkipValidateBody: true, Errors: errs,
	}, func(ctx context.Context, in *pairFinishInput) (*pairFinishOutput, error) {
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden("Режим pair доступен только оператору.")
		}
		resp, err := service.PairFinish(ctx, in.Body)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &pairFinishOutput{Body: resp}, nil
	})
	huma.Register(api, huma.Operation{
		OperationID: "post-pair-abort", Method: http.MethodPost, Path: "/api/pair/abort",
		Summary: "Abort an active operator-only pair session", MaxBodyBytes: deskkit.MaxAPIBodyBytes, SkipValidateBody: true, Errors: errs,
	}, func(ctx context.Context, in *pairAbortInput) (*pairAbortOutput, error) {
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden("Режим pair доступен только оператору.")
		}
		resp, err := service.PairAbort(ctx, in.Body)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &pairAbortOutput{Body: resp}, nil
	})
}
