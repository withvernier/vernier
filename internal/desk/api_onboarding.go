package desk

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/onboarding"
)

const onboardingOperatorOnlyMsg = "Управление онбордингом и настройкой среды доступно только оператору."

type onboardingBody[T any] struct {
	Body T
}

func init() {
	RegisterFeatureAPI("onboarding", func(api huma.API, a *App) {
		a.registerOnboardingAPI(api)
	})
	RegisterRouteACL(RouteACLRule{
		Method:       http.MethodGet,
		PathPrefix:   "/api/onboarding/",
		AllowedRoles: []PrincipalRole{RoleOperator},
	})
	RegisterRouteACL(RouteACLRule{
		Method:       http.MethodPost,
		PathPrefix:   "/api/onboarding/",
		AllowedRoles: []PrincipalRole{RoleOperator},
	})
}

func registerOnboardingPost[Req, Resp any](api huma.API, op huma.Operation, action func(context.Context, Req) (Resp, error)) {
	op.MaxBodyBytes = maxAPIBodyBytes
	op.SkipValidateBody = true
	op.Errors = []int{
		http.StatusBadRequest,
		http.StatusForbidden,
		http.StatusConflict,
		http.StatusInternalServerError,
	}

	huma.Register(api, op, func(ctx context.Context, in *onboardingBody[Req]) (*onboardingBody[Resp], error) {
		if !principalFromContext(ctx).IsOperator() {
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
	var invalid onboarding.ValidationError
	if errors.As(err, &invalid) {
		return mapAPIError(problem(invalid))
	}
	return mapAPIError(err)
}

func (a *App) registerOnboardingAPI(api huma.API) {
	service := a.onboardingService()
	huma.Register(api, huma.Operation{
		OperationID: "get-onboarding-status",
		Method:      http.MethodGet,
		Path:        "/api/onboarding/status",
		Summary:     "Read-only diagnostic snapshot of CLI, skills, runners, repository readiness, and preparation task (operator-only)",
		Errors:      []int{http.StatusForbidden, http.StatusInternalServerError},
	}, func(ctx context.Context, _ *struct{}) (*onboardingBody[onboarding.OnboardingStatusResponse], error) {
		if !principalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden(onboardingOperatorOnlyMsg)
		}
		res, err := service.Status(ctx)
		if err != nil {
			return nil, mapOnboardingError(err)
		}
		return &onboardingBody[onboarding.OnboardingStatusResponse]{Body: res}, nil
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
		Summary:     "Idempotently create a 3-part first-run repository analysis task (C4, ADRs, OpenSpec) (operator-only)",
	}, service.PrepareProject)

	registerOnboardingPost(api, huma.Operation{
		OperationID: "post-onboarding-dismiss",
		Method:      http.MethodPost,
		Path:        "/api/onboarding/dismiss",
		Summary:     "Persist or clear repository onboarding dismissal in ~/.vernier/repos/<slug> (operator-only)",
	}, func(ctx context.Context, req onboarding.OnboardingDismissRequest) (onboarding.OnboardingDismissResponse, error) {
		return service.Dismiss(ctx, req.Dismissed)
	})
}
