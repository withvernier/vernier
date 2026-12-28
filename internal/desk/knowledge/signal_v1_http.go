package knowledge

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/deskkit"
	"vernier/internal/security"
)

const (
	SignalV1MaxBody = 128 << 10
	signalV1MaxBody = SignalV1MaxBody
)

var signalV1Bearer = regexp.MustCompile(`^(?i:Bearer) +([A-Za-z0-9._~+/-]+=*)$`)

// SignalV1Scope is the server-verified binding of one connection credential.
type SignalV1Scope struct {
	ProjectID    string
	ConnectionID string
}

// SignalV1TokenVerifier accepts active Signal v1 credentials only and returns
// their binding from trusted server state. false denies the request.
type SignalV1TokenVerifier func(ctx context.Context, bearer string) (SignalV1Scope, bool)

type signalV1HTTP struct {
	store  *SignalV1Store
	verify SignalV1TokenVerifier
}

// NewSignalV1Handler serves the Signal v1 API at its full /api/signals paths.
// Each request requires a bearer credential bound to one project and connection.
// Optional project_id and connection_id query parameters assert that binding.
// The revisions route uses the URL-escaped item identifier as its id segment.
func NewSignalV1Handler(store *SignalV1Store, verify SignalV1TokenVerifier) http.Handler {
	h := signalV1HTTP{store: store, verify: verify}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/signals", h.scoped(h.receive))
	mux.HandleFunc("GET /api/signals", h.scoped(h.list))
	mux.HandleFunc("GET /api/signals/{id}/revisions", h.scoped(h.list))
	return mux
}

func (h signalV1HTTP) authenticate(r *http.Request) (SignalV1Scope, bool) {
	headers := r.Header.Values("Authorization")
	if h.verify == nil || len(headers) != 1 {
		return SignalV1Scope{}, false
	}
	match := signalV1Bearer.FindStringSubmatch(headers[0])
	if match == nil {
		return SignalV1Scope{}, false
	}
	scope, ok := h.verify(r.Context(), match[1])
	return scope, ok && strings.TrimSpace(scope.ProjectID) != "" && strings.TrimSpace(scope.ConnectionID) != ""
}

func (h signalV1HTTP) scoped(next func(http.ResponseWriter, *http.Request, SignalV1Scope)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		scope, ok := h.authenticate(r)
		if !ok {
			w.Header().Set("WWW-Authenticate", "Bearer")
			deskkit.WriteSecurityError(w, r, http.StatusUnauthorized, "A valid Signal v1 bearer credential is required.")
			return
		}
		query, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil {
			deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Invalid query string.")
			return
		}
		if !signalV1ScopeMatches(query, "project_id", scope.ProjectID) ||
			!signalV1ScopeMatches(query, "connection_id", scope.ConnectionID) {
			deskkit.WriteSecurityError(w, r, http.StatusForbidden, "Credential scope does not match the request.")
			return
		}
		if h.store == nil {
			deskkit.WriteSecurityError(w, r, http.StatusServiceUnavailable, "Signal v1 storage is unavailable.")
			return
		}
		next(w, r, scope)
	}
}

func signalV1ScopeMatches(query url.Values, key, expected string) bool {
	values, present := query[key]
	return !present || (len(values) == 1 && values[0] == expected)
}

// SignalV1HTTPReceipt is the JSON receipt returned by POST /api/signals.
type SignalV1HTTPReceipt struct {
	Status SignalV1Status `json:"status"`
	Head   string         `json:"head,omitempty"`
}

type signalV1HTTPReceipt = SignalV1HTTPReceipt

func (h signalV1HTTP) receive(w http.ResponseWriter, r *http.Request, scope SignalV1Scope) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, signalV1MaxBody))
	if err != nil {
		status := http.StatusUnprocessableEntity
		if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
			status = http.StatusRequestEntityTooLarge
		}
		deskkit.WriteJSON(w, status, signalV1HTTPReceipt{Status: SignalV1InvalidRevision})
		return
	}
	// Receive checks the live connection and calls ParseSignalV1, including
	// DisallowUnknownFields, before applying any revision.
	receipt, err := h.store.Receive(r.Context(), scope.ProjectID, scope.ConnectionID, DeliveredByBoundConnection, body)
	if errors.Is(err, pgx.ErrNoRows) {
		receipt = SignalV1Receipt{Status: SignalV1Paused}
	} else if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		return
	}
	writeSignalV1HTTPReceipt(w, r, receipt)
}

func writeSignalV1HTTPReceipt(w http.ResponseWriter, r *http.Request, receipt SignalV1Receipt) {
	var status int
	switch receipt.Status {
	case SignalV1Accepted, SignalV1Duplicate, SignalV1WithdrawalRecorded:
		status = http.StatusOK
	case SignalV1KeyConflict, SignalV1RevisionConflict, SignalV1ThreadConflict, SignalV1Withdrawn:
		status = http.StatusConflict
	case SignalV1InvalidRevision:
		status = http.StatusUnprocessableEntity
	case SignalV1Paused:
		status = http.StatusForbidden
	default:
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		return
	}
	deskkit.WriteJSON(w, status, signalV1HTTPReceipt{Status: receipt.Status, Head: receipt.Head})
}

func (h signalV1HTTP) list(w http.ResponseWriter, r *http.Request, scope SignalV1Scope) {
	ctx := r.Context()
	connection, err := h.store.Connection(ctx, scope.ProjectID, scope.ConnectionID)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		writeSignalV1HTTPReceipt(w, r, SignalV1Receipt{Status: SignalV1Paused})
		return
	case err != nil:
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		return
	case connection.State != ConnectionEnabled:
		writeSignalV1HTTPReceipt(w, r, SignalV1Receipt{Status: SignalV1Paused})
		return
	}
	item := r.PathValue("id")
	if item == "" {
		rows, err := h.store.ListSignals(ctx, scope.ProjectID, scope.ConnectionID)
		writeSignalV1HTTPRevisions(w, r, "signals", rows, err)
		return
	}
	if strings.TrimSpace(item) == "" || strings.ContainsFunc(item, unicode.IsControl) {
		deskkit.WriteSecurityError(w, r, http.StatusBadRequest, "Invalid signal item identifier.")
		return
	}
	key := SignalV1ItemKey{Project: scope.ProjectID, Connection: scope.ConnectionID, Item: item}
	rows, err := h.store.ListRevisions(ctx, key)
	writeSignalV1HTTPRevisions(w, r, "revisions", rows, err)
}

type signalV1HTTPRevision struct {
	Envelope        SignalV1            `json:"envelope"`
	DeliveredBy     DeliveredBy         `json:"delivered_by"`
	Integrity       security.TrustLevel `json:"integrity"`
	Confidentiality string              `json:"confidentiality"`
	ContentSHA256   string              `json:"content_sha256"`
	ValidFrom       time.Time           `json:"valid_from"`
	RecordedAt      time.Time           `json:"recorded_at"`
	ValidTo         *time.Time          `json:"valid_to,omitempty"`
	SupersededAt    *time.Time          `json:"superseded_at,omitempty"`
	InvalidatedAt   *time.Time          `json:"invalidated_at,omitempty"`
}

func writeSignalV1HTTPRevisions(w http.ResponseWriter, r *http.Request, field string, rows []SignalV1StoredRevision, err error) {
	if err != nil {
		deskkit.WriteSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		return
	}
	if field == "revisions" && len(rows) == 0 {
		deskkit.WriteSecurityError(w, r, http.StatusNotFound, "Signal item was not found.")
		return
	}
	revisions := make([]signalV1HTTPRevision, 0, len(rows))
	for _, row := range rows {
		revisions = append(revisions, signalV1HTTPRevision{
			Envelope: row.Envelope, DeliveredBy: row.DeliveredBy, Integrity: row.Integrity,
			Confidentiality: row.Confidentiality, ContentSHA256: row.ContentSHA256,
			ValidFrom: row.ValidFrom, RecordedAt: row.RecordedAt, ValidTo: row.ValidTo,
			SupersededAt: row.SupersededAt, InvalidatedAt: row.InvalidatedAt,
		})
	}
	deskkit.WriteJSON(w, http.StatusOK, map[string][]signalV1HTTPRevision{field: revisions})
}
