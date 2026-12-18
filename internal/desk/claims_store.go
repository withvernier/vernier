package desk

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
)

func claimViewFromDB(row dbgen.Claim) claimView {
	v := claimView{
		ID:              row.ID,
		Statement:       row.Statement,
		OriginMessageID: row.OriginMessageID,
		SourceLocator:   row.SourceLocator,
		Scope:           row.Scope,
		Integrity:       row.Integrity,
		Confidentiality: row.Confidentiality,
		CreatedAt:       row.CreatedAt,
		Evidence:        []claimEvidenceRecord{},
	}
	if row.TopicKey != nil {
		v.TopicKey = *row.TopicKey
	}
	return v
}

func claimEvidenceFromDB(row dbgen.ClaimEvidence) claimEvidenceRecord {
	ev := claimEvidenceRecord{
		ID:              row.ID,
		ClaimID:         row.ClaimID,
		Kind:            row.Kind,
		Relation:        row.Relation,
		SourceRef:       row.SourceRef,
		Integrity:       row.Integrity,
		Confidentiality: row.Confidentiality,
		ValidFrom:       row.ValidFrom,
		ValidUntil:      row.ValidUntil,
		RecordedAt:      row.RecordedAt,
	}
	if row.ActorID != nil {
		ev.ActorID = *row.ActorID
	}
	if row.InputDigest != nil {
		ev.InputDigest = *row.InputDigest
	}
	if row.SupersedesID != nil {
		ev.SupersedesID = *row.SupersedesID
	}
	return ev
}

func (a *App) createClaim(ctx context.Context, p Principal, req claimCreateRequest) (claimView, error) {
	stmt := strings.TrimSpace(req.Statement)
	if stmt == "" {
		return claimView{}, problem("Укажите текст утверждения statement")
	}
	if err := checkNoSecrets(ctx, stmt); err != nil {
		return claimView{}, err
	}

	loc := req.SourceLocator
	if len(loc) == 0 {
		loc = json.RawMessage(`{}`)
	} else if !json.Valid(loc) {
		return claimView{}, problem("Поле source_locator должно содержать валидный JSON")
	}
	scope := req.Scope
	if len(scope) == 0 {
		scope = json.RawMessage(`{}`)
	} else if !json.Valid(scope) {
		return claimView{}, problem("Поле scope должно содержать валидный JSON")
	}

	integrity := "trusted"
	confidentiality := strings.ToLower(strings.TrimSpace(req.Confidentiality))
	if confidentiality == "" {
		confidentiality = "public"
	}
	if confidentiality != "public" && confidentiality != "private" {
		return claimView{}, problem("Поле confidentiality допускает только public или private")
	}

	q := dbgen.New(a.db)
	var originArg *int64
	if req.OriginMessageID != nil && *req.OriginMessageID > 0 {
		prov, err := q.ClaimGetOriginMessageProvenance(ctx, *req.OriginMessageID)
		if errors.Is(err, pgx.ErrNoRows) {
			return claimView{}, problem("Исходное сообщение origin_message_id не найдено")
		}
		if err != nil {
			return claimView{}, err
		}
		// Monotonic confidentiality & integrity inheritance from origin message.
		if prov.Confidentiality == "private" {
			confidentiality = "private"
		}
		if prov.Integrity == "untrusted" {
			integrity = "untrusted"
		}
		id := *req.OriginMessageID
		originArg = &id
	}

	var topicArg *string
	if tk := strings.TrimSpace(req.TopicKey); tk != "" {
		topicArg = &tk
	}

	inserted, err := q.ClaimInsert(ctx, dbgen.ClaimInsertParams{
		Statement:       stmt,
		OriginMessageID: originArg,
		SourceLocator:   loc,
		Scope:           scope,
		TopicKey:        topicArg,
		Integrity:       integrity,
		Confidentiality: confidentiality,
	})
	if err != nil {
		return claimView{}, err
	}
	v := claimViewFromDB(inserted)
	v.ClaimState = ClaimStateUnverified
	return v, nil
}

func (a *App) addClaimEvidence(ctx context.Context, p Principal, claimID string, req claimEvidenceCreateRequest) (claimEvidenceRecord, error) {
	claimID = strings.TrimSpace(claimID)
	if !syncUUIDPattern.MatchString(claimID) {
		return claimEvidenceRecord{}, problem("Некорректный идентификатор утверждения")
	}
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	switch kind {
	case "observation", "attestation", "decision":
	default:
		return claimEvidenceRecord{}, problem("Укажите kind: observation, attestation или decision")
	}
	relation := strings.ToLower(strings.TrimSpace(req.Relation))
	switch relation {
	case "supports", "contradicts", "supersedes":
	default:
		return claimEvidenceRecord{}, problem("Укажите relation: supports, contradicts или supersedes")
	}
	supersedesID := strings.TrimSpace(req.SupersedesID)
	if relation == "supersedes" && !syncUUIDPattern.MatchString(supersedesID) {
		return claimEvidenceRecord{}, problem("Для relation=supersedes укажите корректный supersedes_id")
	}
	if relation != "supersedes" && supersedesID != "" {
		return claimEvidenceRecord{}, problem("Поле supersedes_id допускается только при relation=supersedes")
	}
	if req.ValidFrom != nil && req.ValidUntil != nil && !req.ValidUntil.After(*req.ValidFrom) {
		return claimEvidenceRecord{}, problem("valid_until должно быть позже valid_from")
	}

	sourceRef := req.SourceRef
	if len(sourceRef) == 0 {
		sourceRef = json.RawMessage(`{}`)
	} else if !json.Valid(sourceRef) {
		return claimEvidenceRecord{}, problem("Поле source_ref должно содержать валидный JSON")
	}
	if err := checkNoSecrets(ctx, string(sourceRef)); err != nil {
		return claimEvidenceRecord{}, err
	}

	q := dbgen.New(a.db)
	claimConf, err := q.ClaimGetConfidentiality(ctx, claimID)
	if errors.Is(err, pgx.ErrNoRows) {
		return claimEvidenceRecord{}, huma.Error404NotFound("Утверждение не найдено")
	}
	if err != nil {
		return claimEvidenceRecord{}, err
	}

	if supersedesID != "" {
		target, err := q.ClaimGetEvidenceTarget(ctx, supersedesID)
		if errors.Is(err, pgx.ErrNoRows) {
			return claimEvidenceRecord{}, problem("Замещаемое основание supersedes_id не найдено")
		}
		if err != nil {
			return claimEvidenceRecord{}, err
		}
		if target.ClaimID != claimID {
			return claimEvidenceRecord{}, problem("Замещаемое основание относится к другому утверждению")
		}
		if target.Integrity == "trusted" && !p.IsOperator() {
			return claimEvidenceRecord{}, huma.Error403Forbidden("Отмена доверенного основания доступна только уполномоченному оператору.")
		}
	}

	conf := strings.ToLower(strings.TrimSpace(req.Confidentiality))
	if conf == "" {
		conf = claimConf
	}
	if conf != "public" && conf != "private" {
		return claimEvidenceRecord{}, problem("Поле confidentiality допускает только public или private")
	}
	// Monotonic privacy inheritance: private claim never produces public evidence.
	if claimConf == "private" {
		conf = "private"
	}

	integrity := "untrusted"
	if p.IsOperator() {
		integrity = "trusted"
	}

	digest := strings.ToLower(strings.TrimSpace(req.InputDigest))
	if digest == "" {
		if inputs := extractInputsFromSourceRef(sourceRef); len(inputs) > 0 {
			digest = CanonicalSourceInputsDigest(inputs)
		}
	}
	if digest != "" && !validBlobSHA256.MatchString(digest) {
		return claimEvidenceRecord{}, problem("Поле input_digest должно быть корректным SHA-256")
	}

	var digestArg, supersedesArg *string
	if digest != "" {
		digestArg = &digest
	}
	if supersedesID != "" {
		supersedesArg = &supersedesID
	}
	actorID := p.ID
	inserted, err := q.ClaimInsertEvidence(ctx, dbgen.ClaimInsertEvidenceParams{
		ClaimID:         claimID,
		Kind:            kind,
		Relation:        relation,
		SourceRef:       sourceRef,
		ActorID:         &actorID,
		Integrity:       integrity,
		Confidentiality: conf,
		InputDigest:     digestArg,
		ValidFrom:       req.ValidFrom,
		ValidUntil:      req.ValidUntil,
		SupersedesID:    supersedesArg,
	})
	if err != nil {
		return claimEvidenceRecord{}, err
	}
	return claimEvidenceFromDB(inserted), nil
}

func (a *App) createClaimCriterionDraft(ctx context.Context, p Principal, claimID string, req claimDraftRequest) (claimEvidenceRecord, error) {
	target := strings.ToLower(strings.TrimSpace(req.Target))
	switch target {
	case "plan", "openspec", "adr":
	default:
		return claimEvidenceRecord{}, problem("Укажите draft target: plan, openspec или adr")
	}

	meta, err := dbgen.New(a.db).ClaimGetOriginAndConfidentiality(ctx, strings.TrimSpace(claimID))
	if errors.Is(err, pgx.ErrNoRows) {
		return claimEvidenceRecord{}, huma.Error404NotFound("Утверждение не найдено")
	}
	if err != nil {
		return claimEvidenceRecord{}, err
	}
	originMsgID := meta.OriginMessageID
	claimConf := meta.Confidentiality

	refObj := map[string]any{
		"draft_target":       target,
		"evidence_role":      "draft_link",
		"private_restricted": claimConf == "private",
	}
	if originMsgID != nil {
		refObj["origin_message_id"] = *originMsgID
	}
	if tid := strings.TrimSpace(req.TaskID); tid != "" {
		refObj["task_id"] = tid
	}
	if part := strings.TrimSpace(req.Part); part != "" {
		refObj["part"] = part
	}
	if note := strings.TrimSpace(req.Note); note != "" {
		refObj["note"] = note
	}
	rawRef, err := json.Marshal(refObj)
	if err != nil {
		return claimEvidenceRecord{}, err
	}

	// Stored strictly as claim_evidence(kind='decision', relation='supports') to satisfy the
	// claim_evidence CHECK constraint; evaluateClaimState ignores draft_link rows when computing
	// ClaimStateVerified. Never mutates current_plan, plan_rev, accepted parts, active work_run, or Git.
	return a.addClaimEvidence(ctx, p, claimID, claimEvidenceCreateRequest{
		Kind:            "decision",
		Relation:        "supports",
		SourceRef:       rawRef,
		Confidentiality: claimConf,
	})
}

func (a *App) listClaims(ctx context.Context, p Principal, originMsgID int64, topicKey string, recordedAt, validAt *time.Time) (claimsListResponse, error) {
	q := dbgen.New(a.db)
	excludePrivate := !p.IsOperator()
	claimRows, err := q.ClaimList(ctx, dbgen.ClaimListParams{
		ExcludePrivate:  excludePrivate,
		OriginMessageID: originMsgID,
		TopicKey:        topicKey,
	})
	if err != nil {
		return claimsListResponse{}, err
	}

	claims := make([]claimView, 0, len(claimRows))
	claimIndex := make(map[string]int, len(claimRows))
	claimIDs := make([]string, 0, len(claimRows))
	for _, row := range claimRows {
		v := claimViewFromDB(row)
		claimIndex[v.ID] = len(claims)
		claimIDs = append(claimIDs, v.ID)
		claims = append(claims, v)
	}

	if len(claimIDs) > 0 {
		evRows, err := q.ClaimListEvidenceByClaimIDs(ctx, dbgen.ClaimListEvidenceByClaimIDsParams{
			ClaimIds:       claimIDs,
			ExcludePrivate: excludePrivate,
		})
		if err != nil {
			return claimsListResponse{}, err
		}
		for _, row := range evRows {
			ev := claimEvidenceFromDB(row)
			if idx, ok := claimIndex[ev.ClaimID]; ok {
				claims[idx].Evidence = append(claims[idx].Evidence, ev)
			}
		}
	}

	// Batch all distinct git_file paths across active observations into a single
	// repo.Head + repo.Documents call to avoid N+1 Git subprocesses.
	snapshot := a.loadClaimGitSnapshot(ctx, claims, recordedAt, validAt)

	// Compute claim_state strictly AFTER subject-scoped filtering of claims & evidence.
	for i := range claims {
		claims[i].ClaimState, claims[i].Evidence = a.evaluateClaimStateWithSnapshot(ctx, claims[i].Evidence, recordedAt, validAt, snapshot)
	}
	return claimsListResponse{Claims: claims}, nil
}
