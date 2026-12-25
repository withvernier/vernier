package coordination

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/coordinator"
	"vernier/internal/desk/deskkit"
)

// ReviewSubthreadTwoTierProvider supplies optional Level-1/Level-2 snapshots and HunkProvenance.
type ReviewSubthreadTwoTierProvider interface {
	LoadTwoTierGrounding(ctx context.Context, runID int64, anchor coordinator.ReviewSubthreadAnchor) (
		[]coordinator.ReviewSubthreadWriteBlobFact, []coordinator.ReviewSubthreadLiveTreeFact, *coordinator.ReviewSubthreadHunkProvenanceFact,
	)
}

// ReviewSubthreadRequest configures an ephemeral read-only advisor turn anchored on a diff.
type ReviewSubthreadRequest struct {
	TaskRef          string                            `json:"-"`
	ScopeKind        string                            `json:"scope_kind" enum:"hunk,file,decision_delta" doc:"Diff anchor granularity: hunk, file, or decision_delta"`
	Part             string                            `json:"part,omitempty" required:"false" doc:"Optional plan part filter (e.g. R1)"`
	RequestID        int64                             `json:"request_id,omitempty" required:"false" minimum:"0" doc:"Optional review_request ID anchor"`
	CompareRequestID int64                             `json:"compare_request_id,omitempty" required:"false" minimum:"0" doc:"Optional prior review_request ID for decision_delta"`
	Repo             string                            `json:"repo,omitempty" required:"false" doc:"Optional repository key"`
	TreeSHA          string                            `json:"tree_sha,omitempty" required:"false" doc:"Optional immutable tree_sha anchor"`
	FilePath         string                            `json:"file_path,omitempty" required:"false" doc:"Relative file path for hunk or file scope"`
	BlobOID          string                            `json:"blob_oid,omitempty" required:"false" doc:"Optional Git blob OID of file_path"`
	HunkHeader       string                            `json:"hunk_header,omitempty" required:"false" doc:"Optional unified diff hunk header"`
	HunkFingerprint  string                            `json:"hunk_fingerprint,omitempty" required:"false" doc:"Optional SHA-256 hunk fingerprint"`
	LineKey          string                            `json:"line_key,omitempty" required:"false" doc:"Optional line anchor key"`
	Question         string                            `json:"question" doc:"Operator question for the read-only advisor"`
	History          []coordinator.ReviewSubthreadTurn `json:"history,omitempty" required:"false" doc:"Optional ephemeral prior subthread turns"`
	ProfileID        string                            `json:"profile_id,omitempty" required:"false" doc:"Optional CLI profile ID (hardened to 0 write tools)"`
	DryRun           bool                              `json:"dry_run,omitempty" required:"false" doc:"Assemble server facts and prompt without invoking the LLM subprocess"`
}

// ReviewSubthreadResponse is the structured advisor output separating observed_fact and agent_hypothesis.
type ReviewSubthreadResponse = coordinator.ReviewSubthreadResult

type postReviewSubthreadInput struct {
	ID   string                 `path:"id" doc:"Task UUID, key (e.g. VRN-1224), or number"`
	Body ReviewSubthreadRequest `body:""`
}

type postReviewSubthreadOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         ReviewSubthreadResponse
}

func requireReviewSubthreadPrincipal(ctx context.Context) error {
	if !deskkit.PrincipalFromContext(ctx).CanReviewOrMerge() {
		return huma.Error403Forbidden("Доступ к Read-only Review Subthread ограничен ролями ревьюера проекта.")
	}
	return nil
}

func (a *Services) registerReviewSubthreadAPI(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID:  "post-task-review-subthread",
		Method:       http.MethodPost,
		Path:         "/api/tasks/{id}/review-subthread",
		Tags:         []string{"Work"},
		Summary:      "Run an ephemeral Read-only Review Subthread grounded on FactSheet, EpisodeTrace, snapshots, HunkProvenance, Evaluator, and specs (ADR-0063 §5)",
		MaxBodyBytes: deskkit.MaxAPIBodyBytes,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusUnauthorized,
			http.StatusForbidden,
			http.StatusNotFound,
			http.StatusServiceUnavailable,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *postReviewSubthreadInput) (*postReviewSubthreadOutput, error) {
		if err := requireReviewSubthreadPrincipal(ctx); err != nil {
			return nil, err
		}
		if policy := runnerRemotePolicyFromContext(ctx); policy.ExtendWriteDeadline != nil {
			_ = policy.ExtendWriteDeadline(coordinatorDryRunWriteTimeout)
		}
		req := in.Body
		req.TaskRef = in.ID
		resp, err := a.RunReviewSubthread(ctx, req)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &postReviewSubthreadOutput{CacheControl: "no-store", Body: resp}, nil
	})
}

func decodeFileBlobsMap(raw json.RawMessage) map[string]string {
	var out map[string]string
	if len(raw) <= 2 || string(raw) == "null" || json.Unmarshal(raw, &out) != nil {
		return nil
	}
	return out
}

func commitSHAFromJSON(raw json.RawMessage, repoKey string) string {
	var m map[string]string
	if len(raw) <= 2 || string(raw) == "null" || json.Unmarshal(raw, &m) != nil {
		return ""
	}
	if v := strings.TrimSpace(m[repoKey]); v != "" {
		return v
	}
	for _, v := range m {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func firstReviewNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func mapReviewSubthreadErr(err error) error {
	var subErr *coordinator.ReviewSubthreadValidationError
	if errors.As(err, &subErr) {
		return deskkit.Problem(subErr.Reason)
	}
	var intakeErr *coordinator.IntakeValidationError
	if errors.As(err, &intakeErr) {
		return deskkit.Problem(intakeErr.Reason)
	}
	return err
}
