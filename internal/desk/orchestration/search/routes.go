package search

import (
	"context"
	"github.com/danielgtaylor/huma/v2"
	"net/http"
	"reflect"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/knowledge"
	"vernier/internal/rag"
)

type findInput struct {
	Body knowledge.SearchQueryRequest
}

type findOutput struct {
	Body []rag.Hit
}

type searchRawInput struct {
	RawBody []byte
}

type searchOutput struct {
	Status int
	Body   knowledge.SearchResponse
}

type universalSearchInput struct {
	Body knowledge.UniversalSearchRequest
}

type universalSearchOutput struct {
	Status int
	Body   knowledge.UniversalSearchResponse
}

func RegisterAPI(api huma.API, service func() *Service, universal func() *knowledge.UniversalSearch) {
	huma.Register(api, huma.Operation{
		OperationID:  "post-find",
		Method:       http.MethodPost,
		Path:         "/api/find",
		Summary:      "Search knowledge hits (legacy compatibility endpoint)",
		MaxBodyBytes: deskkit.MaxAPIBodyBytes,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusNotImplemented,
			http.StatusServiceUnavailable,
		},
	}, func(ctx context.Context, in *findInput) (*findOutput, error) {
		hits, err := service().Find(ctx, in.Body.Query)
		if err != nil {
			return nil, deskkit.MapAPIError(err)
		}
		return &findOutput{Body: hits}, nil
	})

	searchReqSchema := api.OpenAPI().Components.Schemas.Schema(reflect.TypeOf(knowledge.SearchQueryRequest{}), true, "SearchQueryRequest")
	huma.Register(api, huma.Operation{
		OperationID:      "post-search",
		Method:           http.MethodPost,
		Path:             "/api/search",
		Summary:          "Search knowledge with structured diagnostics and Git ref verification",
		MaxBodyBytes:     deskkit.MaxAPIBodyBytes,
		SkipValidateBody: true,
		RequestBody: &huma.RequestBody{
			Required: true,
			Content: map[string]*huma.MediaType{
				"application/json": {
					Schema: searchReqSchema,
				},
			},
		},
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusNotImplemented,
			http.StatusServiceUnavailable,
		},
	}, func(ctx context.Context, in *searchRawInput) (*searchOutput, error) {
		resp, code := service().SearchRaw(ctx, in.RawBody)
		return &searchOutput{Status: code, Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:  "post-search-universal",
		Method:       http.MethodPost,
		Path:         "/api/search/universal",
		Summary:      "Unified operator-only search across docs, ADRs, OpenSpec, tasks, zones, C4, and code",
		MaxBodyBytes: deskkit.MaxAPIBodyBytes,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *universalSearchInput) (*universalSearchOutput, error) {
		if !deskkit.PrincipalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden("Универсальный поиск доступен только оператору.")
		}
		resp, code := universal().SearchUniversal(ctx, in.Body)
		return &universalSearchOutput{Status: code, Body: resp}, nil
	})
}
