package desk

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/knowledge"
	"vernier/internal/rag"
)

type pinnedBriefResponse struct {
	Briefs []knowledge.PinnedBrief `json:"briefs"`
}

// pinnedBriefUpdate describes an operator-authored replacement. The expected
// revision is required and zero creates the first revision of the slice.
type pinnedBriefUpdate struct {
	Scope            knowledge.SharedContextScope `json:"scope"`
	ExpectedRevision *int64                       `json:"expected_revision"`
	Body             string                       `json:"body"`
	Confidentiality  rag.Confidentiality          `json:"confidentiality,omitempty"`
}

type pinnedBriefReceipt struct {
	Scope    knowledge.SharedContextScope `json:"scope"`
	Revision int64                        `json:"revision"`
}

func registerSharedContextMux(mux *http.ServeMux, a *App) {
	mux.HandleFunc("GET /api/shared-context/brief", a.getPinnedBrief)
	mux.HandleFunc("PUT /api/shared-context/brief", a.putPinnedBrief)
}

func (a *App) getPinnedBrief(w http.ResponseWriter, r *http.Request) {
	project, params, ok := a.pinnedBriefProject(w, r)
	if !ok {
		return
	}
	scope := knowledge.SharedContextGlobal
	if asserted, present := params["scope"]; present {
		if len(asserted) != 1 || !validPinnedBriefScope(knowledge.SharedContextScope(asserted[0])) {
			writeSecurityError(w, r, http.StatusBadRequest, "Invalid pinned brief scope.")
			return
		}
		scope = knowledge.SharedContextScope(asserted[0])
	}
	provider := knowledge.NewLocalPG17Provider(a.db)
	briefs, err := provider.RecallPinnedBriefSnapshot(r.Context(), knowledge.SharedContextQuery{
		ProjectID: project, Scope: scope,
	})
	if err != nil {
		writePinnedBriefError(w, r, err)
		return
	}
	if briefs == nil {
		briefs = []knowledge.PinnedBrief{}
	}
	deskkit.WriteJSON(w, http.StatusOK, pinnedBriefResponse{Briefs: briefs})
}

func (a *App) putPinnedBrief(w http.ResponseWriter, r *http.Request) {
	project, _, ok := a.pinnedBriefProject(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if !deskkit.PrincipalFromContext(ctx).CanReviewOrMerge() {
		writePinnedBriefError(w, r, knowledge.ErrSharedContextAccess)
		return
	}
	update, ok := decodePinnedBriefUpdate(w, r)
	if !ok {
		return
	}

	revision := *update.ExpectedRevision + 1
	// This endpoint is for direct operator authorship. Imported inputs,
	// provenance labels and actor identity cannot be asserted by the caller.
	provenance := rag.Provenance{
		TrustLevel: rag.TrustTrustedLocal, Origin: rag.OriginHumanDirect,
		Confidentiality: update.Confidentiality,
	}
	write := knowledge.SharedContextWrite{
		SessionProvenance: provenance,
		Brief: &knowledge.PinnedBrief{
			SharedContextRecord: knowledge.SharedContextRecord{
				ProjectID: project, Scope: update.Scope, Provenance: provenance,
				Anchor: knowledge.SharedContextAnchor{
					SourceURI:     "desk://" + url.PathEscape(project) + "/shared-context/brief/" + string(update.Scope),
					Revision:      strconv.FormatInt(revision, 10),
					ContentSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(update.Body))),
				},
			},
			Revision: revision, Body: update.Body,
		},
	}
	// Validate against the provider's content budget before mapping storage errors.
	if err := write.Validate(ctx); err != nil {
		if errors.Is(err, knowledge.ErrSharedContextAccess) || errors.Is(err, rag.ErrProvenanceDenied) {
			writePinnedBriefError(w, r, err)
		} else {
			writeSecurityError(w, r, http.StatusBadRequest, err.Error())
		}
		return
	}
	if err := knowledge.NewLocalPG17Provider(a.db).Retain(ctx, write); err != nil {
		writePinnedBriefError(w, r, err)
		return
	}
	deskkit.WriteJSON(w, http.StatusOK, pinnedBriefReceipt{Scope: update.Scope, Revision: revision})
}

func (a *App) pinnedBriefProject(w http.ResponseWriter, r *http.Request) (string, url.Values, bool) {
	w.Header().Set("Cache-Control", "no-store")
	project := projectIDForIdentity(a)
	if a.db == nil || project == "" {
		writeSecurityError(w, r, http.StatusServiceUnavailable, "Pinned brief storage is unavailable.")
		return "", nil, false
	}
	params, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeSecurityError(w, r, http.StatusBadRequest, "Invalid query string.")
		return "", nil, false
	}
	if asserted, present := params["project_id"]; present && (len(asserted) != 1 || asserted[0] != project) {
		writeSecurityError(w, r, http.StatusForbidden, "Requested project does not match this Desk.")
		return "", nil, false
	}
	return project, params, true
}

func decodePinnedBriefUpdate(w http.ResponseWriter, r *http.Request) (pinnedBriefUpdate, bool) {
	var update pinnedBriefUpdate
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&update); err != nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
		writeSecurityError(w, r, http.StatusBadRequest, "Expected a single pinned brief update with scope, expected_revision, body and optional confidentiality.")
		return update, false
	}
	if !validPinnedBriefScope(update.Scope) || update.ExpectedRevision == nil ||
		*update.ExpectedRevision < 0 || *update.ExpectedRevision == math.MaxInt64 || strings.ContainsRune(update.Body, 0) {
		writeSecurityError(w, r, http.StatusBadRequest, "Invalid pinned brief scope, revision or body.")
		return update, false
	}
	if update.Confidentiality == "" {
		update.Confidentiality = rag.ConfidentialityPublic
	}
	return update, true
}

func validPinnedBriefScope(scope knowledge.SharedContextScope) bool {
	switch scope {
	case knowledge.SharedContextGlobal, knowledge.SharedContextPlan, knowledge.SharedContextWorker, knowledge.SharedContextChief:
		return true
	default:
		return false
	}
}

func writePinnedBriefError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, knowledge.ErrSharedContextAccess), errors.Is(err, rag.ErrProvenanceDenied):
		writeSecurityError(w, r, http.StatusForbidden, "Pinned brief access or provenance denied.")
	case errors.Is(err, knowledge.ErrPinnedBriefRevisionConflict):
		writeSecurityError(w, r, http.StatusConflict, "Pinned brief revision has changed.")
	case errors.Is(err, knowledge.ErrSharedContextStaleInput):
		writeSecurityError(w, r, http.StatusConflict, "Pinned brief source is stale.")
	default:
		writeSecurityError(w, r, http.StatusInternalServerError, deskkit.InternalAPIErrorMessage)
	}
}
