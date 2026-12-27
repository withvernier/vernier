package transaction

import (
	"context"
	"encoding/json"
	"strings"

	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
	"vernier/internal/gitcheck/factsheet"
)

const commitFactSheetTimeout = factsheet.DefaultTimeout

// FactSheet returns the precomputed Commit Fact Sheet JSON if available.
func (pf *ActionPreflight) FactSheet() json.RawMessage {
	if pf == nil {
		return nil
	}
	return pf.factSheet
}

func (pf *ActionPreflight) matchesFactSheet(c Command, repoKey string) bool {
	return pf != nil && pf.action == "submit" &&
		pf.run == c.Run && pf.task == c.Task && pf.part == c.Part &&
		pf.repo == repoKey && pf.root == c.Root && pf.branch == c.Branch &&
		pf.sha == c.SHA && (pf.factSheetAttempted || len(pf.factSheet) > 0)
}

func preflightCommitFactSheet(ctx context.Context, q *dbgen.Queries, c Command, repo gitcheck.Repository, baseSHA string) json.RawMessage {
	if strings.TrimSpace(repo.Path) == "" || strings.TrimSpace(baseSHA) == "" || strings.TrimSpace(c.SHA) == "" {
		return nil
	}
	buildCtx, cancel := context.WithTimeout(ctx, commitFactSheetTimeout)
	defer cancel()

	var outcomes []factsheet.EvalOutcomeInput
	if c.Run > 0 {
		if treeSHA, err := repo.CommitTreeSHA(buildCtx, c.SHA); err == nil {
			if rows, err := q.EvalListRunOutcomesByTree(buildCtx, dbgen.EvalListRunOutcomesByTreeParams{
				RunID:   c.Run,
				TreeSha: treeSHA,
			}); err == nil {
				outcomes = mapRunOutcomesToFactSheetInput(rows)
			}
		}
	}
	return buildCommitFactSheetJSON(buildCtx, repo.Path, baseSHA, c.SHA, c.Body, outcomes)
}

func (w Work) saveCommitFactSheet(c Command, requestID int64, repo gitcheck.Repository) error {
	q := dbgen.New(w.Tx)
	var raw json.RawMessage
	if pf := ActionPreflightFromContext(w.Context); pf.matchesFactSheet(c, repo.Key) {
		raw = pf.factSheet
	} else {
		raw = w.buildFallbackCommitFactSheet(q, c, repo)
	}
	if len(raw) == 0 {
		return nil
	}
	return q.CommitFactSheetInsert(w.Context, dbgen.CommitFactSheetInsertParams{
		RequestID: requestID,
		Sheet:     raw,
	})
}

func (w Work) buildFallbackCommitFactSheet(q *dbgen.Queries, c Command, repo gitcheck.Repository) json.RawMessage {
	if c.Run <= 0 || strings.TrimSpace(repo.Path) == "" || strings.TrimSpace(c.SHA) == "" {
		return nil
	}
	row, err := q.ResultRiskGetRunBaseScope(w.Context, dbgen.ResultRiskGetRunBaseScopeParams{
		ID:     c.Run,
		TaskID: c.Task,
		Part:   c.Part,
	})
	if err != nil || strings.TrimSpace(row.BaseSha) == "" {
		return nil
	}
	buildCtx, cancel := context.WithTimeout(w.Context, commitFactSheetTimeout)
	defer cancel()

	treeSHA, treeErr := repo.CommitTreeSHA(buildCtx, c.SHA)
	if treeErr != nil {
		return nil
	}
	// Query on transaction context so a build timeout never cancels a DB statement on w.Tx.
	rows, err := q.EvalListRunOutcomesByTree(w.Context, dbgen.EvalListRunOutcomesByTreeParams{
		RunID:   c.Run,
		TreeSha: treeSHA,
	})
	if err != nil {
		return nil
	}
	return buildCommitFactSheetJSON(buildCtx, repo.Path, row.BaseSha, c.SHA, c.Body, mapRunOutcomesToFactSheetInput(rows))
}

func buildCommitFactSheetJSON(
	ctx context.Context,
	repoDir, baseSHA, headSHA, body string,
	outcomes []factsheet.EvalOutcomeInput,
) json.RawMessage {
	sheet, err := factsheet.Build(ctx, factsheet.Input{
		RepoDir:      repoDir,
		BaseSHA:      baseSHA,
		HeadSHA:      headSHA,
		Body:         body,
		EvalOutcomes: outcomes,
		Timeout:      commitFactSheetTimeout,
	})
	if err != nil {
		return nil
	}
	raw, err := json.Marshal(sheet)
	if err != nil || len(raw) == 0 || raw[0] != '{' {
		return nil
	}
	return json.RawMessage(raw)
}

func mapRunOutcomesToFactSheetInput(rows []dbgen.EvalListRunOutcomesByTreeRow) []factsheet.EvalOutcomeInput {
	if len(rows) == 0 {
		return nil
	}
	out := make([]factsheet.EvalOutcomeInput, 0, len(rows))
	for _, row := range rows {
		item := factsheet.EvalOutcomeInput{
			Command: strings.TrimSpace(row.Command),
			Passed:  row.Passed,
		}
		if len(row.FactsJson) > 0 && string(row.FactsJson) != "null" {
			var parsed struct {
				Command      string   `json:"command"`
				Packages     []string `json:"packages"`
				TestsRun     int      `json:"tests_run"`
				TestsPassed  int      `json:"tests_passed"`
				TestsFailed  int      `json:"tests_failed"`
				TestsSkipped int      `json:"tests_skipped"`
			}
			if json.Unmarshal(row.FactsJson, &parsed) == nil {
				if item.Command == "" {
					item.Command = strings.TrimSpace(parsed.Command)
				}
				item.Packages = parsed.Packages
				item.TestsRun = parsed.TestsRun
				item.TestsPassed = parsed.TestsPassed
				item.TestsFailed = parsed.TestsFailed
				item.TestsSkipped = parsed.TestsSkipped
			}
		}
		out = append(out, item)
	}
	return out
}
