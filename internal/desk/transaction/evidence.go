package transaction

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/eval"
	"vernier/internal/openspec"
)

func (w Work) checkRunOutcomeTree(runID int64, part, commitTree string) error {
	q := dbgen.New(w.Tx)
	holdA0, holdErr := q.RunGetHoldA0State(w.Context, dbgen.RunGetHoldA0StateParams{
		ID:          runID,
		CommitTree:  commitTree,
		EvidenceRef: "",
	})
	if holdErr != nil && !errors.Is(holdErr, pgx.ErrNoRows) {
		return holdErr
	}
	if holdErr == nil && holdA0.HoldLastA0Invalidated {
		if holdA0.FreshTreeSha == "" {
			return problem(fmt.Sprintf("%s: прежние доказательства A0 инвалидированы после правки человека (human_direct / hold_release); повторите проверки на коммите", part))
		}
		if holdA0.FreshTreeSha != commitTree {
			return problem(fmt.Sprintf("%s: Дерево файлов (tree_sha) изменилось после прогона проверок (ожидалось %s, записано %s); повторите проверки на коммите", part, commitTree, holdA0.FreshTreeSha))
		}
		return nil
	}
	recordedTree, err := q.EvidenceGetLatestRunTreeSHA(w.Context, runID)
	if errors.Is(err, pgx.ErrNoRows) {
		run, runErr := q.RunGetActiveParentForWave(w.Context, runID)
		if runErr != nil {
			return runErr
		}
		if run.Repo == "" {
			return nil
		}
		partRow, partErr := q.WorkGetApprovedPartForSubmit(w.Context, dbgen.WorkGetApprovedPartForSubmitParams{
			TaskID: run.TaskID,
			Part:   part,
		})
		if partErr != nil {
			return partErr
		}
		if len(partRow.RequiredChecks) > 0 {
			return problem(fmt.Sprintf("%s: для кодовой части с обязательными проверками отсутствует зафиксированный прогон проверок (tree_sha) для запуска %d; выполните проверки на коммите", part, runID))
		}
		return nil
	}
	if err != nil {
		return err
	}
	if recordedTree != commitTree {
		return problem(fmt.Sprintf("%s: Дерево файлов (tree_sha) изменилось после прогона проверок (ожидалось %s, записано %s); повторите проверки на коммите", part, commitTree, recordedTree))
	}
	return nil
}

func PrepareScenarioEvidence(c Command, requiredChecks []string, pinned *openspec.Bundle, hasRepo bool, commitTree string) ([]openspec.ScenarioEvidence, error) {
	if len(c.Evidence) == 0 && len(requiredChecks) == 0 {
		return nil, nil
	}
	var specs []openspec.ScenarioSpec
	if pinned != nil {
		var err error
		specs, err = pinned.Scenarios()
		if err != nil {
			return nil, problem(err.Error())
		}
	}
	expectedSHA := ""
	if hasRepo {
		expectedSHA = c.SHA
	}
	normalized, err := openspec.NormalizeEvidence(c.Evidence, requiredChecks, specs, expectedSHA)
	if err != nil {
		return nil, problem(fmt.Sprintf("%s: доказательства сценариев. %s", c.Part, err))
	}
	if hasRepo {
		commitTree = strings.TrimSpace(commitTree)
		for i := range normalized {
			if normalized[i].Status == openspec.EvidencePassed {
				if normalized[i].SHA == "" {
					return nil, problem(fmt.Sprintf("%s: доказательства сценариев. сценарий %q: для статуса passed укажите SHA кода", c.Part, normalized[i].Scenario))
				}
				if normalized[i].TreeSHA == "" {
					return nil, problem(fmt.Sprintf("%s: доказательства сценариев. сценарий %q: для статуса passed укажите tree_sha", c.Part, normalized[i].Scenario))
				}
				if commitTree == "" {
					return nil, problem(fmt.Sprintf("%s: доказательства сценариев. сценарий %q: не удалось определить tree_sha предъявленного коммита", c.Part, normalized[i].Scenario))
				}
				if normalized[i].TreeSHA != commitTree {
					return nil, problem(fmt.Sprintf("%s: доказательства сценариев. сценарий %q: tree_sha %q не совпадает с деревом предъявленного коммита %q", c.Part, normalized[i].Scenario, normalized[i].TreeSHA, commitTree))
				}
				if _, err := eval.ValidateIsolatedScenarioReport(normalized[i].Report, c.SHA, commitTree); err != nil {
					return nil, problem(fmt.Sprintf("%s: доказательства сценариев. сценарий %q: %s", c.Part, normalized[i].Scenario, err))
				}
				continue
			}
			if normalized[i].TreeSHA != "" {
				if commitTree == "" {
					return nil, problem(fmt.Sprintf("%s: доказательства сценариев. сценарий %q: не удалось определить tree_sha предъявленного коммита", c.Part, normalized[i].Scenario))
				}
				if normalized[i].TreeSHA != commitTree {
					return nil, problem(fmt.Sprintf("%s: доказательства сценариев. сценарий %q: tree_sha %q не совпадает с деревом предъявленного коммита %q", c.Part, normalized[i].Scenario, normalized[i].TreeSHA, commitTree))
				}
			}
		}
	}
	return normalized, nil
}

func EvidenceDigest(items []openspec.ScenarioEvidence) string {
	raw, _ := json.Marshal(items)
	return fmt.Sprintf("sha256:%x", sha256.Sum256(raw))
}

func (w Work) saveScenarioEvidence(requestID int64, items []openspec.ScenarioEvidence) error {
	q := dbgen.New(w.Tx)
	for pos, item := range items {
		err := q.EvidenceInsertScenario(w.Context, dbgen.EvidenceInsertScenarioParams{
			RequestID:          requestID,
			Position:           int32(pos),
			Capability:         item.Capability,
			Requirement:        item.Requirement,
			Scenario:           item.Scenario,
			Required:           item.Required,
			RequirementVersion: item.RequirementVersion,
			C4Test:             item.C4Test,
			ExecutedTest:       item.Test,
			Status:             item.Status,
			CodeSha:            item.SHA,
			TreeSha:            item.TreeSHA,
			RunReport:          item.Report,
		})
		if err != nil {
			return err
		}
		if !item.Required || item.Status == openspec.EvidenceMissing {
			continue
		}
		attemptID, err := q.EvalInsertCheckAttempt(w.Context, dbgen.EvalInsertCheckAttemptParams{
			RequestID: requestID,
			CheckKey:  item.Scenario,
		})
		if err != nil {
			return err
		}
		ref := strings.TrimSpace(item.Test)
		if ref == "" {
			ref = item.Status
		}
		if item.SHA != "" {
			ref += "@" + item.SHA
		}
		if item.TreeSHA != "" {
			ref += "#tree:" + item.TreeSHA
		}
		passed := item.Status == openspec.EvidencePassed
		if err := q.EvalInsertCheckOutcome(w.Context, dbgen.EvalInsertCheckOutcomeParams{
			AttemptID:   attemptID,
			Passed:      passed,
			EvidenceRef: ref,
		}); err != nil {
			return err
		}
	}
	return nil
}

// A tree can have several evaluations. Match the precise registered outcome for each summary.
func (w Work) checkObservedEvidence(run int64, items []openspec.ScenarioEvidence) error {
	q := dbgen.New(w.Tx)
	for _, item := range items {
		digest, err := eval.ObservedDigest(item.Report)
		if err != nil {
			return problem(err.Error())
		}
		if digest == "" {
			continue
		}
		ok, err := q.EvidenceHasEvaluatorRun(w.Context, dbgen.EvidenceHasEvaluatorRunParams{
			RunID: run, CodeSha: item.SHA, TreeSha: item.TreeSHA, EvidenceRef: "sha256:" + digest,
		})
		if err != nil {
			return err
		}
		if !ok || item.Status != openspec.EvidencePassed {
			return problem("Условия запуска не подтверждены зарегистрированным прогоном для этого коммита и дерева.")
		}
		if run > 0 {
			holdA0, holdErr := q.RunGetHoldA0State(w.Context, dbgen.RunGetHoldA0StateParams{
				ID:          run,
				CommitTree:  item.TreeSHA,
				EvidenceRef: "sha256:" + digest,
			})
			if holdErr != nil && !errors.Is(holdErr, pgx.ErrNoRows) {
				return holdErr
			}
			if holdErr == nil && holdA0.HoldLastA0Invalidated && !holdA0.HasFreshEval {
				return problem("Доказательства A0 инвалидированы после правки человека (human_direct / hold_release); повторите оценку для нового tree_sha.")
			}
		}
	}
	return nil
}
