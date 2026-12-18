package desk

import (
	"bytes"
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

const (
	maxAPIBodyBytes         = 128 << 10
	internalAPIErrorMessage = "Не удалось обработать запись. Проверьте данные и обновите страницу."
)

// agentAllowedActions is the strict fail-closed allowlist of /api/action commands
// permitted when a request identifies itself with X-VRN-Actor: agent.
// Human decision commands (approve, return, decide, decide_critical, answer, take,
// link, dismiss, endorse_run, verify, request_sync, close_task, create, note) are forbidden.
var agentAllowedActions = map[string]bool{
	"receive":            true,
	"ask":                true,
	"critical":           true,
	"plan":               true,
	"start":              true,
	"stop":               true,
	"submit":             true,
	"taint_run":          true,
	"consult":            true,
	"handoff_offer":      true,
	"handoff_accept":     true,
	"handoff_decline":    true,
	"handoff_cancel":     true,
	"record_input_check": true,
	"sync_input_checks":  true,
}

func isAgentActor(actor string) bool {
	return strings.EqualFold(strings.TrimSpace(actor), "agent")
}

func mapAPIError(err error) error {
	if err == nil {
		return nil
	}
	var statusErr huma.StatusError
	if errors.As(err, &statusErr) {
		return statusErr
	}
	var p problem
	switch {
	case errors.Is(err, stale) || errors.Is(err, pgx.ErrNoRows):
		return huma.Error409Conflict(stale.Error())
	case errors.Is(err, missingConfirmation):
		return huma.Error422UnprocessableEntity(missingConfirmation.Error())
	case errors.Is(err, ErrTaintBlocked):
		return huma.Error403Forbidden(err.Error())
	case errors.As(err, &p):
		return huma.Error400BadRequest(p.Error())
	default:
		log.Printf("ошибка операции: %T", err)
		return huma.Error500InternalServerError(internalAPIErrorMessage)
	}
}

func (a *App) registerAPI(r chi.Router, host string) huma.API {
	r.Use(deskLocaleMiddleware)
	r.Use(a.stateBinaryStaleMiddleware())

	cfg := huma.DefaultConfig("Vernier Desk API", "1.0.0")
	cfg.OpenAPIPath = "/api/openapi"
	cfg.DocsPath = ""
	cfg.SchemasPath = ""
	cfg.CreateHooks = nil

	api := humachi.New(r, cfg)

	a.registerMailAPI(api, host)
	patchStateSnapshotOpenAPI(api)
	a.registerGitDiffAPI(api)
	if a.project != "" {
		a.registerWorkAPI(api)
		a.registerPlanCheck(api)
	}
	a.registerZonesAPI(api)
	a.registerSyncAPI(api)
	a.registerIngestAPI(api)
	a.registerClaimsAPI(api)
	a.registerCoordinatorAPI(api, host)
	a.registerCoordinatorIntakeAPI(api)

	return api
}

type stateResponseBuffer struct {
	header http.Header
	body   bytes.Buffer
	status int
}

func (b *stateResponseBuffer) Header() http.Header { return b.header }

func (b *stateResponseBuffer) WriteHeader(code int) {
	if b.status == 0 {
		b.status = code
	}
}

func (b *stateResponseBuffer) Write(p []byte) (int, error) {
	if b.status == 0 {
		b.status = http.StatusOK
	}
	return b.body.Write(p)
}

func (a *App) stateBinaryStaleMiddleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.Method != http.MethodGet || req.URL.Path != "/api/state" {
				next.ServeHTTP(w, req)
				return
			}
			buf := &stateResponseBuffer{header: make(http.Header)}
			next.ServeHTTP(buf, req)

			dst := w.Header()
			for k, vals := range buf.header {
				dst[k] = append([]string(nil), vals...)
			}
			status := buf.status
			if status == 0 {
				status = http.StatusOK
			}
			payload := buf.body.Bytes()
			if status == http.StatusOK {
				stale, reason := a.binaryFreshness(req.Context())
				if enriched, err := injectBinaryStale(payload, stale, reason); err == nil {
					dst.Del("Content-Length")
					payload = enriched
				}
			}
			w.WriteHeader(status)
			_, _ = w.Write(payload)
		})
	}
}

func patchStateSnapshotOpenAPI(api huma.API) {
	oa := api.OpenAPI()
	if oa == nil || oa.Components == nil || oa.Components.Schemas == nil {
		return
	}
	schema := oa.Components.Schemas.Map()["StateSnapshot"]
	if schema == nil {
		return
	}
	if schema.Properties == nil {
		schema.Properties = make(map[string]*huma.Schema)
	}
	schema.Properties["binary_stale"] = &huma.Schema{
		Type:        huma.TypeBoolean,
		Description: "True when the running vrn-desk binary lags behind repository sources or target branch HEAD",
	}
	schema.Properties["binary_stale_reason"] = &huma.Schema{
		Type:        huma.TypeString,
		Description: "Optional diagnostic explaining why the vrn-desk binary is stale",
	}
}
