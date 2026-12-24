package desk

import (
	"context"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"vernier/internal/desk/auth"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/knowledge"
)

const (
	signalsPath               = "/api/signals"
	signalRevisionsPath       = signalsPath + "/{id}/revisions"
	signalConnectionScope     = "signals:connection:"
	signalConnectionPrincipal = "connector:signal:"
)

func registerSignalsMux(mux *http.ServeMux, a *App) {
	var store *knowledge.SignalV1Store
	if a.db != nil {
		store = knowledge.NewSignalV1Store(a.db)
	}
	ingress := knowledge.NewSignalV1Handler(store, func(ctx context.Context, _ string) (knowledge.SignalV1Scope, bool) {
		p := principalFromContext(ctx)
		connection, ok := strings.CutPrefix(p.ID, signalConnectionPrincipal)
		return knowledge.SignalV1Scope{ProjectID: projectIDForIdentity(a), ConnectionID: connection}, p.IsConnector() && ok
	})
	mux.HandleFunc("POST "+signalsPath, func(w http.ResponseWriter, r *http.Request) {
		ingress.ServeHTTP(signalDispatchResponse{ResponseWriter: w, wake: a.wakeSignalRiver}, r)
	})
	mux.HandleFunc("GET "+signalsPath, a.readSignals)
	mux.HandleFunc("GET "+signalRevisionsPath, a.readSignals)
}

type signalDispatchResponse struct {
	http.ResponseWriter
	wake func()
}

func (w signalDispatchResponse) WriteHeader(status int) {
	w.ResponseWriter.WriteHeader(status)
	if status == http.StatusOK {
		// The receipt follows the commit of both the revision and its outbox
		// row. River's periodic sweep also recovers rows after a missed wake.
		w.wake()
	}
}

// Signal delivery accepts connector tokens minted with exactly one project_id
// and one scope, "signals:connection:<connection_id>". The dedicated scope
// only grants delivery here. The Signal v1 store checks the live connection.
func resolveSignalPrincipal(a *App, r *http.Request) (deskkit.Principal, bool) {
	if a.db == nil || r.Method != http.MethodPost || r.URL.Path != signalsPath {
		return deskkit.Principal{}, false
	}
	headers := r.Header.Values("Authorization")
	if len(headers) != 1 {
		return deskkit.Principal{}, false
	}
	scheme, token, _ := strings.Cut(headers[0], " ")
	token = strings.TrimLeft(token, " ")
	if !strings.EqualFold(scheme, "Bearer") || !strings.HasPrefix(token, auth.TokenPrefixConnector) {
		return deskkit.Principal{}, false
	}
	ctx := r.Context()
	q := dbgen.New(a.db)
	row, err := q.IdentityGetActiveAPITokenByHash(ctx, auth.HashToken(token))
	project := projectIDForIdentity(a)
	if err != nil || row.Prefix != auth.TokenPrefixConnector || row.Role != string(RoleConnector) ||
		project == "" || len(row.ProjectIds) != 1 || row.ProjectIds[0] != project || len(row.Scopes) != 1 {
		return deskkit.Principal{}, false
	}
	connection, ok := strings.CutPrefix(row.Scopes[0], signalConnectionScope)
	if !ok || strings.TrimSpace(connection) == "" {
		return deskkit.Principal{}, false
	}
	if err := q.IdentityTouchAPIToken(ctx, row.ID); err != nil {
		log.Printf("auth: failed to touch signal connector token: %v", err)
	}
	return deskkit.Principal{Role: RoleConnector, ID: signalConnectionPrincipal + connection, ActorID: row.ActorID}, true
}

type signalRequestURLKey struct{}

// The ACL sees decoded paths, while signal item IDs occupy one escaped URL
// segment and may themselves contain slashes. Restore the URL for ServeMux
// so it can match the original segment and decode the item ID.
func signalRevisionACLPath(secure func(http.Handler) http.Handler) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		secured := secure(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if original, ok := r.Context().Value(signalRequestURLKey{}).(*url.URL); ok {
				r.URL = original
			}
			next.ServeHTTP(w, r)
		}))
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, signalsPath+"/") {
				escaped := r.URL.EscapedPath()
				item, hasPrefix := strings.CutPrefix(escaped, signalsPath+"/")
				item, hasSuffix := strings.CutSuffix(item, "/revisions")
				if escaped != r.URL.Path && hasPrefix && hasSuffix && item != "" && !strings.Contains(item, "/") {
					original := r.URL
					r = r.WithContext(context.WithValue(r.Context(), signalRequestURLKey{}, original))
					normalized := *original
					normalized.Path, normalized.RawPath = signalsPath+"/_/revisions", ""
					r.URL = &normalized
				}
			}
			secured.ServeHTTP(w, r)
		})
	}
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

func (a *App) readSignals(w http.ResponseWriter, r *http.Request) {
	project := projectIDForIdentity(a)
	if a.db == nil || project == "" {
		writeSecurityError(w, r, http.StatusServiceUnavailable, "Signal v1 storage is unavailable.")
		return
	}
	item := r.PathValue("id")
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeSecurityError(w, r, http.StatusBadRequest, "Invalid query string.")
		return
	}
	if asserted, present := query["project_id"]; present && (len(asserted) != 1 || asserted[0] != project) {
		writeSecurityError(w, r, http.StatusForbidden, "Requested project does not match this Desk.")
		return
	}
	connection := query.Get("connection_id")
	if len(query["connection_id"]) > 1 || (item != "" &&
		(strings.TrimSpace(connection) == "" || strings.TrimSpace(item) == "" || strings.ContainsFunc(item, unicode.IsControl))) {
		writeSecurityError(w, r, http.StatusBadRequest, "Revision history requires a connection_id and a valid item identifier.")
		return
	}
	rows, err := a.listDeskSignalRevisions(r.Context(), project, connection, item)
	if err != nil {
		writeSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
		return
	}
	field := "signals"
	if item != "" {
		if len(rows) == 0 {
			writeSecurityError(w, r, http.StatusNotFound, "Signal item was not found.")
			return
		}
		field = "revisions"
	}
	deskkit.WriteJSON(w, http.StatusOK, map[string][]deskSignalRevision{field: rows})
}

func (a *App) listDeskSignalRevisions(ctx context.Context, project, connection, item string) ([]deskSignalRevision, error) {
	rows, err := a.db.Query(ctx, `
		SELECT s.connection_id, s.envelope, s.delivered_by, s.integrity, s.confidentiality, s.content_sha256,
			s.valid_from, s.recorded_at, s.valid_to, s.superseded_at, s.invalidated_at,
			EXISTS (
				SELECT 1 FROM signal_basis_link b
				WHERE b.project_id = s.project_id AND b.connection_id = s.connection_id AND b.item = s.item
				  AND b.status = 'stale_input' AND ($3 = '' OR b.revision = s.revision)
			)
		FROM external_signal_revision s
		WHERE s.project_id = $1 AND ($2 = '' OR s.connection_id = $2)
		  AND (($3 = '' AND s.valid_to IS NULL) OR s.item = $3)
		ORDER BY s.connection_id, s.item, s.sequence
	`, project, connection, item)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	revisions := []deskSignalRevision{}
	for rows.Next() {
		var rev deskSignalRevision
		if err := rows.Scan(&rev.ConnectionID, &rev.Envelope, &rev.DeliveredBy, &rev.Integrity, &rev.Confidentiality,
			&rev.ContentSHA256, &rev.ValidFrom, &rev.RecordedAt, &rev.ValidTo, &rev.SupersededAt, &rev.InvalidatedAt,
			&rev.StaleInput); err != nil {
			return nil, err
		}
		revisions = append(revisions, rev)
	}
	return revisions, rows.Err()
}
