package desk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
)

// hasActiveTaintFailClosed returns true when any active unendorsed taint exists
// OR when the taint lookup fails with any error other than pgx.ErrNoRows.
func hasActiveTaintFailClosed(ctx context.Context, q *dbgen.Queries) bool {
	if q == nil {
		return true
	}
	row, err := q.TaintGetAnyActiveUnendorsed(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return false
	}
	if err != nil {
		return true
	}
	return row.Tainted
}

// hasActiveTaskTaintFailClosed returns true when an active unendorsed taint exists
// for taskID OR when the taint lookup fails with any error other than pgx.ErrNoRows.
func hasActiveTaskTaintFailClosed(ctx context.Context, q *dbgen.Queries, taskID string) bool {
	if q == nil || strings.TrimSpace(taskID) == "" {
		return true
	}
	row, err := q.TaintGetActiveUnendorsedByTask(ctx, taskID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false
	}
	if err != nil {
		return true
	}
	return row.Tainted
}

func activeTaintsFailClosed(ctx context.Context, q *dbgen.Queries) []string {
	if q == nil {
		return []string{"taint_check_error"}
	}
	row, err := q.TaintGetAnyActiveUnendorsed(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return []string{"taint_check_error"}
	}
	if !row.Tainted {
		return nil
	}
	src := strings.TrimSpace(row.TaintSource)
	if src == "" {
		src = "untrusted"
	}
	return []string{src}
}

// verifyActionCardReferences checks that every verifiable reference cited in a
// high-risk or escalation_l3 Action Card actually exists in PostgreSQL or Git.
func (e *deskChiefEngine) verifyActionCardReferences(ctx context.Context, q *dbgen.Queries, card coordinator.ActionCardDraft) error {
	if card.RiskLevel != coordinator.RiskHigh && card.Kind != coordinator.CardKindEscalationL3 {
		return nil
	}
	refs := coordinator.ExtractVerifiableRefs(card.Rationale)
	if len(refs) == 0 {
		return errors.New("для high-риска и escalation_l3 требуется минимум одна проверяемая ссылка в rationale")
	}
	for _, ref := range refs {
		if err := e.verifySingleActionCardRef(ctx, q, ref); err != nil {
			return fmt.Errorf("неподтверждённая ссылка %q: %w", ref, err)
		}
	}
	return nil
}

func (e *deskChiefEngine) verifySingleActionCardRef(ctx context.Context, q *dbgen.Queries, rawRef string) error {
	ref := strings.TrimSpace(rawRef)
	upper := strings.ToUpper(ref)
	if strings.HasPrefix(upper, "VRN-") {
		n, err := strconv.ParseInt(strings.TrimPrefix(upper, "VRN-"), 10, 32)
		if err != nil || n <= 0 {
			return errors.New("некорректный номер задачи")
		}
		num := int32(n)
		if _, err := q.SubmitGetTaskIDByNumber(ctx, &num); err != nil {
			return errors.New("задача не найдена в БД")
		}
		return nil
	}

	kind, val, ok := splitVerifiableRef(ref)
	if !ok {
		return errors.New("некорректный формат ссылки")
	}
	switch kind {
	case "dispatch", "dispatch_id":
		id, err := strconv.ParseInt(val, 10, 64)
		if err != nil || id <= 0 {
			return errors.New("некорректный dispatch_id")
		}
		if _, err := q.CoordinatorGetDispatchByID(ctx, id); err != nil {
			return errors.New("dispatch не найден в БД")
		}
		return nil
	case "intake", "intake_id", "intake_job_id":
		if id, err := strconv.ParseInt(val, 10, 64); err == nil && id > 0 {
			if _, err := q.CoordinatorIntakeGetJobByID(ctx, id); err != nil {
				return errors.New("intake job не найден в БД")
			}
			return nil
		}
		jobs, err := q.CoordinatorIntakeListJobs(ctx, dbgen.CoordinatorIntakeListJobsParams{IncludePrivate: true, RowLimit: 200})
		if err != nil {
			return errors.New("ошибка проверки intake job в БД")
		}
		for _, j := range jobs {
			if j.SourceRef == val {
				return nil
			}
		}
		return errors.New("intake source_ref не найден в БД")
	case "claim", "claim_id":
		if _, err := q.ClaimGetConfidentiality(ctx, val); err != nil {
			return errors.New("claim не найден в БД")
		}
		return nil
	case "letter", "letter_id":
		id, err := strconv.ParseInt(val, 10, 64)
		if err != nil || id <= 0 {
			return errors.New("некорректный letter_id")
		}
		if _, err := q.WorkGetLetterPrivate(ctx, id); err != nil {
			return errors.New("письмо не найдено в БД")
		}
		return nil
	case "run", "run_id":
		id, err := strconv.ParseInt(val, 10, 64)
		if err != nil || id <= 0 {
			return errors.New("некорректный run_id")
		}
		if _, err := q.TaintGetActiveRunState(ctx, id); err == nil {
			return nil
		}
		if _, err := q.EvidenceGetLatestRunTreeSHA(ctx, id); err == nil {
			return nil
		}
		return errors.New("work_run не найден в БД")
	case "card", "card_id":
		id, err := strconv.ParseInt(val, 10, 64)
		if err != nil || id <= 0 {
			return errors.New("некорректный card_id")
		}
		if _, err := q.CoordinatorCardGetByID(ctx, id); err != nil {
			return errors.New("карточка не найдена в БД")
		}
		return nil
	case "review", "review_id", "request", "request_id":
		id, err := strconv.ParseInt(val, 10, 64)
		if err != nil || id <= 0 {
			return errors.New("некорректный review/request id")
		}
		if _, err := q.SubmitGetReviewCommits(ctx, id); err != nil {
			return errors.New("review_request не найден в БД")
		}
		return nil
	case "commit":
		if !e.gitCommitExists(ctx, val) {
			return errors.New("коммит не найден в Git")
		}
		return nil
	case "sha", "sha256":
		if _, err := q.ZoneGetBlobMeta(ctx, strings.ToLower(val)); err == nil {
			return nil
		}
		if e.gitCommitExists(ctx, val) {
			return nil
		}
		return errors.New("объект sha не найден в БД и Git")
	default:
		return fmt.Errorf("неподдерживаемый тип ссылки %q", kind)
	}
}

func splitVerifiableRef(ref string) (string, string, bool) {
	idx := strings.IndexAny(ref, ":=#")
	if idx <= 0 {
		return "", "", false
	}
	kind := strings.ToLower(strings.TrimSpace(ref[:idx]))
	val := strings.TrimSpace(ref[idx+1:])
	if kind == "" || val == "" {
		return "", "", false
	}
	return kind, val, true
}

func (e *deskChiefEngine) gitCommitExists(ctx context.Context, sha string) bool {
	if strings.TrimSpace(sha) == "" || e.app == nil {
		return false
	}
	seen := make(map[string]bool)
	checkDir := func(dir string) bool {
		dir = strings.TrimSpace(dir)
		if dir == "" || seen[dir] {
			return false
		}
		seen[dir] = true
		cmd := exec.CommandContext(ctx, "git", "-C", dir, "cat-file", "-e", sha+"^{commit}")
		return cmd.Run() == nil
	}
	for _, r := range e.app.repos {
		if checkDir(r.Path) {
			return true
		}
	}
	return checkDir(e.projectWorkDir())
}

// validateRecoveryActionPayload rejects malformed JSON or unknown recovery_action values with HTTP 400.
func validateRecoveryActionPayload(payload json.RawMessage) error {
	var req struct {
		Action string `json:"action"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		return problem("Некорректный JSON в proposed_action для recovery_action")
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	switch action {
	case "reset_breaker", "retry", "resume":
		return nil
	default:
		return problem(fmt.Sprintf("Неизвестное действие recovery_action %q (разрешены: reset_breaker, retry, resume)", action))
	}
}
