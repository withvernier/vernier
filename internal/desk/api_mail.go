package desk

import (
	"cmp"
	"context"
	"encoding/json"
	"math"
	"net/http"
	"path"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
	"vernier/internal/rag"
	"vernier/internal/security"
)

// StateSnapshot is the typed response returned by GET /api/state.
type StateSnapshot struct {
	Projects       []projectEntry                 `json:"projects,omitempty"`
	ProjectID      string                         `json:"projectId,omitempty"`
	RepositoryID   string                         `json:"repositoryId,omitempty"`
	BaseBranch     string                         `json:"base_branch,omitempty"`
	ActiveBranch   string                         `json:"active_branch,omitempty"`
	CheckoutBranch string                         `json:"checkout_branch,omitempty"`
	CheckoutDirty  bool                           `json:"checkout_dirty,omitempty"`
	Merges         []gitcheck.Integration         `json:"merges"`
	Unblocks       map[string]DecisionUnblocks    `json:"unblocks"`
	Risks          map[string]RiskProfile         `json:"risks,omitempty"`
	Project        string                         `json:"project"`
	Data           json.RawMessage                `json:"data"`
	Repos          map[string]gitcheck.Repository `json:"repos"`
	Scope          string                         `json:"scope"`
	MergeOrigin    string                         `json:"mergeOrigin,omitempty"`
}

type revisionOutput struct {
	Body int64
}

type stateOutput struct {
	Body StateSnapshot
}

type actionInput struct {
	Actor string `header:"X-VRN-Actor"`
	Body  Command
}

type actionOutput struct {
	Body actionResult
}

type commandStatusInput struct {
	ID string `path:"id"`
}

type commandStatusOutput struct {
	Body commandRecord
}

type findInput struct {
	Body searchQueryRequest
}

type findOutput struct {
	Body []rag.Hit
}

type searchRawInput struct {
	RawBody []byte
}

type searchOutput struct {
	Status int
	Body   SearchResponse
}

// UniversalSearchRequest is the payload for POST /api/search/universal.
type UniversalSearchRequest struct {
	PreferredPaths []string `json:"preferred_paths,omitempty" maxItems:"16" doc:"Project-relative paths to validate and prioritize in empty code searches"`
	Query          string   `json:"query" required:"false" doc:"Free-text search query across the whole project"`
	Scope          string   `json:"scope,omitempty" doc:"Use code for file names and contents, or recently changed files when the query is empty"`
	Limit          int      `json:"limit,omitempty" doc:"Maximum number of unified results (default 20, max 50)"`
}

// UniversalSearchHit describes one deduplicated, authority-ranked hit across project sources.
type UniversalSearchHit struct {
	Kind       string  `json:"kind"`
	ID         string  `json:"id"`
	Code       string  `json:"code,omitempty"`
	Title      string  `json:"title"`
	Snippet    string  `json:"snippet,omitempty"`
	Path       string  `json:"path,omitempty"`
	Line       int     `json:"line,omitempty"`
	Status     string  `json:"status,omitempty"`
	Stale      bool    `json:"stale,omitempty"`
	Private    bool    `json:"private,omitempty"`
	Score      float64 `json:"score"`
	TargetKind string  `json:"target_kind"`
	TargetID   string  `json:"target_id"`
}

// UniversalSearchResponse is the typed envelope returned by POST /api/search/universal.
type UniversalSearchResponse struct {
	Query  string               `json:"query"`
	Status string               `json:"status"`
	Hits   []UniversalSearchHit `json:"hits"`
	Total  int                  `json:"total"`
}

type universalSearchInput struct {
	Body UniversalSearchRequest
}

type universalSearchOutput struct {
	Status int
	Body   UniversalSearchResponse
}

func (a *App) registerMailAPI(api huma.API, host string) {
	a.registerMailCoreAPI(api, host)
	a.registerMailSearchAPI(api)
}

func (a *App) registerMailCoreAPI(api huma.API, host string) {
	huma.Register(api, huma.Operation{
		OperationID: "get-revision",
		Method:      http.MethodGet,
		Path:        "/api/revision",
		Summary:     "Read current desk revision",
		Errors:      []int{http.StatusForbidden, http.StatusInternalServerError},
	}, func(ctx context.Context, _ *struct{}) (*revisionOutput, error) {
		rev, err := dbgen.New(a.db).GetDeskRev(ctx)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &revisionOutput{Body: rev}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-state",
		Method:      http.MethodGet,
		Path:        "/api/state",
		Summary:     "Read current desk state snapshot",
		Errors:      []int{http.StatusForbidden, http.StatusInternalServerError},
	}, func(ctx context.Context, _ *struct{}) (*stateOutput, error) {
		p := principalFromContext(ctx)
		var state json.RawMessage
		if err := a.db.QueryRow(ctx, stateQuery).Scan(&state); err != nil {
			return nil, mapAPIError(err)
		}
		if !p.IsOperator() {
			var err error
			state, err = filterStateForAgent(state)
			if err != nil {
				return nil, mapAPIError(err)
			}
		}
		state, err := a.coordinatorEngine().annotateTaskPriorities(state)
		if err != nil {
			return nil, mapAPIError(err)
		}
		state, err = annotatePlanMergeWarnings(state, a.repos)
		if err != nil {
			return nil, mapAPIError(err)
		}
		checkoutBranch, checkoutDirty := a.checkoutStatus(ctx)
		snapshot := StateSnapshot{
			Projects:       a.projectDirectory(host),
			ProjectID:      a.identity.projectID,
			RepositoryID:   a.identity.repositoryID,
			BaseBranch:     a.baseBranch(),
			ActiveBranch:   a.activeBranch(),
			CheckoutBranch: checkoutBranch,
			CheckoutDirty:  checkoutDirty,
			Merges:         a.integrations(ctx, state),
			Unblocks:       computeUnblocks(state),
			Risks:          computeRisksWithPolicy(state, a.loadActivePolicy()),
			Project:        a.project,
			Data:           state,
			Repos:          a.repos,
		}
		if a.project != "" {
			snapshot.MergeOrigin = "http://" + host
		}
		return &stateOutput{Body: snapshot}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:      "post-action",
		Method:           http.MethodPost,
		Path:             "/api/action",
		Summary:          "Execute a desk workflow command",
		MaxBodyBytes:     maxAPIBodyBytes,
		SkipValidateBody: true,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusConflict,
			http.StatusUnprocessableEntity,
			http.StatusInternalServerError,
		},
	}, a.postMailAction)

	huma.Register(api, huma.Operation{
		OperationID: "get-command-status",
		Method:      http.MethodGet,
		Path:        "/api/commands/{id}",
		Summary:     "Inspect status and saved outcome of an idempotent command",
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusNotFound,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *commandStatusInput) (*commandStatusOutput, error) {
		p := principalFromContext(ctx)
		rec, err := a.getCommandRecord(ctx, in.ID)
		if err != nil {
			return nil, mapAPIError(err)
		}
		if !p.IsOperator() && rec.Actor != string(p.Role) {
			return nil, huma.Error403Forbidden("Доступ к чужой команде запрещён.")
		}
		return &commandStatusOutput{Body: rec}, nil
	})
}

func (a *App) postMailAction(ctx context.Context, in *actionInput) (*actionOutput, error) {
	p := principalFromContext(ctx)
	action := strings.TrimSpace(in.Body.Action)
	if !p.IsOperator() {
		if !p.IsAgent() || !agentAllowedActions[action] {
			return nil, huma.Error403Forbidden("Действие доступно только разработчику в Почте.")
		}
	}
	cmdActor := string(p.Role)
	if p.IsOperator() {
		cmdActor = "developer"
	}
	cmdID := in.Body.CommandID
	hashPayload := in.Body
	hashPayload.CommandID = ""
	result, err := executeIdempotent(ctx, a, cmdActor, "action", cmdID, hashPayload, func() (actionResult, bool, error) {
		res, err := a.change(ctx, in.Body)
		return res, false, err
	})
	if err != nil {
		return nil, mapAPIError(err)
	}
	switch {
	case p.IsAgent() && action == "plan" && slices.ContainsFunc(in.Body.Rows, hasRequiredPlanChecks):
		result.Warnings = append(result.Warnings, a.currentPlanMergeWarnings(ctx, result.Task, result.Request)...)
	case action == "receive":
		result.Warnings = append(result.Warnings, a.proposalPlanMergeWarnings(in.Body)...)
	case p.IsOperator() && action == "approve":
		result.Warnings = append(result.Warnings, a.approvedPlanMergeWarnings(ctx, result.Task, in.Body.ID)...)
	case p.IsOperator() && action == "take" && result.Request > 0:
		result.Warnings = append(result.Warnings, a.currentPlanMergeWarnings(ctx, result.Task, result.Request)...)
	}
	return &actionOutput{Body: result}, nil
}

func (a *App) registerMailSearchAPI(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID:  "post-find",
		Method:       http.MethodPost,
		Path:         "/api/find",
		Summary:      "Search knowledge hits (legacy compatibility endpoint)",
		MaxBodyBytes: maxAPIBodyBytes,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusNotImplemented,
			http.StatusServiceUnavailable,
		},
	}, func(ctx context.Context, in *findInput) (*findOutput, error) {
		hits, err := a.findContext(ctx, in.Body.Query)
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &findOutput{Body: hits}, nil
	})

	searchReqSchema := api.OpenAPI().Components.Schemas.Schema(reflect.TypeOf(searchQueryRequest{}), true, "SearchQueryRequest")
	huma.Register(api, huma.Operation{
		OperationID:      "post-search",
		Method:           http.MethodPost,
		Path:             "/api/search",
		Summary:          "Search knowledge with structured diagnostics and Git ref verification",
		MaxBodyBytes:     maxAPIBodyBytes,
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
		resp, code := a.searchRaw(ctx, in.RawBody)
		return &searchOutput{Status: code, Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:  "post-search-universal",
		Method:       http.MethodPost,
		Path:         "/api/search/universal",
		Summary:      "Unified operator-only search across docs, ADRs, OpenSpec, tasks, zones, C4, and code",
		MaxBodyBytes: maxAPIBodyBytes,
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *universalSearchInput) (*universalSearchOutput, error) {
		if !principalFromContext(ctx).IsOperator() {
			return nil, huma.Error403Forbidden("Универсальный поиск доступен только оператору.")
		}
		resp, code := a.searchUniversal(ctx, in.Body)
		return &universalSearchOutput{Status: code, Body: resp}, nil
	})
}

func finalizeUniversalHits(ctx context.Context, cands []universalCandidate, tokens []string, limit int, now time.Time) ([]UniversalSearchHit, int) {
	dedup, order := make(map[string]universalCandidate, len(cands)), make([]string, 0, len(cands))
	for _, c := range cands {
		if c.hit.Path != "" && isUniversalNoisePath(c.hit.Path) {
			continue
		}
		key := c.hit.ID
		if key == "" {
			key = c.hit.TargetKind + ":" + c.hit.TargetID
		}
		if prev, exists := dedup[key]; exists {
			dedup[key] = mergeUniversalCandidate(prev, c, tokens, now)
		} else {
			dedup[key], order = c, append(order, key)
		}
	}
	scored := make([]scoredUniversalHit, 0, len(order))
	for _, key := range order {
		c := dedup[key]
		if s := scoreUniversalCandidate(&c, tokens, now); s >= minUniversalScore {
			c.hit.Score = math.Round(s*1000) / 1000
			scored = append(scored, scoredUniversalHit{cand: c, score: s})
		}
	}
	slices.SortFunc(scored, func(a, b scoredUniversalHit) int {
		if c := cmp.Compare(b.score, a.score); c != 0 {
			return c
		}
		if c := cmp.Compare(a.cand.hit.Kind, b.cand.hit.Kind); c != 0 {
			return c
		}
		return cmp.Compare(a.cand.hit.ID, b.cand.hit.ID)
	})
	diversified := applyTopTenDiversity(scored)
	total := len(diversified)
	if len(diversified) > limit {
		diversified = diversified[:limit]
	}
	hits := make([]UniversalSearchHit, 0, len(diversified))
	for _, item := range diversified {
		h := item.cand.hit
		redactUniversalHit(ctx, &h)
		hits = append(hits, h)
	}
	return hits, total
}

func mergeUniversalCandidate(a, b universalCandidate, tokens []string, now time.Time) universalCandidate {
	win, lose := a, b
	if scoreUniversalCandidate(&b, tokens, now) > scoreUniversalCandidate(&a, tokens, now) {
		win, lose = b, a
	}
	win.exactCode = win.exactCode || lose.exactCode
	win.titleScore, win.bodyScore = max(win.titleScore, lose.titleScore), max(win.bodyScore, lose.bodyScore)
	win.tokensMatched = max(win.tokensMatched, lose.tokensMatched)
	if lose.updatedAt.After(win.updatedAt) {
		win.updatedAt = lose.updatedAt
	}
	win.hit.Private = win.hit.Private || lose.hit.Private
	if lose.hit.Stale {
		win.hit.Stale = true
		if lose.hit.Status != "" {
			win.hit.Status = lose.hit.Status
		}
	}
	if win.hit.Snippet == "" || (!win.hasBodySnippet && lose.hasBodySnippet && lose.hit.Snippet != "") {
		win.hit.Snippet, win.hasBodySnippet = lose.hit.Snippet, true
	}
	if win.hit.Line == 0 && lose.hit.Line > 0 {
		win.hit.Line = lose.hit.Line
	}
	return win
}

func scoreUniversalCandidate(c *universalCandidate, tokens []string, now time.Time) float64 {
	base := min(c.bodyScore, 15.0)
	if c.titleScore > 0 {
		base = c.titleScore + base*0.3
	}
	coverageMult := 1.0
	if c.exactCode || (len(tokens) > 1 && c.tokensMatched >= len(tokens)) {
		coverageMult = 1.25
	} else if len(tokens) > 1 || (len(tokens) == 1 && c.tokensMatched == 0) {
		coverageMult = 0.65
	}
	exactBonus, recency := 0.0, 0.0
	if c.exactCode {
		exactBonus = 100.0
	}
	if c.isTemporal && !c.updatedAt.IsZero() {
		if age := now.Sub(c.updatedAt); age <= 7*24*time.Hour {
			recency = 0.15
		} else if age <= 30*24*time.Hour {
			recency = 0.08
		}
	}
	return base*coverageMult*universalAuthorityMultiplier(c, now) + exactBonus + recency
}

func universalAuthorityMultiplier(c *universalCandidate, now time.Time) float64 {
	if c.hit.Stale {
		return 0.35
	}
	switch c.hit.Kind {
	case "spec":
		return 1.35
	case "adr":
		if c.hit.Status == "accepted" {
			return 1.35
		}
		if c.hit.Status == "proposed" {
			return 1.20
		}
		return 0.35
	case "c4":
		return 1.20
	case "task":
		if c.hit.Status != "closed" {
			return 1.20
		}
		if !c.updatedAt.IsZero() && now.Sub(c.updatedAt) > 30*24*time.Hour {
			return 0.65
		}
		return 0.85
	case "doc":
		if c.isActiveChange {
			return 1.20
		}
		return 1.00
	case "code":
		if c.isTestCode {
			return 0.85
		}
		return 1.00
	case "note":
		if c.hit.Status == ZoneDerived {
			return 0.65
		}
		if c.hit.Status == ZonePrivate || c.hit.Private {
			return 0.85
		}
	}
	return 1.00
}

func applyTopTenDiversity(ranked []scoredUniversalHit) []scoredUniversalHit {
	if len(ranked) <= universalTopTenCap {
		return ranked
	}
	top10 := make([]scoredUniversalHit, 0, min(10, len(ranked)))
	var deferred, tail []scoredUniversalHit
	counts := make(map[string]int, 7)
	for _, item := range ranked {
		if len(top10) < 10 {
			if !item.cand.exactCode && counts[item.cand.hit.Kind] >= universalTopTenCap {
				deferred = append(deferred, item)
				continue
			}
			top10 = append(top10, item)
			counts[item.cand.hit.Kind]++
		} else {
			tail = append(tail, item)
		}
	}
	for len(top10) < 10 && len(deferred) > 0 {
		top10, deferred = append(top10, deferred[0]), deferred[1:]
	}
	return append(append(top10, deferred...), tail...)
}

func tokenizeUniversalQuery(queryLower string) []string {
	raw := strings.FieldsFunc(queryLower, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '_' && r != '.'
	})
	seen, out := make(map[string]struct{}, len(raw)), make([]string, 0, len(raw))
	for _, tok := range raw {
		if tok = strings.Trim(tok, "-_."); tok != "" {
			if _, dup := seen[tok]; !dup {
				seen[tok] = struct{}{}
				out = append(out, tok)
			}
		}
	}
	return out
}

func isUniversalNoisePath(p string) bool {
	norm := strings.TrimPrefix(path.Clean(strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")), "./")
	if norm == "" || norm == "." || strings.HasPrefix(norm, "../") {
		return true
	}
	low := strings.ToLower(norm)
	for _, prefix := range []string{"web/src/api/generated/", "internal/desk/dbgen/", "web/src/lib/i18n/locales/", "internal/i18n/locales/"} {
		if strings.HasPrefix(low, prefix) {
			return true
		}
	}
	if low == "web/openapi.json" {
		return true
	}
	for seg := range strings.SplitSeq(low, "/") {
		switch seg {
		case "node_modules", "dist", "build", ".worktrees", "vendor", ".git":
			return true
		}
	}
	base := path.Base(low)
	if base == "package-lock.json" || base == "go.sum" || strings.HasPrefix(base, "bun.lock") {
		return true
	}
	for _, suffix := range []string{".lock", ".xcstrings", ".min.js", ".min.css", ".png", ".jpg", ".jpeg", ".gif", ".ico", ".pdf", ".woff", ".woff2", ".ttf", ".zip", ".gz", ".tar", ".dmg", ".exe", ".so", ".dylib", ".wasm", ".db", ".sqlite"} {
		if strings.HasSuffix(base, suffix) {
			return true
		}
	}
	return false
}

func redactUniversalHit(ctx context.Context, h *UniversalSearchHit) {
	if h.Title != "" {
		if red, _, err := security.Redact(ctx, h.Title); err != nil {
			h.Title = "[REDACTED]"
		} else {
			h.Title, _ = security.StripDangerousUnicode(red)
		}
	}
	if h.Snippet != "" {
		if red, _, err := security.Redact(ctx, h.Snippet); err != nil {
			h.Snippet = "[REDACTED]"
		} else {
			h.Snippet, _ = security.StripDangerousUnicode(red)
		}
	}
}

func clampUniversalText(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	return string([]rune(s)[:maxRunes]) + "..."
}
