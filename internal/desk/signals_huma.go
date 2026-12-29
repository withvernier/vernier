package desk

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"time"
	"unicode"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/knowledge"
)

type signalRawMetaKey struct{}

type signalRawMeta struct {
	rawQuery    string
	escapedPath string
	authHeaders []string
}

type deskSignalRevision struct {
	ConnectionID    string                `json:"connection_id"`
	Envelope        knowledge.SignalV1    `json:"envelope"`
	DeliveredBy     knowledge.DeliveredBy `json:"delivered_by"`
	Integrity       string                `json:"integrity"`
	Confidentiality string                `json:"confidentiality"`
	ContentSHA256   string                `json:"content_sha256"`
	ValidFrom       time.Time             `json:"valid_from"`
	RecordedAt      time.Time             `json:"recorded_at"`
	ValidTo         *time.Time            `json:"valid_to,omitempty"`
	SupersededAt    *time.Time            `json:"superseded_at,omitempty"`
	InvalidatedAt   *time.Time            `json:"invalidated_at,omitempty"`
	StaleInput      bool                  `json:"stale_input"`
}

// SignalsListResponse is returned by GET /api/signals.
type SignalsListResponse struct {
	Signals []deskSignalRevision `json:"signals"`
}

// SignalRevisionsListResponse is returned by GET /api/signals/{id}/revisions.
type SignalRevisionsListResponse struct {
	Revisions []deskSignalRevision `json:"revisions"`
}

type postSignalInput struct {
	ProjectID    string `query:"project_id" doc:"Optional project ID scope assertion"`
	ConnectionID string `query:"connection_id" doc:"Optional connection ID scope assertion"`
	RawBody      []byte `contentType:"application/json"`
}

type postSignalOutput struct {
	Status       int
	CacheControl string `header:"Cache-Control"`
	Body         knowledge.SignalV1HTTPReceipt
}

type listSignalsInput struct {
	ProjectID    string `query:"project_id" doc:"Optional project ID assertion matching the active Desk"`
	ConnectionID string `query:"connection_id" doc:"Optional connection ID filter"`
}

type listSignalsOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         SignalsListResponse
}

type listSignalRevisionsInput struct {
	ID           string `path:"id" doc:"URL-escaped Signal v1 item identifier"`
	ProjectID    string `query:"project_id" doc:"Optional project ID assertion matching the active Desk"`
	ConnectionID string `query:"connection_id" doc:"Required connection ID"`
}

type listSignalRevisionsOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         SignalRevisionsListResponse
}

func signalMetaMiddleware(ctx huma.Context, next func(huma.Context)) {
	ctx.SetHeader("Cache-Control", "no-store")
	u := ctx.URL()
	var authVals []string
	ctx.EachHeader(func(name, value string) {
		if strings.EqualFold(name, "Authorization") {
			authVals = append(authVals, value)
		}
	})
	meta := signalRawMeta{
		rawQuery:    u.RawQuery,
		escapedPath: u.EscapedPath(),
		authHeaders: authVals,
	}
	next(huma.WithValue(ctx, signalRawMetaKey{}, meta))
}

func signalMetaFromCtx(ctx context.Context) signalRawMeta {
	m, _ := ctx.Value(signalRawMetaKey{}).(signalRawMeta)
	return m
}

func registerSignalsAPI(api huma.API, a *App) {
	signalReqBody := &huma.RequestBody{}
	huma.Register(api, huma.Operation{
		OperationID:      "post-signal",
		Method:           http.MethodPost,
		Path:             signalsPath,
		Summary:          "Deliver a Signal v1 observation or withdrawal from a bound connector",
		MaxBodyBytes:     -1,
		SkipValidateBody: true,
		Middlewares:      huma.Middlewares{signalMetaMiddleware},
		RequestBody:      signalReqBody,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusUnauthorized,
			http.StatusForbidden,
			http.StatusConflict,
			http.StatusRequestEntityTooLarge,
			http.StatusUnprocessableEntity,
			http.StatusServiceUnavailable,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *postSignalInput) (*postSignalOutput, error) {
		return handleSignalDeliverHuma(ctx, a, in.RawBody)
	})
	signalReqBody.Content["application/json"].Schema = api.OpenAPI().Components.Schemas.Schema(reflect.TypeFor[knowledge.SignalV1](), true, "SignalV1")
	signalReqBody.Required = false

	huma.Register(api, huma.Operation{
		OperationID: "list-signals",
		Method:      http.MethodGet,
		Path:        signalsPath,
		Summary:     "List current head Signal v1 revisions for the active Desk project",
		Middlewares: huma.Middlewares{signalMetaMiddleware},
		Errors: []int{
			http.StatusBadRequest,
			http.StatusUnauthorized,
			http.StatusForbidden,
			http.StatusServiceUnavailable,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, _ *listSignalsInput) (*listSignalsOutput, error) {
		rows, err := readSignalsHuma(ctx, a, "")
		if err != nil {
			return nil, err
		}
		return &listSignalsOutput{
			CacheControl: "no-store",
			Body:         SignalsListResponse{Signals: rows},
		}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "list-signal-revisions",
		Method:      http.MethodGet,
		Path:        signalRevisionsPath,
		Summary:     "List the complete revision history of a Signal v1 item for one connection",
		Middlewares: huma.Middlewares{signalMetaMiddleware},
		Errors: []int{
			http.StatusBadRequest,
			http.StatusUnauthorized,
			http.StatusForbidden,
			http.StatusNotFound,
			http.StatusServiceUnavailable,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *listSignalRevisionsInput) (*listSignalRevisionsOutput, error) {
		item := decodeSignalItemID(ctx, in.ID)
		rows, err := readSignalsHuma(ctx, a, item)
		if err != nil {
			return nil, err
		}
		return &listSignalRevisionsOutput{
			CacheControl: "no-store",
			Body:         SignalRevisionsListResponse{Revisions: rows},
		}, nil
	})
}

func decodeSignalItemID(ctx context.Context, pathParam string) string {
	meta := signalMetaFromCtx(ctx)
	if meta.escapedPath != "" {
		if rest, ok := strings.CutPrefix(meta.escapedPath, signalsPath+"/"); ok {
			if rawID, ok := strings.CutSuffix(rest, "/revisions"); ok && rawID != "" && !strings.Contains(rawID, "/") {
				if unescaped, err := url.PathUnescape(rawID); err == nil {
					return unescaped
				}
			}
		}
	}
	if unescaped, err := url.PathUnescape(pathParam); err == nil {
		return unescaped
	}
	return pathParam
}

func handleSignalDeliverHuma(ctx context.Context, a *App, rawBody []byte) (*postSignalOutput, error) {
	var store *knowledge.SignalV1Store
	if a != nil && a.db != nil {
		store = knowledge.NewSignalV1Store(a.db)
	}
	ingress := knowledge.NewSignalV1Handler(store, func(reqCtx context.Context, _ string) (knowledge.SignalV1Scope, bool) {
		p := principalFromContext(reqCtx)
		connection, ok := strings.CutPrefix(p.ID, signalConnectionPrincipal)
		return knowledge.SignalV1Scope{ProjectID: projectIDForIdentity(a), ConnectionID: connection}, p.IsConnector() && ok
	})
	meta := signalMetaFromCtx(ctx)
	target := signalsPath
	if meta.rawQuery != "" {
		target += "?" + meta.rawQuery
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(rawBody))
	for _, hdr := range meta.authHeaders {
		req.Header.Add("Authorization", hdr)
	}
	rec := &signalBufferWriter{header: make(http.Header), status: http.StatusOK}
	ingress.ServeHTTP(rec, req)

	if rec.status == http.StatusOK {
		wakeSignalRiver(a)
	}
	var receipt knowledge.SignalV1HTTPReceipt
	if json.Unmarshal(rec.body.Bytes(), &receipt) == nil && receipt.Status != "" {
		return &postSignalOutput{
			Status:       rec.status,
			CacheControl: "no-store",
			Body:         receipt,
		}, nil
	}
	var prob struct {
		Detail string `json:"detail"`
	}
	_ = json.Unmarshal(rec.body.Bytes(), &prob)
	detail := strings.TrimSpace(prob.Detail)
	if detail == "" {
		detail = http.StatusText(rec.status)
	}
	err := huma.NewError(rec.status, detail)
	if challenge := rec.header.Get("WWW-Authenticate"); challenge != "" {
		return nil, huma.ErrorWithHeaders(err, http.Header{"WWW-Authenticate": {challenge}})
	}
	return nil, err
}

func readSignalsHuma(ctx context.Context, a *App, item string) ([]deskSignalRevision, error) {
	project := projectIDForIdentity(a)
	if a == nil || a.db == nil || project == "" {
		return nil, huma.Error503ServiceUnavailable("Signal v1 storage is unavailable.")
	}
	meta := signalMetaFromCtx(ctx)
	query, err := url.ParseQuery(meta.rawQuery)
	if err != nil {
		return nil, huma.Error400BadRequest("Invalid query string.")
	}
	if asserted, present := query["project_id"]; present && (len(asserted) != 1 || asserted[0] != project) {
		return nil, huma.Error403Forbidden("Requested project does not match this Desk.")
	}
	connection := query.Get("connection_id")
	if len(query["connection_id"]) > 1 || (item != "" &&
		(strings.TrimSpace(connection) == "" || strings.TrimSpace(item) == "" || strings.ContainsFunc(item, unicode.IsControl))) {
		return nil, huma.Error400BadRequest("Revision history requires a connection_id and a valid item identifier.")
	}
	rows, err := listDeskSignalRevisions(ctx, a, project, connection, item)
	if err != nil {
		return nil, huma.Error500InternalServerError(deskkit.InternalAPIErrorMessage)
	}
	if item != "" && len(rows) == 0 {
		return nil, huma.Error404NotFound("Signal item was not found.")
	}
	return rows, nil
}

func listDeskSignalRevisions(ctx context.Context, a *App, project, connection, item string) ([]deskSignalRevision, error) {
	rows, err := dbgen.New(a.db).ListDeskSignalRevisions(ctx, dbgen.ListDeskSignalRevisionsParams{
		Item: item, ProjectID: project, ConnectionID: connection,
	})
	if err != nil {
		return nil, err
	}
	revisions := make([]deskSignalRevision, 0, len(rows))
	for _, row := range rows {
		var env knowledge.SignalV1
		if err := json.Unmarshal(row.Envelope, &env); err != nil {
			return nil, err
		}
		revisions = append(revisions, deskSignalRevision{
			ConnectionID: row.ConnectionID, Envelope: env, DeliveredBy: knowledge.DeliveredBy(row.DeliveredBy),
			Integrity: row.Integrity, Confidentiality: row.Confidentiality, ContentSHA256: row.ContentSha256,
			ValidFrom: row.ValidFrom, RecordedAt: row.RecordedAt, ValidTo: row.ValidTo,
			SupersededAt: row.SupersededAt, InvalidatedAt: row.InvalidatedAt, StaleInput: row.StaleInput,
		})
	}
	return revisions, nil
}

type signalBufferWriter struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (b *signalBufferWriter) Header() http.Header         { return b.header }
func (b *signalBufferWriter) WriteHeader(statusCode int)  { b.status = statusCode }
func (b *signalBufferWriter) Write(p []byte) (int, error) { return b.body.Write(p) }
