package desk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/merge"
	"vernier/internal/gitcheck"
	"vernier/internal/openspec"
	"vernier/internal/security"
)

const oobMailAccount = "git-oob"

var errOOBNotFound = errors.New("Коммит вне процесса не найден.")

type oobTaskOverlap = deskkit.OOBTaskOverlap

type oobStaleClaim struct {
	ClaimID          string   `json:"claim_id"`
	Statement        string   `json:"statement"`
	TopicKey         string   `json:"topic_key,omitempty"`
	ClaimState       string   `json:"claim_state"`
	OverlappingPaths []string `json:"overlapping_paths,omitempty"`
}

type oobDriftCheckResponse struct {
	ID                 int64                    `json:"id"`
	CommitSHA          string                   `json:"commit_sha"`
	ReflexionOK        *bool                    `json:"reflexion_ok"`
	Divergences        []openspec.ReflexionEdge `json:"divergences"`
	Absences           []openspec.ReflexionEdge `json:"absences"`
	AffectedC4         []string                 `json:"affected_c4"`
	AffectedSpecs      []string                 `json:"affected_specs"`
	AffectedADRs       []string                 `json:"affected_adrs"`
	StaleClaims        []oobStaleClaim          `json:"stale_claims"`
	ActiveTaskOverlaps []oobTaskOverlap         `json:"active_task_overlaps"`
}

type oobImpact struct {
	AffectedC4    []string
	AffectedSpecs []string
	AffectedADRs  []string
	ReflexionOK   *bool
	Divergences   []openspec.ReflexionEdge
	Absences      []openspec.ReflexionEdge
}

type activeTaskScope = merge.ActiveTaskScope
type oobCommitRef = merge.OOBCommitRef

func (a *App) resolveOOBRepo(repoKey string) (gitcheck.Repository, bool) {
	if repoKey != "" {
		if repo, ok := a.repos[repoKey]; ok {
			return repo, true
		}
	}
	if a.project != "" {
		if repo, ok := a.repos[a.project]; ok {
			return repo, true
		}
	}
	return gitcheck.Repository{}, false
}

type preparedOOBCommit struct {
	commit          gitcheck.MainCommit
	committedAt     *time.Time
	impact          oobImpact
	overlaps        []oobTaskOverlap
	suggestedTaskID string
	sender          string
	title           string
	body            string
	auditFindings   []security.AuditFinding
}

func (a *App) loadActiveTaskScopes(ctx context.Context, repoKey string) ([]activeTaskScope, error) {
	return merge.LoadActiveTaskScopesWithBase(ctx, a.db, repoKey)
}

func computeOOBTaskOverlaps(scopes []activeTaskScope, commitFiles []string) []oobTaskOverlap {
	return merge.MergeOOBTaskOverlaps(scopes, commitFiles)
}

func classifyOOBImpact(k knowledge.KnowledgeResponse, hasKnowledge bool, files []string) oobImpact {
	res := oobImpact{
		AffectedC4:    []string{},
		AffectedSpecs: []string{},
		AffectedADRs:  []string{},
		Divergences:   []openspec.ReflexionEdge{},
		Absences:      []openspec.ReflexionEdge{},
	}
	if !hasKnowledge {
		return res
	}
	if k.Reflexion != nil {
		ok := k.Reflexion.OK
		res.ReflexionOK = &ok
		if len(k.Reflexion.Divergences) > 0 {
			res.Divergences = slices.Clone(k.Reflexion.Divergences)
		}
		if len(k.Reflexion.Absences) > 0 {
			res.Absences = slices.Clone(k.Reflexion.Absences)
		}
	}
	if len(files) == 0 {
		return res
	}
	lib := openspec.Library{
		Architecture: k.Architecture,
		Specs:        make([]openspec.SpecDocument, len(k.Specs)),
		ADRs:         make([]openspec.DecisionDocument, len(k.ADRs)),
	}
	for i, s := range k.Specs {
		lib.Specs[i] = s.SpecDocument
	}
	for i, d := range k.ADRs {
		lib.ADRs[i] = d.DecisionDocument
	}
	sel := lib.SelectMaterials(openspec.MaterialQuery{
		Stage:      openspec.StagePlanning,
		Paths:      files,
		PartScoped: true,
		Version:    k.SHA,
		Limit:      100,
	})
	if len(sel.Components) > 0 {
		res.AffectedC4 = slices.Clone(sel.Components)
	}
	for _, item := range sel.Items {
		if item.ID == "" {
			continue
		}
		if item.Kind == "spec" && !slices.Contains(res.AffectedSpecs, item.ID) {
			res.AffectedSpecs = append(res.AffectedSpecs, item.ID)
		} else if item.Kind == "adr" && !slices.Contains(res.AffectedADRs, item.ID) {
			res.AffectedADRs = append(res.AffectedADRs, item.ID)
		}
	}
	return res
}

func (a *App) prepareOOBCommit(ctx context.Context, repo gitcheck.Repository, c gitcheck.MainCommit, k knowledge.KnowledgeResponse, hasKnowledge bool, scopes []activeTaskScope) preparedOOBCommit {
	var committedAt *time.Time
	if ts, err := time.Parse(time.RFC3339, strings.TrimSpace(c.CommittedAt)); err == nil {
		committedAt = &ts
	}
	impact := classifyOOBImpact(k, hasKnowledge, c.Files)
	eligibleScopes := merge.FilterActiveTaskScopesForOOB(ctx, repo, oobCommitRef{SHA: c.SHA, CommittedAt: committedAt}, scopes)
	overlaps := computeOOBTaskOverlaps(eligibleScopes, c.Files)
	suggestedTaskID := a.resolveOOBSuggestedTask(ctx, c.Subject, overlaps)
	author, _ := security.StripIngressUnicode(strings.TrimSpace(c.Author))
	if author == "" {
		author = "git"
	}
	subject, _ := security.StripIngressUnicode(strings.TrimSpace(c.Subject))
	if subject == "" {
		subject = "(без сообщения)"
	}

	shortSHA := c.SHA[:min(7, len(c.SHA))]
	rawTitle := fmt.Sprintf("Прямой коммит в %s: %s · %s", repo.Branch, shortSHA, subject)
	rawBody := formatOOBLetterBody(repo.Branch, c, author, subject, impact, overlaps)

	var auditFindings []security.AuditFinding
	if rep, err := security.AuditText(ctx, "git-oob:"+shortSHA, rawTitle+"\n"+rawBody); err == nil {
		auditFindings = rep.Findings
	}
	if redacted, _, err := security.Redact(ctx, rawTitle); err == nil {
		rawTitle = redacted
	}
	if redacted, _, err := security.Redact(ctx, rawBody); err == nil {
		rawBody = redacted
	}
	runes := []rune(rawTitle)
	if len(runes) > 160 {
		rawTitle = string(runes[:159]) + "…"
	}
	return preparedOOBCommit{
		commit: c, committedAt: committedAt, impact: impact, overlaps: overlaps,
		suggestedTaskID: suggestedTaskID, sender: author, title: rawTitle, body: rawBody,
		auditFindings: auditFindings,
	}
}

func (a *App) resolveOOBSuggestedTask(ctx context.Context, subject string, overlaps []oobTaskOverlap) string {
	if matches := ticket.FindAllStringSubmatch(subject, -1); len(matches) > 0 {
		num, _ := strconv.Atoi(matches[0][1])
		for _, m := range matches {
			if m[1] != matches[0][1] {
				num = 0
			}
		}
		if num > 0 {
			if tid, err := dbgen.New(a.db).OOBGetTaskIDByNumber(ctx, int32(num)); err == nil && tid != "" {
				return tid
			}
		}
	}
	if len(overlaps) > 0 {
		return overlaps[0].TaskID
	}
	return ""
}

func formatOOBLetterBody(branch string, c gitcheck.MainCommit, author, subject string, impact oobImpact, overlaps []oobTaskOverlap) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Обнаружен прямой коммит в целевую ветку `%s` в обход стандартного процесса слияния.\n\n", branch)
	fmt.Fprintf(&b, "- Коммит: `%s`\n- Автор: %s\n- Сообщение: %s\n", c.SHA, author, subject)
	if len(c.Files) > 0 {
		shown := c.Files[:min(15, len(c.Files))]
		fmt.Fprintf(&b, "- Изменённые файлы (%d): %s", len(c.Files), strings.Join(shown, ", "))
		if len(c.Files) > 15 {
			fmt.Fprintf(&b, " (+ ещё %d)", len(c.Files)-15)
		}
		b.WriteByte('\n')
	}
	if len(impact.AffectedC4) > 0 {
		fmt.Fprintf(&b, "- Компоненты C4: %s\n", strings.Join(impact.AffectedC4, ", "))
	}
	if len(impact.AffectedSpecs) > 0 {
		fmt.Fprintf(&b, "- Спецификации OpenSpec: %s\n", strings.Join(impact.AffectedSpecs, ", "))
	}
	if len(impact.AffectedADRs) > 0 {
		fmt.Fprintf(&b, "- ADR: %s\n", strings.Join(impact.AffectedADRs, ", "))
	}
	if impact.ReflexionOK != nil {
		if *impact.ReflexionOK {
			b.WriteString("- Проверка архитектуры (Reflexion): OK\n")
		} else {
			fmt.Fprintf(&b, "- Проверка архитектуры (Reflexion): обнаружен дрейф (расхождений: %d, отсутствий: %d)\n", len(impact.Divergences), len(impact.Absences))
		}
	}
	if len(overlaps) > 0 {
		parts := make([]string, len(overlaps))
		for i, ov := range overlaps {
			parts[i] = fmt.Sprintf("%s (%s)", ov.TaskKey, strings.Join(ov.OverlappingPaths, ", "))
		}
		fmt.Fprintf(&b, "- Пересечения с активными задачами: %s\n", strings.Join(parts, "; "))
	}
	return strings.TrimSpace(b.String())
}

func marshalJSONArray(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil || string(raw) == "null" {
		return json.RawMessage("[]")
	}
	return json.RawMessage(raw)
}

func (w work) insertOOBCommit(repo gitcheck.Repository, item preparedOOBCommit) (bool, error) {
	q := dbgen.New(w.Tx)
	skip, err := q.OOBCommitAlreadyTracked(w.Context, dbgen.OOBCommitAlreadyTrackedParams{
		Repo:      repo.Key,
		Branch:    repo.Branch,
		CommitSha: item.commit.SHA,
	})
	if err != nil || skip {
		return false, err
	}

	extID := repo.Key + ":" + repo.Branch + ":" + item.commit.SHA
	letterID, err := q.OOBGetMessageByExternalID(w.Context, dbgen.OOBGetMessageByExternalIDParams{
		Account:    oobMailAccount,
		ExternalID: extID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		prov := provenanceInput{
			Channel: "git", SenderKind: "human", IngressPrincipalID: oobMailAccount,
			AuthorPrincipalID: item.sender, Integrity: "untrusted", Confidentiality: "public",
			AuditFindings: item.auditFindings, SuggestedTaskID: item.suggestedTaskID,
		}
		_, letterID, _, err = w.receiveWithProvenance(Command{
			Task: item.suggestedTaskID, Sender: item.sender, Title: item.title, Body: item.body,
		}, oobMailAccount, extID, prov, true)
	}
	if err != nil {
		return false, err
	}

	lid := letterID
	rowsAffected, err := q.OOBInsertCommit(w.Context, dbgen.OOBInsertCommitParams{
		Repo:               repo.Key,
		Branch:             repo.Branch,
		CommitSha:          item.commit.SHA,
		ParentSha:          item.commit.ParentSHA,
		Author:             item.sender,
		CommittedAt:        item.committedAt,
		Subject:            item.commit.Subject,
		Files:              marshalJSONArray(item.commit.Files),
		AffectedC4:         marshalJSONArray(item.impact.AffectedC4),
		AffectedSpecs:      marshalJSONArray(item.impact.AffectedSpecs),
		AffectedAdrs:       marshalJSONArray(item.impact.AffectedADRs),
		ActiveTaskOverlaps: marshalJSONArray(item.overlaps),
		ReflexionOk:        item.impact.ReflexionOK,
		LetterID:           &lid,
	})
	if err != nil {
		return false, err
	}
	return rowsAffected > 0, nil
}

type oobDriftCheckInput struct {
	ID string `path:"id"`
}

type oobDriftCheckOutput struct {
	Body oobDriftCheckResponse
}

func (a *App) registerOOBAPI(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "post-oob-check-drift",
		Method:      http.MethodPost,
		Path:        "/api/oob/{id}/check-drift",
		Summary:     "Run Reflexion drift, stale claim, and active task overlap check for an out-of-band commit",
		Errors: []int{
			http.StatusBadRequest,
			http.StatusForbidden,
			http.StatusNotFound,
			http.StatusConflict,
			http.StatusInternalServerError,
		},
	}, func(ctx context.Context, in *oobDriftCheckInput) (*oobDriftCheckOutput, error) {
		p := principalFromContext(ctx)
		if !p.IsOperator() && !p.IsAgent() {
			return nil, huma.Error403Forbidden("Недостаточно прав для проверки дрейфа.")
		}
		rawID := strings.TrimSpace(in.ID)
		if rawID == "" {
			return nil, huma.Error400BadRequest("Укажите идентификатор или SHA коммита.")
		}
		resp, err := a.checkOOBDrift(ctx, p, rawID)
		if errors.Is(err, errOOBNotFound) {
			return nil, huma.Error404NotFound(err.Error())
		}
		if err != nil {
			return nil, mapAPIError(err)
		}
		return &oobDriftCheckOutput{Body: resp}, nil
	})
}

func (a *App) checkOOBDrift(ctx context.Context, p Principal, idOrSHA string) (oobDriftCheckResponse, error) {
	q := dbgen.New(a.db)
	var (
		oobID                                                int64
		repoKey, commitSHA                                   string
		filesRaw, storedC4Raw, storedSpecsRaw, storedADRsRaw json.RawMessage
		err                                                  error
	)
	if numID, parseErr := strconv.ParseInt(idOrSHA, 10, 64); parseErr == nil && numID > 0 {
		row, qErr := q.OOBGetCommitByID(ctx, numID)
		err = qErr
		oobID, repoKey, commitSHA = row.ID, row.Repo, row.CommitSha
		filesRaw, storedC4Raw, storedSpecsRaw, storedADRsRaw = row.Files, row.AffectedC4, row.AffectedSpecs, row.AffectedAdrs
	} else {
		row, qErr := q.OOBGetLatestCommitBySHA(ctx, idOrSHA)
		err = qErr
		oobID, repoKey, commitSHA = row.ID, row.Repo, row.CommitSha
		filesRaw, storedC4Raw, storedSpecsRaw, storedADRsRaw = row.Files, row.AffectedC4, row.AffectedSpecs, row.AffectedAdrs
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return oobDriftCheckResponse{}, errOOBNotFound
	}
	if err != nil {
		return oobDriftCheckResponse{}, err
	}

	var files []string
	_ = json.Unmarshal(filesRaw, &files)

	var snapshot knowledge.KnowledgeResponse
	hasKnowledge := false
	if repo, ok := a.repos[a.project]; ok && a.project != "" {
		if headSHA, headErr := repo.Head(ctx, repo.Branch); headErr == nil && headSHA != "" {
			if snap, snapErr := knowledge.BuildSnapshot(ctx, repo, headSHA, checkNoSecrets); snapErr == nil {
				snapshot, hasKnowledge = snap, true
			}
		}
	}
	if !hasKnowledge {
		if snap, kErr := a.readKnowledge(ctx); kErr == nil {
			snapshot, hasKnowledge = snap, true
		}
	}

	impact := classifyOOBImpact(snapshot, hasKnowledge, files)
	if !hasKnowledge {
		_ = json.Unmarshal(storedC4Raw, &impact.AffectedC4)
		_ = json.Unmarshal(storedSpecsRaw, &impact.AffectedSpecs)
		_ = json.Unmarshal(storedADRsRaw, &impact.AffectedADRs)
	}
	scopes, err := a.loadActiveTaskScopes(ctx, repoKey)
	if err != nil {
		return oobDriftCheckResponse{}, err
	}
	repo, _ := a.resolveOOBRepo(repoKey)
	eligibleScopes := merge.FilterActiveTaskScopesForOOB(ctx, repo, oobCommitRef{SHA: commitSHA}, scopes)
	overlaps := computeOOBTaskOverlaps(eligibleScopes, files)
	staleClaims, err := a.findStaleClaimsForFiles(ctx, p, files)
	if err != nil {
		return oobDriftCheckResponse{}, err
	}

	if err := q.OOBUpdateCommitDrift(ctx, dbgen.OOBUpdateCommitDriftParams{
		ReflexionOk:        impact.ReflexionOK,
		AffectedC4:         marshalJSONArray(impact.AffectedC4),
		AffectedSpecs:      marshalJSONArray(impact.AffectedSpecs),
		AffectedAdrs:       marshalJSONArray(impact.AffectedADRs),
		ActiveTaskOverlaps: marshalJSONArray(overlaps),
		ID:                 oobID,
	}); err != nil {
		return oobDriftCheckResponse{}, err
	}

	return oobDriftCheckResponse{
		ID: oobID, CommitSHA: commitSHA, ReflexionOK: impact.ReflexionOK,
		Divergences: impact.Divergences, Absences: impact.Absences,
		AffectedC4: impact.AffectedC4, AffectedSpecs: impact.AffectedSpecs, AffectedADRs: impact.AffectedADRs,
		StaleClaims: staleClaims, ActiveTaskOverlaps: overlaps,
	}, nil
}

func (a *App) findStaleClaimsForFiles(ctx context.Context, p Principal, files []string) ([]oobStaleClaim, error) {
	stale := make([]oobStaleClaim, 0)
	if len(files) == 0 {
		return stale, nil
	}
	listed, err := a.listClaims(ctx, p, 0, "", nil, nil)
	if err != nil {
		return nil, err
	}
	for _, c := range listed.Claims {
		matched := gitcheck.OverlappingPaths(extractClaimPaths(c), files)
		if len(matched) == 0 {
			continue
		}
		isStale := c.ClaimState == ClaimStateStaleInput
		for _, ev := range c.Evidence {
			if isStale || !ev.Stale {
				continue
			}
			var evPaths []string
			for _, in := range extractInputsFromSourceRef(ev.SourceRef) {
				if trimmed := strings.TrimSpace(in.Path); trimmed != "" {
					evPaths = append(evPaths, trimmed)
				}
			}
			if len(gitcheck.OverlappingPaths(evPaths, files)) > 0 {
				isStale = true
			}
		}
		if isStale {
			stale = append(stale, oobStaleClaim{
				ClaimID: c.ID, Statement: c.Statement, TopicKey: c.TopicKey,
				ClaimState: c.ClaimState, OverlappingPaths: matched,
			})
		}
	}
	return stale, nil
}

func extractClaimPaths(c claimView) []string {
	seen := make(map[string]bool)
	add := func(raw string) {
		if p := strings.TrimSpace(raw); p != "" {
			seen[p] = true
		}
	}
	for _, ev := range c.Evidence {
		for _, in := range extractInputsFromSourceRef(ev.SourceRef) {
			add(in.Path)
		}
	}
	for _, raw := range []json.RawMessage{c.SourceLocator, c.Scope} {
		if len(raw) == 0 {
			continue
		}
		var obj struct {
			Path  string   `json:"path"`
			Paths []string `json:"paths"`
		}
		if json.Unmarshal(raw, &obj) == nil {
			add(obj.Path)
			for _, p := range obj.Paths {
				add(p)
			}
		}
	}
	out := make([]string, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}
