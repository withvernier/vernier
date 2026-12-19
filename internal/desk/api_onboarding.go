package desk

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
)

const onboardingOperatorOnlyMsg = "Управление онбордингом и настройкой среды доступно только оператору."

type onboardingStatusOutput struct {
	Body OnboardingStatusResponse
}

type onboardingSetupSkillsInput struct {
	Body OnboardingSetupSkillsRequest
}

type onboardingSetupSkillsOutput struct {
	Body OnboardingSetupSkillsResponse
}

type onboardingInitRepoInput struct {
	Body OnboardingInitRepoRequest
}

type onboardingInitRepoOutput struct {
	Body OnboardingInitRepoResponse
}

type onboardingPrepareProjectInput struct {
	Body OnboardingPrepareProjectRequest
}

type onboardingPrepareProjectOutput struct {
	Body OnboardingPrepareProjectResponse
}

type onboardingDismissInput struct {
	Body OnboardingDismissRequest
}

type onboardingDismissOutput struct {
	Body OnboardingDismissResponse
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

func (a *App) registerOnboardingAPI(api huma.API) {
	errs := []int{
		http.StatusBadRequest,
		http.StatusForbidden,
		http.StatusConflict,
		http.StatusInternalServerError,
	}

	huma.Register(api, huma.Operation{
		OperationID: "get-onboarding-status",
		Method:      http.MethodGet,
		Path:        "/api/onboarding/status",
		Summary:     "Read-only diagnostic snapshot of CLI, skills, runners, repository readiness, and preparation task (operator-only)",
		Errors:      []int{http.StatusForbidden, http.StatusInternalServerError},
	}, func(ctx context.Context, _ *struct{}) (*onboardingStatusOutput, error) {
		if !principalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden(onboardingOperatorOnlyMsg)
		}
		res, err := a.getOnboardingStatus(ctx)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &onboardingStatusOutput{Body: res}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:      "post-onboarding-setup-skills",
		Method:           http.MethodPost,
		Path:             "/api/onboarding/setup-skills",
		Summary:          "Explicitly install/sync Vernier skills and rules and non-destructively seed runners.yaml (operator-only)",
		MaxBodyBytes:     maxAPIBodyBytes,
		SkipValidateBody: true,
		Errors:           errs,
	}, func(ctx context.Context, in *onboardingSetupSkillsInput) (*onboardingSetupSkillsOutput, error) {
		if !principalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden(onboardingOperatorOnlyMsg)
		}
		res, err := a.setupOnboardingSkills(ctx, in.Body)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &onboardingSetupSkillsOutput{Body: res}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:      "post-onboarding-init-repo",
		Method:           http.MethodPost,
		Path:             "/api/onboarding/init-repo",
		Summary:          "Preview (dry_run) or apply local_only/tracked repository onboarding initialization (operator-only)",
		MaxBodyBytes:     maxAPIBodyBytes,
		SkipValidateBody: true,
		Errors:           errs,
	}, func(ctx context.Context, in *onboardingInitRepoInput) (*onboardingInitRepoOutput, error) {
		if !principalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden(onboardingOperatorOnlyMsg)
		}
		res, err := a.initOnboardingRepo(ctx, in.Body)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &onboardingInitRepoOutput{Body: res}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:      "post-onboarding-prepare-project",
		Method:           http.MethodPost,
		Path:             "/api/onboarding/prepare-project",
		Summary:          "Idempotently create a 3-part first-run repository analysis task (C4, ADRs, OpenSpec) (operator-only)",
		MaxBodyBytes:     maxAPIBodyBytes,
		SkipValidateBody: true,
		Errors:           errs,
	}, func(ctx context.Context, in *onboardingPrepareProjectInput) (*onboardingPrepareProjectOutput, error) {
		if !principalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden(onboardingOperatorOnlyMsg)
		}
		res, err := a.prepareOnboardingProject(ctx, in.Body)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &onboardingPrepareProjectOutput{Body: res}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:      "post-onboarding-dismiss",
		Method:           http.MethodPost,
		Path:             "/api/onboarding/dismiss",
		Summary:          "Persist or clear repository onboarding dismissal in ~/.vernier/repos/<slug> (operator-only)",
		MaxBodyBytes:     maxAPIBodyBytes,
		SkipValidateBody: true,
		Errors:           errs,
	}, func(ctx context.Context, in *onboardingDismissInput) (*onboardingDismissOutput, error) {
		if !principalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden(onboardingOperatorOnlyMsg)
		}
		res, err := a.dismissOnboardingRepo(ctx, in.Body.Dismissed)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &onboardingDismissOutput{Body: res}, nil
	})
}
