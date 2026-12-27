package transaction

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
)

const testWeakeningCheckKey = "test_weakening_guard"

type testGuardEval struct {
	taskID         string
	planRev        int
	planRequestID  int64
	part           string
	runID          int64
	codeSHA        string
	report         gitcheck.TestWeakeningReport
	waivedByLetter int64
}

func (w Work) checkTestGuard(c Command) (*testGuardEval, error) {
	if c.Run == 0 {
		return nil, nil
	}
	runCtx, err := dbgen.New(w.Tx).TestGuardGetActiveRunContext(w.Context, dbgen.TestGuardGetActiveRunContextParams{
		ID:     c.Run,
		TaskID: c.Task,
		Part:   c.Part,
	})
	if err != nil {
		return nil, err
	}
	planRev := int(runCtx.PlanRev)
	planRequestID := runCtx.RequestID
	repoKey, baseSHA := runCtx.Repo, runCtx.BaseSha
	if repoKey == "" {
		return nil, nil
	}
	repo, ok := w.Services.Repos[repoKey]
	if !ok {
		return nil, problem("Репозиторий не подключен")
	}

	var report gitcheck.TestWeakeningReport
	if pf := ActionPreflightFromContext(w.Context); pf.matchesTestGuard(c, repoKey, baseSHA) {
		report, err = pf.testGuardReport, pf.testGuardErr
	} else {
		report, err = repo.CheckTestWeakening(w.Context, baseSHA, c.SHA)
	}
	if err != nil {
		return nil, problem(fmt.Sprintf("%s: проверка ослабления тестов не выполнена: %s", c.Part, err))
	}

	eval := &testGuardEval{
		taskID:        c.Task,
		planRev:       planRev,
		planRequestID: planRequestID,
		part:          c.Part,
		runID:         c.Run,
		codeSHA:       c.SHA,
		report:        report,
	}
	if report.Passed {
		return eval, nil
	}

	waiverLetter, err := w.findApprovedTestGuardWaiver(c.Task, planRev, c.Part, report.Digest)
	if err != nil {
		return nil, err
	}
	if waiverLetter > 0 {
		eval.waivedByLetter = waiverLetter
		return eval, nil
	}

	findingsJSON, err := json.Marshal(report.Findings)
	if err != nil {
		return nil, err
	}
	evidenceRef := fmt.Sprintf("test-guard:%s findings:%d part:%s sha:%s", report.Digest, len(report.Findings), c.Part, c.SHA)
	if err := w.Services.recordFailedTestGuard(w.Context, *eval, findingsJSON, evidenceRef); err != nil {
		return nil, err
	}
	return nil, problem(FormatTestGuardError(c.Part, report))
}

func (w Work) findApprovedTestGuardWaiver(taskID string, planRev int, part, digest string) (int64, error) {
	waiver, err := dbgen.New(w.Tx).TestGuardFindApprovedWaiver(w.Context, dbgen.TestGuardFindApprovedWaiverParams{
		TaskID:  taskID,
		PlanRev: int32(planRev),
		Part:    part,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if hasTestGuardMarker(waiver.ChangeText, digest) {
		return waiver.LetterID, nil
	}
	return 0, nil
}

func hasTestGuardMarker(text, digest string) bool {
	if len(digest) != 64 {
		return false
	}
	marker := "test-guard:" + digest
	search := text
	for {
		idx := strings.Index(search, marker)
		if idx < 0 {
			return false
		}
		end := idx + len(marker)
		if end == len(search) || !isHexOrAlnum(search[end]) {
			return true
		}
		search = search[end:]
	}
}

func isHexOrAlnum(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func FormatTestGuardError(part string, report gitcheck.TestWeakeningReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s: обнаружено ослабление тестов (%d):", part, len(report.Findings))
	for _, f := range report.Findings {
		fmt.Fprintf(&b, " %s:%d %s (%s", f.File, f.Line, f.Function, f.Kind)
		if f.Kind == gitcheck.AssertionsReduced {
			fmt.Fprintf(&b, ": %d -> %d", f.BeforeCount, f.AfterCount)
		}
		b.WriteString(");")
	}
	fmt.Fprintf(&b, " Восстановите тесты или согласуйте критическое изменение A3 с маркером test-guard:%s.", report.Digest)
	return b.String()
}

// recordFailedTestGuard persists failed check_outcome and test_guard_outcome in an independent
// short transaction so rolling back the rejected submit transaction never loses audit evidence.
func (a *Services) recordFailedTestGuard(ctx context.Context, eval testGuardEval, findingsJSON []byte, evidenceRef string) error {
	return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		runID := eval.runID
		if err := q.TestGuardInsertFailedOutcome(ctx, dbgen.TestGuardInsertFailedOutcomeParams{
			TaskID:         eval.taskID,
			PlanRev:        int32(eval.planRev),
			Part:           eval.part,
			RunID:          &runID,
			CodeSha:        eval.codeSHA,
			FindingsDigest: eval.report.Digest,
			Column7:        json.RawMessage(findingsJSON),
			EvidenceRef:    evidenceRef,
		}); err != nil {
			return err
		}
		if eval.planRequestID > 0 {
			attemptID, err := q.EvalInsertCheckAttempt(ctx, dbgen.EvalInsertCheckAttemptParams{
				RequestID: eval.planRequestID,
				CheckKey:  testWeakeningCheckKey,
			})
			if err != nil {
				return err
			}
			if err := q.EvalInsertCheckOutcome(ctx, dbgen.EvalInsertCheckOutcomeParams{
				AttemptID:   attemptID,
				Passed:      false,
				EvidenceRef: evidenceRef,
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

func (w Work) recordTestGuardAccepted(eval *testGuardEval, requestID int64) error {
	if eval == nil {
		return nil
	}
	findingsJSON, err := json.Marshal(eval.report.Findings)
	if err != nil {
		return err
	}
	evidenceRef := fmt.Sprintf("test-guard:%s", eval.report.Digest)
	if eval.waivedByLetter > 0 {
		evidenceRef = fmt.Sprintf("test-guard:%s waived_by_letter:%d", eval.report.Digest, eval.waivedByLetter)
	}
	q := dbgen.New(w.Tx)
	if err := q.TestGuardInsertAcceptedOutcome(w.Context, dbgen.TestGuardInsertAcceptedOutcomeParams{
		TaskID:         eval.taskID,
		PlanRev:        int32(eval.planRev),
		Part:           eval.part,
		RunID:          eval.runID,
		RequestID:      requestID,
		CodeSha:        eval.codeSHA,
		FindingsDigest: eval.report.Digest,
		WaivedByLetter: eval.waivedByLetter,
		Findings:       json.RawMessage(findingsJSON),
		EvidenceRef:    evidenceRef,
	}); err != nil {
		return err
	}
	attemptID, err := q.EvalInsertCheckAttempt(w.Context, dbgen.EvalInsertCheckAttemptParams{
		RequestID: requestID,
		CheckKey:  testWeakeningCheckKey,
	})
	if err != nil {
		return err
	}
	return q.EvalInsertCheckOutcome(w.Context, dbgen.EvalInsertCheckOutcomeParams{
		AttemptID:   attemptID,
		Passed:      true,
		EvidenceRef: evidenceRef,
	})
}
