package onboarding

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/deskkit"
)

const onboardingOperatorOnlyMsg = "Управление онбордингом и настройкой среды доступно только оператору."

type onboardingBody[T any] struct {
	Body T
}

func registerOnboardingPost[Req, Resp any](api huma.API, op huma.Operation, action func(context.Context, Req) (Resp, error)) {
	op.MaxBodyBytes = deskkit.MaxAPIBodyBytes
	op.SkipValidateBody = true
	op.Errors = []int{
		http.StatusBadRequest,
		http.StatusForbidden,
		http.StatusConflict,
		http.StatusInternalServerError,
	}

	huma.Register(api, op, func(ctx context.Context, in *onboardingBody[Req]) (*onboardingBody[Resp], error) {
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden(onboardingOperatorOnlyMsg)
		}
		res, err := action(ctx, in.Body)
		if err != nil {
			return nil, mapOnboardingError(err)
		}
		return &onboardingBody[Resp]{Body: res}, nil
	})
}

func mapOnboardingError(err error) error {
	var invalid ValidationError
	if errors.As(err, &invalid) {
		return deskkit.MapAPIError(deskkit.Problem(invalid))
	}
	return deskkit.MapAPIError(err)
}

func RegisterAPI(api huma.API, service *Service) {
	huma.Register(api, huma.Operation{
		OperationID: "get-onboarding-status",
		Method:      http.MethodGet,
		Path:        "/api/onboarding/status",
		Summary:     "Read-only diagnostic snapshot of CLI, skills, runners, repository readiness, and preparation task (operator-only)",
		Errors:      []int{http.StatusForbidden, http.StatusInternalServerError},
	}, func(ctx context.Context, _ *struct{}) (*onboardingBody[OnboardingStatusResponse], error) {
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden(onboardingOperatorOnlyMsg)
		}
		res, err := service.Status(ctx)
		if err != nil {
			return nil, mapOnboardingError(err)
		}
		return &onboardingBody[OnboardingStatusResponse]{Body: res}, nil
	})

	registerOnboardingPost(api, huma.Operation{
		OperationID: "post-onboarding-setup-skills",
		Method:      http.MethodPost,
		Path:        "/api/onboarding/setup-skills",
		Summary:     "Explicitly install/sync Vernier skills and rules and non-destructively seed runners.yaml (operator-only)",
	}, service.SetupSkills)

	registerOnboardingPost(api, huma.Operation{
		OperationID: "post-onboarding-init-repo",
		Method:      http.MethodPost,
		Path:        "/api/onboarding/init-repo",
		Summary:     "Preview (dry_run) or apply local_only/tracked repository onboarding initialization (operator-only)",
	}, service.InitRepo)

	registerOnboardingPost(api, huma.Operation{
		OperationID: "post-onboarding-prepare-project",
		Method:      http.MethodPost,
		Path:        "/api/onboarding/prepare-project",
		Summary:     "Verify local shadow files or create the tracked C4, ADR and OpenSpec task (operator-only)",
		Description: "Shadow repositories return shadow_pending with a local checklist or done after validation. Neither creates a task or requires a Git commit or merge. Tracked repositories reuse the first preparation task.",
	}, service.PrepareProject)

	registerOnboardingPost(api, huma.Operation{
		OperationID: "post-onboarding-dismiss",
		Method:      http.MethodPost,
		Path:        "/api/onboarding/dismiss",
		Summary:     "Persist or clear repository onboarding dismissal in ~/.vernier/repos/<slug> (operator-only)",
	}, func(ctx context.Context, req OnboardingDismissRequest) (OnboardingDismissResponse, error) {
		return service.Dismiss(ctx, req.Dismissed)
	})
}
