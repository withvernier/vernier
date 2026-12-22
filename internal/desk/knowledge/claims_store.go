package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck"
)

// Claims stores immutable evidence and resolves its versioned inputs against the project repository.
type Claims struct {
	Queries      *dbgen.Queries
	Repo         *gitcheck.Repository
	CheckSecrets SecretCheck
}

type ClaimCreateRequest struct {
	CommandID       string          `json:"command_id,omitempty"`
	Statement       string          `json:"statement"`
	OriginMessageID *int64          `json:"origin_message_id,omitempty"`
	SourceLocator   json.RawMessage `json:"source_locator,omitempty"`
	Scope           json.RawMessage `json:"scope,omitempty"`
	TopicKey        string          `json:"topic_key,omitempty"`
	Confidentiality string          `json:"confidentiality,omitempty"`
}

type ClaimEvidenceCreateRequest struct {
	CommandID       string          `json:"command_id,omitempty"`
	Kind            string          `json:"kind"`
	Relation        string          `json:"relation"`
	SourceRef       json.RawMessage `json:"source_ref,omitempty"`
	Confidentiality string          `json:"confidentiality,omitempty"`
	InputDigest     string          `json:"input_digest,omitempty"`
	ValidFrom       *time.Time      `json:"valid_from,omitempty"`
	ValidUntil      *time.Time      `json:"valid_until,omitempty"`
	SupersedesID    string          `json:"supersedes_id,omitempty"`
}

type ClaimDraftRequest struct {
	CommandID string `json:"command_id,omitempty"`
	Target    string `json:"target"` // plan | openspec | adr
	TaskID    string `json:"task_id,omitempty"`
	Part      string `json:"part,omitempty"`
	Note      string `json:"note,omitempty"`
}

func claimViewFromDB(row dbgen.Claim) ClaimView {
	v := ClaimView{
		ID:              row.ID,
		Statement:       row.Statement,
		OriginMessageID: row.OriginMessageID,
		SourceLocator:   row.SourceLocator,
		Scope:           row.Scope,
		Integrity:       row.Integrity,
		Confidentiality: row.Confidentiality,
		CreatedAt:       row.CreatedAt,
		Evidence:        []ClaimEvidenceRecord{},
	}
	if row.TopicKey != nil {
		v.TopicKey = *row.TopicKey
	}
	return v
}

func claimEvidenceFromDB(row dbgen.ClaimEvidence) ClaimEvidenceRecord {
	ev := ClaimEvidenceRecord{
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

func (a *Claims) CreateClaim(ctx context.Context, p deskkit.Principal, req ClaimCreateRequest) (ClaimView, error) {
	stmt := strings.TrimSpace(req.Statement)
	if stmt == "" {
		return ClaimView{}, deskkit.Problem("Укажите текст утверждения statement")
	}
	if err := a.CheckSecrets(ctx, stmt); err != nil {
		return ClaimView{}, err
	}

	loc := req.SourceLocator
	if len(loc) == 0 {
		loc = json.RawMessage(`{}`)
	} else if !json.Valid(loc) {
		return ClaimView{}, deskkit.Problem("Поле source_locator должно содержать валидный JSON")
	}
	scope := req.Scope
	if len(scope) == 0 {
		scope = json.RawMessage(`{}`)
	} else if !json.Valid(scope) {
		return ClaimView{}, deskkit.Problem("Поле scope должно содержать валидный JSON")
	}

	integrity := "trusted"
	confidentiality := strings.ToLower(strings.TrimSpace(req.Confidentiality))
	if confidentiality == "" {
		confidentiality = "public"
	}
	if confidentiality != "public" && confidentiality != "private" {
		return ClaimView{}, deskkit.Problem("Поле confidentiality допускает только public или private")
	}

	q := a.Queries
	var originArg *int64
	if req.OriginMessageID != nil && *req.OriginMessageID > 0 {
		prov, err := q.ClaimGetOriginMessageProvenance(ctx, *req.OriginMessageID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ClaimView{}, deskkit.Problem("Исходное сообщение origin_message_id не найдено")
		}
		if err != nil {
			return ClaimView{}, err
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
	if confidentiality == "private" && !p.CanReviewOrMerge() {
		return ClaimView{}, deskkit.Forbidden("Создание приватного утверждения запрещено.")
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
		return ClaimView{}, err
	}
	v := claimViewFromDB(inserted)
	v.ClaimState = ClaimStateUnverified
	return v, nil
}

func normalizeClaimEvidenceRequest(claimID string, req ClaimEvidenceCreateRequest) (id, kind, relation, supersedesID string, sourceRef json.RawMessage, err error) {
	id = strings.TrimSpace(claimID)
	if !deskkit.IsUUID(id) {
		return "", "", "", "", nil, deskkit.Problem("Некорректный идентификатор утверждения")
	}
	kind = strings.ToLower(strings.TrimSpace(req.Kind))
	switch kind {
	case "observation", "attestation", "decision":
	default:
		return "", "", "", "", nil, deskkit.Problem("Укажите kind: observation, attestation или decision")
	}
	relation = strings.ToLower(strings.TrimSpace(req.Relation))
	switch relation {
	case "supports", "contradicts", "supersedes":
	default:
		return "", "", "", "", nil, deskkit.Problem("Укажите relation: supports, contradicts или supersedes")
	}
	supersedesID = strings.TrimSpace(req.SupersedesID)
	if relation == "supersedes" && !deskkit.IsUUID(supersedesID) {
		return "", "", "", "", nil, deskkit.Problem("Для relation=supersedes укажите корректный supersedes_id")
	}
	if relation != "supersedes" && supersedesID != "" {
		return "", "", "", "", nil, deskkit.Problem("Поле supersedes_id допускается только при relation=supersedes")
	}
	if req.ValidFrom != nil && req.ValidUntil != nil && !req.ValidUntil.After(*req.ValidFrom) {
		return "", "", "", "", nil, deskkit.Problem("valid_until должно быть позже valid_from")
	}
	sourceRef = req.SourceRef
	if len(sourceRef) == 0 {
		sourceRef = json.RawMessage(`{}`)
	} else if !json.Valid(sourceRef) {
		return "", "", "", "", nil, deskkit.Problem("Поле source_ref должно содержать валидный JSON")
	}
	return id, kind, relation, supersedesID, sourceRef, nil
}

func (a *Claims) AddClaimEvidence(ctx context.Context, p deskkit.Principal, claimID string, req ClaimEvidenceCreateRequest) (ClaimEvidenceRecord, error) {
	claimID, kind, relation, supersedesID, sourceRef, err := normalizeClaimEvidenceRequest(claimID, req)
	if err != nil {
		return ClaimEvidenceRecord{}, err
	}
	if err := a.CheckSecrets(ctx, string(sourceRef)); err != nil {
		return ClaimEvidenceRecord{}, err
	}

	q := a.Queries
	claimConf, err := q.ClaimGetConfidentiality(ctx, claimID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ClaimEvidenceRecord{}, deskkit.NotFound("Утверждение не найдено")
	}
	if err != nil {
		return ClaimEvidenceRecord{}, err
	}
	if claimConf == "private" && !p.CanReviewOrMerge() {
		return ClaimEvidenceRecord{}, deskkit.NotFound("Утверждение не найдено")
	}

	if supersedesID != "" {
		target, err := q.ClaimGetEvidenceTarget(ctx, supersedesID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ClaimEvidenceRecord{}, deskkit.Problem("Замещаемое основание supersedes_id не найдено")
		}
		if err != nil {
			return ClaimEvidenceRecord{}, err
		}
		if target.ClaimID != claimID {
			return ClaimEvidenceRecord{}, deskkit.Problem("Замещаемое основание относится к другому утверждению")
		}
		if target.Integrity == "trusted" && !p.CanReviewOrMerge() {
			return ClaimEvidenceRecord{}, deskkit.Forbidden("Отмена доверенного основания доступна только уполномоченному оператору.")
		}
	}

	conf := strings.ToLower(strings.TrimSpace(req.Confidentiality))
	if conf == "" {
		conf = claimConf
	}
	if conf != "public" && conf != "private" {
		return ClaimEvidenceRecord{}, deskkit.Problem("Поле confidentiality допускает только public или private")
	}
	// Monotonic privacy inheritance: private claim never produces public evidence.
	if claimConf == "private" {
		conf = "private"
	}
	if conf == "private" && !p.CanReviewOrMerge() {
		return ClaimEvidenceRecord{}, deskkit.Forbidden("Добавление приватного основания запрещено.")
	}

	integrity := "untrusted"
	if p.CanReviewOrMerge() {
		integrity = "trusted"
	}

	digest := strings.ToLower(strings.TrimSpace(req.InputDigest))
	if digest == "" {
		if inputs := ExtractInputsFromSourceRef(sourceRef); len(inputs) > 0 {
			digest = CanonicalSourceInputsDigest(inputs)
		}
	}
	if digest != "" && !validBlobSHA256.MatchString(digest) {
		return ClaimEvidenceRecord{}, deskkit.Problem("Поле input_digest должно быть корректным SHA-256")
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
		return ClaimEvidenceRecord{}, err
	}
	return claimEvidenceFromDB(inserted), nil
}

func (a *Claims) CreateClaimCriterionDraft(ctx context.Context, p deskkit.Principal, claimID string, req ClaimDraftRequest) (ClaimEvidenceRecord, error) {
	target := strings.ToLower(strings.TrimSpace(req.Target))
	switch target {
	case "plan", "openspec", "adr":
	default:
		return ClaimEvidenceRecord{}, deskkit.Problem("Укажите draft target: plan, openspec или adr")
	}

	meta, err := a.Queries.ClaimGetOriginAndConfidentiality(ctx, strings.TrimSpace(claimID))
	if errors.Is(err, pgx.ErrNoRows) {
		return ClaimEvidenceRecord{}, deskkit.NotFound("Утверждение не найдено")
	}
	if err != nil {
		return ClaimEvidenceRecord{}, err
	}
	originMsgID := meta.OriginMessageID
	claimConf := meta.Confidentiality
	if claimConf == "private" && !p.CanReviewOrMerge() {
		return ClaimEvidenceRecord{}, deskkit.NotFound("Утверждение не найдено")
	}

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
		return ClaimEvidenceRecord{}, err
	}

	// Stored strictly as claim_evidence(kind='decision', relation='supports') to satisfy the
	// claim_evidence CHECK constraint; evaluateClaimState ignores draft_link rows when computing
	// ClaimStateVerified. Never mutates current_plan, plan_rev, accepted parts, active work_run, or Git.
	return a.AddClaimEvidence(ctx, p, claimID, ClaimEvidenceCreateRequest{
		Kind:            "decision",
		Relation:        "supports",
		SourceRef:       rawRef,
		Confidentiality: claimConf,
	})
}

func (a *Claims) ListClaims(ctx context.Context, p deskkit.Principal, originMsgID int64, topicKey string, recordedAt, validAt *time.Time) (ClaimsListResponse, error) {
	q := a.Queries
	excludePrivate := !p.CanReviewOrMerge()
	claimRows, err := q.ClaimList(ctx, dbgen.ClaimListParams{
		ExcludePrivate:  excludePrivate,
		OriginMessageID: originMsgID,
		TopicKey:        topicKey,
	})
	if err != nil {
		return ClaimsListResponse{}, err
	}

	claims := make([]ClaimView, 0, len(claimRows))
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
			return ClaimsListResponse{}, err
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
	return ClaimsListResponse{Claims: claims}, nil
}
