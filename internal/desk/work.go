package desk

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/openspec"
	"vernier/internal/security"
)

//go:embed tables.sql
var tables string

//go:embed state.sql
var stateQuery string

type Criteria struct {
	Paths          []string
	Depends        []string `json:",omitempty"`
	Text           string
	Source         int64
	Inputs         []InputRef `json:"Inputs,omitempty"`
	RequiredChecks []string   `json:"required_checks,omitempty"`
}
type QuestionImpact struct {
	Task   string `json:"task"`
	Option string `json:"option,omitempty"`
	Reason string `json:"reason,omitempty"`
}

type DiffCommentInput struct {
	FilePath   string `json:"file_path"`
	LineNumber int    `json:"line_number"`
	LineKey    string `json:"line_key,omitempty" required:"false"`
	CommitSHA  string `json:"commit_sha,omitempty" required:"false"`
	Body       string `json:"body"`
}
type actionResult struct {
	Rev      int64                           `json:"rev,omitempty"`
	Run      int64                           `json:"run,omitempty"`
	Handoff  int64                           `json:"handoff,omitempty"`
	Check    int64                           `json:"check,omitempty"`
	Task     string                          `json:"task"`
	Letter   int64                           `json:"letter,omitempty"`
	Letters  []int64                         `json:"letters,omitempty"`
	Synced   int                             `json:"synced,omitempty"`
	Request  int64                           `json:"request,omitempty"`
	Delivery string                          `json:"delivery,omitempty"`
	Warnings []openspec.PlanPreflightWarning `json:"warnings,omitempty"`
	private  bool
}

type Command struct {
	CommandID                                                  string `json:"command_id,omitempty"`
	ConfirmL3                                                  bool   `json:"confirm_l3,omitempty"`
	PageSHA256                                                 string `json:"page_sha256,omitempty"`
	Passed                                                     *bool  `json:"passed,omitempty"`
	Digest                                                     string `json:"digest,omitempty"`
	Plan                                                       int
	Change, Verdict                                            string
	Decisions                                                  []PartDecision
	Run                                                        int64
	Handoff                                                    int64 `json:"handoff,omitempty"`
	Holder, Recipient                                          string
	Accept                                                     bool            `json:"accept,omitempty"`
	HandoffSummary                                             *HandoffSummary `json:"handoff_summary,omitempty"`
	Root, Branch                                               string
	Spec                                                       string
	OpenSpec                                                   *openspec.Bundle            `json:"openspec,omitempty"`
	Evidence                                                   []openspec.ScenarioEvidence `json:"evidence,omitempty"`
	DiffComments                                               []DiffCommentInput          `json:"diff_comments,omitempty" required:"false"`
	Impact                                                     []string                    `json:"impact,omitempty"`
	PDF                                                        []string
	Replace                                                    bool
	Options                                                    []string
	RecommendedOption                                          string           `json:"recommended_option,omitempty"`
	RecommendReason                                            string           `json:"recommend_reason,omitempty"`
	Impacts                                                    []QuestionImpact `json:"impacts,omitempty"`
	Answer, Issue, JiraBody                                    string
	Publish                                                    bool
	Rev                                                        int64
	Action, Task, Title, Body, Sender, Repo, Parent, SHA, Part string
	ID                                                         int64
	Private, Group                                             bool
	ApprovePlan                                                *bool `json:"approve_plan,omitempty"`
	Rows                                                       []Criteria
	TaintSource                                                string        `json:"taint_source,omitempty"`
	TrustLevel                                                 string        `json:"trust_level,omitempty"`
	Endorsed                                                   bool          `json:"endorsed,omitempty"`
	EndorsedBy                                                 string        `json:"endorsed_by,omitempty"`
	Source                                                     string        `json:"source,omitempty"`
	Target                                                     string        `json:"target,omitempty"`
	Conflicts                                                  []string      `json:"conflicts,omitempty"`
	Tasks                                                      []string      `json:"tasks,omitempty"`
	SyncItems                                                  []SyncRequest `json:"sync_items,omitempty"`
	Status                                                     string        `json:"status,omitempty"`
	Reason                                                     string        `json:"reason,omitempty"`
	SupersededBy                                               string        `json:"superseded_by,omitempty"`
}
type problem string

func (p problem) Error() string { return string(p) }

const stale = problem("Карточка изменилась. Обновите страницу и проверьте новую версию.")

type work struct {
	context.Context
	pgx.Tx
	app *App
}

func (w work) create(title, parent, proposal, repo string, group bool) (string, error) {
	title = strings.TrimSpace(title)
	if title == "" || len([]rune(title)) > 160 {
		return "", problem("Укажите название до 160 символов")
	}
	kind := "work"
	if group {
		kind = "group"
		repo = ""
	} else {
		repo = strings.TrimSpace(repo)
		if _, registered := w.app.repos[repo]; !registered && strings.EqualFold(repo, "none") {
			repo = ""
		} else if repo == "" && w.app.project != "" {
			if _, ok := w.app.repos[w.app.project]; ok {
				repo = w.app.project
			}
		}
	}
	r, ok := w.app.repos[repo]
	if repo != "" && !ok {
		return "", problem("Репозиторий не подключен")
	}
	branch := r.Branch
	if repo != "" {
		if activeRepo, activeOK := w.app.activeRepo(); activeOK && activeRepo.Key == repo && activeRepo.Branch != "" {
			branch = activeRepo.Branch
		}
	}
	q := dbgen.New(w.Tx)
	id, err := q.WorkInsertTask(w.Context, dbgen.WorkInsertTaskParams{
		ParentID:   parent,
		Kind:       kind,
		Title:      title,
		ProposalID: proposal,
	})
	if err != nil {
		return "", err
	}
	return id, q.WorkInsertItem(w.Context, dbgen.WorkInsertItemParams{
		TaskID: id,
		Repo:   repo,
		Branch: branch,
	})
}

func (w work) presentResult(c Command) (int64, error) {
	if err := w.checkCritical(c.Task, c.Part); err != nil {
		return 0, err
	}
	q := dbgen.New(w.Tx)
	row, err := q.WorkGetApprovedPartForSubmit(w.Context, dbgen.WorkGetApprovedPartForSubmitParams{
		TaskID: c.Task,
		Part:   c.Part,
	})
	if err != nil {
		return 0, err
	}
	rev := row.PlanRev
	if c.Plan > 0 && c.Plan != int(rev) {
		return 0, stale
	}
	repo := row.Repo
	requiredChecks := row.RequiredChecks
	var pinned *openspec.Bundle
	if len(row.Bundle) > 0 && string(row.Bundle) != "null" {
		var b openspec.Bundle
		if err := json.Unmarshal(row.Bundle, &b); err != nil {
			return 0, err
		}
		pinned = &b
	}
	if c.Body == "" {
		return 0, problem("Укажите результат и способ проверки")
	}
	commits := map[string]string{}
	var commitTree string
	if repo != "" {
		r, ok := w.app.repos[repo]
		if !ok {
			return 0, problem("Репозиторий не подключен")
		}
		if err := r.CheckCommit(w.Context, c.SHA); err != nil {
			return 0, problem(err.Error())
		}
		var err error
		commitTree, err = r.CommitTreeSHA(w.Context, c.SHA)
		if err != nil {
			return 0, problem(err.Error())
		}
		if c.Run > 0 {
			if err := w.checkRunOutcomeTree(c.Run, c.Part, commitTree); err != nil {
				return 0, err
			}
		}
		if pinned != nil {
			contents := make(map[string]string, len(pinned.Files))
			for _, file := range pinned.Files {
				contents[file.Path] = file.Body
			}
			deltas := "openspec/changes/" + pinned.Change + "/specs"
			if err := r.CheckPinnedFiles(w.Context, c.SHA, deltas, contents); err != nil {
				return 0, problem(fmt.Sprintf("%s: OpenSpec. %s. Восстановите согласованные файлы или пересогласуйте план.", c.Part, err))
			}
		}
		commits[repo] = c.SHA
	} else if c.SHA != "" {
		return 0, problem("Для отчета SHA не нужен")
	}
	evidence, err := prepareScenarioEvidence(c, requiredChecks, pinned, repo != "", commitTree)
	if err != nil {
		return 0, err
	}
	if err := w.checkObservedEvidence(c.Run, evidence); err != nil {
		return 0, err
	}
	refInput := c.Body + "\x00" + c.SHA
	if len(evidence) > 0 {
		refInput += "\x00" + evidenceDigest(evidence)
	}
	ref := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(refInput)))
	commitsJSON, err := json.Marshal(commits)
	if err != nil {
		return 0, err
	}
	part := c.Part
	id, e := q.WorkInsertResultReviewRequest(w.Context, dbgen.WorkInsertResultReviewRequestParams{
		TaskID:      c.Task,
		PlanRev:     rev,
		Part:        &part,
		ArtifactRef: ref,
		Commits:     commitsJSON,
	})
	if e == nil {
		e = q.WorkInsertSubmission(w.Context, dbgen.WorkInsertSubmissionParams{
			RequestID: id,
			Body:      c.Body,
		})
	}
	if e == nil && repo != "" {
		e = w.saveResultRisk(c, id, w.app.repos[repo])
	}
	if e == nil && len(evidence) > 0 {
		e = w.saveScenarioEvidence(id, evidence)
	}
	return id, e
}

func (w work) decide(id int64, verdict, comment string) error {
	if verdict == "return" && strings.TrimSpace(comment) == "" {
		return problem("Укажите, что доработать")
	}
	return dbgen.New(w.Tx).WorkInsertDecision(w.Context, dbgen.WorkInsertDecisionParams{
		RequestID: id,
		Verdict:   verdict,
		Reason:    &comment,
	})
}

func (w work) verify(task string) error {
	q := dbgen.New(w.Tx)
	items, err := q.WorkListMergeDueItems(w.Context, task)
	if err != nil {
		return err
	}
	if len(items) == 0 {
		return problem("Нет ожидающих слияния версий")
	}
	taskBranch := ""
	if revCtx, ctxErr := q.PlanGetNextRevContext(w.Context, task); ctxErr == nil {
		taskBranch = strings.TrimSpace(revCtx.Branch)
	}
	for _, it := range items {
		r, ok := w.app.repos[it.Repo]
		if !ok {
			return problem("Подключите исходный репозиторий")
		}
		if taskBranch != "" {
			r.Branch = taskBranch
		}
		h, e := r.Verify(w.Context, it.Sha)
		if e != nil {
			return problem(e.Error())
		}
		if e = q.WorkInsertGitProof(w.Context, dbgen.WorkInsertGitProofParams{
			RequestID:      it.RequestID,
			Repo:           r.Key,
			Branch:         r.Branch,
			ReviewedCommit: it.Sha,
			ObservedHead:   h,
		}); e != nil {
			return e
		}
	}
	return nil
}

func checkNoSecrets(ctx context.Context, fields ...string) error {
	var nonEmpty []string
	for _, field := range fields {
		if strings.TrimSpace(field) != "" {
			nonEmpty = append(nonEmpty, field)
		}
	}
	if len(nonEmpty) == 0 {
		return nil
	}
	hasSecret, findings, err := security.HasSecrets(ctx, strings.Join(nonEmpty, "\n"))
	if err != nil {
		return problem("Не удалось проверить текст на наличие секретов. Повторите попытку позже.")
	}
	if hasSecret {
		return problem(fmt.Sprintf("Текст содержит возможный секрет (%s). Удалите секрет перед отправкой.", security.FormatRuleIDs(findings)))
	}
	return nil
}

const maxDiffComments = 100

var diffCommentSHAPattern = regexp.MustCompile(`^[0-9a-fA-F]{7,40}$`)

func normalizeDiffComments(ctx context.Context, raw []DiffCommentInput, fallbackSHA string) ([]DiffCommentInput, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if len(raw) > maxDiffComments {
		return nil, problem("Слишком много комментариев к diff (максимум 100)")
	}
	fallbackSHA = strings.TrimSpace(fallbackSHA)
	clean := make([]DiffCommentInput, 0, len(raw))
	secretFields := make([]string, 0, len(raw)*2)
	for _, c := range raw {
		filePath := strings.TrimSpace(c.FilePath)
		body := strings.TrimSpace(c.Body)
		lineKey := strings.TrimSpace(c.LineKey)
		commitSHA := strings.TrimSpace(c.CommitSHA)
		if commitSHA == "" {
			commitSHA = fallbackSHA
		}
		if filePath == "" || len([]rune(filePath)) > 512 || strings.Contains(filePath, "\x00") || strings.Contains(filePath, "..") {
			return nil, problem("Укажите корректный путь файла в комментарии к diff")
		}
		if c.LineNumber < 1 {
			return nil, problem("Укажите номер строки >= 1 в комментарии к diff")
		}
		if body == "" || len([]rune(body)) > 2000 {
			return nil, problem("Заполните текст комментария к diff (до 2000 символов)")
		}
		if len([]rune(lineKey)) > 600 {
			return nil, problem("Слишком длинный ключ строки в комментарии к diff")
		}
		if commitSHA != "" && !diffCommentSHAPattern.MatchString(commitSHA) {
			return nil, problem("Некорректный commit_sha в комментарии к diff")
		}
		clean = append(clean, DiffCommentInput{
			FilePath:   filePath,
			LineNumber: c.LineNumber,
			LineKey:    lineKey,
			CommitSHA:  commitSHA,
			Body:       body,
		})
		secretFields = append(secretFields, filePath, body)
	}
	if err := checkNoSecrets(ctx, secretFields...); err != nil {
		return nil, err
	}
	return clean, nil
}

func formatDiffCommentsSummary(comments []DiffCommentInput) string {
	lines := make([]string, 0, len(comments))
	for _, c := range comments {
		anchor := fmt.Sprintf("`%s:%d`", c.FilePath, c.LineNumber)
		if len(c.CommitSHA) >= 7 {
			anchor += fmt.Sprintf(" (`%s`)", c.CommitSHA[:7])
		}
		lines = append(lines, fmt.Sprintf("- %s: %s", anchor, c.Body))
	}
	return strings.Join(lines, "\n")
}

var planDraftFence = regexp.MustCompile("(?m)^[ \\t]*```vrn-plan[ \\t]*\\r?\\n([\\s\\S]*?)^[ \\t]*```[ \\t]*\\r?$")

func formatProposalPlanDraft(rows []Criteria) (string, error) {
	if len(rows) < 1 || len(rows) > 24 {
		return "", problem("Нужно от 1 до 24 критериев")
	}
	clean := make([]Criteria, len(rows))
	for i, row := range rows {
		row.Text = strings.TrimSpace(row.Text)
		if row.Text == "" || len([]rune(row.Text)) > 2000 {
			return "", problem("Укажите проверяемый критерий до 2000 символов")
		}
		clean[i] = row
	}
	raw, err := json.MarshalIndent(clean, "", "  ")
	if err != nil {
		return "", err
	}
	return "```vrn-plan\n" + string(raw) + "\n```", nil
}

func appendProposalPlanDraft(body string, rows []Criteria) (string, error) {
	if len(rows) == 0 {
		return body, nil
	}
	if planDraftFence.MatchString(body) {
		return "", problem("Текст письма уже содержит блок vrn-plan")
	}
	block, err := formatProposalPlanDraft(rows)
	if err != nil {
		return "", err
	}
	trimmed := strings.TrimSpace(body)
	if trimmed == "" {
		return block, nil
	}
	return trimmed + "\n\n" + block, nil
}

func extractProposalPlanDraft(body string) ([]Criteria, bool, error) {
	m := planDraftFence.FindStringSubmatch(body)
	if len(m) < 2 {
		return nil, false, nil
	}
	payload := strings.TrimSpace(m[1])
	if payload == "" {
		return nil, true, problem("Блок vrn-plan пуст")
	}
	var rows []Criteria
	if strings.HasPrefix(payload, "{") {
		var wrapped struct {
			Rows []Criteria `json:"rows"`
		}
		if err := json.Unmarshal([]byte(payload), &wrapped); err != nil || len(wrapped.Rows) == 0 {
			return nil, true, problem("Некорректный JSON черновика плана в блоке vrn-plan")
		}
		rows = wrapped.Rows
	} else {
		if err := json.Unmarshal([]byte(payload), &rows); err != nil || len(rows) == 0 {
			return nil, true, problem("Некорректный JSON черновика плана в блоке vrn-plan")
		}
	}
	return rows, true, nil
}

type letterDraftProvenance struct {
	Channel         string `json:"channel"`
	SenderKind      string `json:"sender_kind"`
	Integrity       string `json:"integrity"`
	Confidentiality string `json:"confidentiality"`
}

func isTrustedPlanDraftProvenance(imported, private bool, prov *letterDraftProvenance) bool {
	if imported || private || prov == nil {
		return false
	}
	if strings.TrimSpace(prov.Integrity) != "trusted" || strings.TrimSpace(prov.Confidentiality) == "private" {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(prov.Channel)) {
	case "local", "system":
		return strings.ToLower(strings.TrimSpace(prov.SenderKind)) != "external_ai"
	default:
		return false
	}
}

func (w work) letterDraftSourceByID(letterID int64) (string, bool, error) {
	var raw json.RawMessage
	if err := w.QueryRow(w.Context, stateQuery).Scan(&raw); err != nil {
		return "", false, err
	}
	var snap struct {
		Letters []struct {
			ID         int64                  `json:"id"`
			Body       string                 `json:"body"`
			Private    bool                   `json:"private"`
			Imported   bool                   `json:"imported"`
			Provenance *letterDraftProvenance `json:"provenance"`
		} `json:"letters"`
	}
	if err := json.Unmarshal(raw, &snap); err != nil {
		return "", false, err
	}
	for _, letter := range snap.Letters {
		if letter.ID == letterID {
			return letter.Body, isTrustedPlanDraftProvenance(letter.Imported, letter.Private, letter.Provenance), nil
		}
	}
	return "", false, nil
}

func (w work) applyTakePlanDraft(taskID string, letterID int64, private, trusted bool, c Command, out *actionResult) error {
	if c.Group {
		return nil
	}
	useDraft := c.ApprovePlan == nil || *c.ApprovePlan
	var planRows []Criteria
	if len(c.Rows) > 0 {
		planRows = c.Rows
	} else if useDraft && !private && trusted {
		body, draftTrusted, err := w.letterDraftSourceByID(letterID)
		if err != nil {
			return err
		}
		if draftTrusted {
			rows, found, err := extractProposalPlanDraft(body)
			if err != nil {
				return err
			}
			if found {
				planRows = rows
			}
		}
	}
	if len(planRows) == 0 {
		return nil
	}
	planReqID, err := w.presentPlan(taskID, planRows)
	if err != nil {
		return err
	}
	if out != nil {
		out.Request = planReqID
	}
	if c.ApprovePlan != nil && *c.ApprovePlan {
		if err := w.decide(planReqID, "approve", "Утверждено вместе с созданием задачи"); err != nil {
			return err
		}
		if err := w.afterApprove(planReqID); err != nil {
			return err
		}
	}
	return nil
}
