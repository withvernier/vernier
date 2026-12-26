package transaction

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/core/action"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/openspec"
	"vernier/internal/security"
)

type Criteria = action.Criteria
type QuestionImpact = action.QuestionImpact

type DiffCommentInput = action.DiffCommentInput
type Result = ActionResult
type ActionResult struct {
	Rev      int64                           `json:"rev,omitempty"`
	Run      int64                           `json:"run,omitempty"`
	Handoff  int64                           `json:"handoff,omitempty"`
	Check    int64                           `json:"check,omitempty"`
	Task     string                          `json:"task"`
	Letter   int64                           `json:"letter,omitempty"`
	Letters  []int64                         `json:"letters,omitempty"`
	Synced   int                             `json:"synced,omitempty"`
	Request           int64                           `json:"request,omitempty"`
	Delivery          string                          `json:"delivery,omitempty"`
	Part              string                          `json:"part,omitempty"`
	HoldActive        *bool                           `json:"hold_active,omitempty"`
	LeaseFingerprint  string                          `json:"lease_fingerprint,omitempty"`
	CheckpointTreeSHA string                          `json:"checkpoint_tree_sha,omitempty"`
	ChangedFiles      []string                        `json:"changed_files,omitempty"`
	A0Invalidated     bool                            `json:"a0_invalidated,omitempty"`
	LiveSnapshot      int64                           `json:"live_snapshot,omitempty"`
	Origin            string                          `json:"origin,omitempty"`
	Warnings          []openspec.PlanPreflightWarning `json:"warnings,omitempty"`
	Private           bool                            `json:"-"`
}

type Command = action.Command
type problem = deskkit.Problem

const stale = deskkit.Stale

type Work struct {
	context.Context
	pgx.Tx
	Services *Services
}

func (w Work) create(title, parent, proposal, repo string, group bool) (string, error) {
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
		if _, registered := w.Services.Repos[repo]; !registered && strings.EqualFold(repo, "none") {
			repo = ""
		} else if repo == "" && w.Services.Project != "" {
			if _, ok := w.Services.Repos[w.Services.Project]; ok {
				repo = w.Services.Project
			}
		}
	}
	r, ok := w.Services.Repos[repo]
	if repo != "" && !ok {
		return "", problem("Репозиторий не подключен")
	}
	branch := r.Branch
	if repo != "" {
		if activeRepo, activeOK := w.Services.ActiveRepo(); activeOK && activeRepo.Key == repo && activeRepo.Branch != "" {
			branch = activeRepo.Branch
		}
	}
	q := dbgen.New(w.Tx)
	id, err := q.WorkInsertTask(w.Context, dbgen.WorkInsertTaskParams{
		ParentID:   parent,
		Kind:       kind,
		Title:      title,
		OwnerID:    currentActorID(w.Context),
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

func (w Work) presentResult(c Command) (int64, error) {
	if err := w.CheckCritical(c.Task, c.Part); err != nil {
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
		r, ok := w.Services.Repos[repo]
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
	evidence, err := PrepareScenarioEvidence(c, requiredChecks, pinned, repo != "", commitTree)
	if err != nil {
		return 0, err
	}
	if err := w.checkObservedEvidence(c.Run, evidence); err != nil {
		return 0, err
	}
	refInput := c.Body + "\x00" + c.SHA
	if len(evidence) > 0 {
		refInput += "\x00" + EvidenceDigest(evidence)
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
		Reviewer:    defaultReviewAssignee(),
		RequestedBy: currentActorID(w.Context),
	})
	if e == nil {
		e = q.WorkInsertSubmission(w.Context, dbgen.WorkInsertSubmissionParams{
			RequestID: id,
			Body:      c.Body,
		})
	}
	if e == nil && repo != "" {
		r := w.Services.Repos[repo]
		e = w.saveResultRisk(c, id, r)
		if e == nil {
			e = w.saveCommitFactSheet(c, id, r)
		}
		if e == nil {
			e = w.saveReviewGitSnapshot(c, id, repo, r, commitTree)
		}
	}
	if e == nil && len(evidence) > 0 {
		e = w.saveScenarioEvidence(id, evidence)
	}
	return id, e
}

func (w Work) decide(id int64, verdict, comment string) error {
	if verdict == "return" && strings.TrimSpace(comment) == "" {
		return problem("Укажите, что доработать")
	}
	return dbgen.New(w.Tx).WorkInsertDecision(w.Context, dbgen.WorkInsertDecisionParams{
		RequestID: id,
		Verdict:   verdict,
		Reason:    &comment,
		ActorID:   currentActorID(w.Context),
	})
}

func (w Work) verify(task string) error {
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
		r, ok := w.Services.Repos[it.Repo]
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

func CheckNoSecrets(ctx context.Context, fields ...string) error {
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
	secretFields := make([]string, 0, len(raw)*3)
	for _, c := range raw {
		filePath := sanitizeHunkNoteField(c.FilePath)
		body := sanitizeHunkNoteField(c.Body)
		lineKey := sanitizeHunkNoteField(c.LineKey)
		commitSHA := strings.TrimSpace(c.CommitSHA)
		if commitSHA == "" {
			commitSHA = fallbackSHA
		}
		if c.SourceNoteID < 0 {
			return nil, problem("Некорректный source_note_id в комментарии к diff")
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
			FilePath:     filePath,
			LineNumber:   c.LineNumber,
			LineKey:      lineKey,
			CommitSHA:    commitSHA,
			Body:         body,
			SourceNoteID: c.SourceNoteID,
		})
		secretFields = append(secretFields, filePath, lineKey, body)
	}
	if err := auditHunkNoteFields(ctx, "review_diff_comment", secretFields...); err != nil {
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

func parseFenceOpen(line string) (byte, int, string, bool) {
	trimmed := strings.TrimLeft(line, " \t")
	if len(trimmed) < 3 || (trimmed[0] != '`' && trimmed[0] != '~') {
		return 0, 0, "", false
	}
	ch := trimmed[0]
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, "", false
	}
	info := trimmed[n:]
	if ch == '`' && strings.ContainsRune(info, '`') {
		return 0, 0, "", false
	}
	return ch, n, info, true
}

func isFenceClose(line string, fenceChar byte, minLen int, exactLen bool) bool {
	trimmed := strings.TrimLeft(line, " \t")
	n := 0
	for n < len(trimmed) && trimmed[n] == fenceChar {
		n++
	}
	if exactLen {
		if n != minLen {
			return false
		}
	} else if n < minLen {
		return false
	}
	return strings.Trim(trimmed[n:], " \t") == ""
}

// findProposalPlanDraftPayload returns the raw payload of the first top-level
// ```vrn-plan fence, skipping examples nested inside outer fenced code blocks.
func findProposalPlanDraftPayload(body string) (string, bool) {
	var outerChar byte
	var outerLen int
	inPlan := false
	var payloadLines []string

	for _, rawLine := range strings.Split(body, "\n") {
		line := strings.TrimSuffix(rawLine, "\r")
		if inPlan {
			if isFenceClose(line, '`', 3, true) {
				return strings.Join(payloadLines, "\n"), true
			}
			payloadLines = append(payloadLines, rawLine)
			continue
		}
		if outerLen > 0 {
			if isFenceClose(line, outerChar, outerLen, false) {
				outerChar = 0
				outerLen = 0
			}
			continue
		}
		ch, n, info, ok := parseFenceOpen(line)
		if !ok {
			continue
		}
		if ch == '`' && n == 3 && strings.TrimRight(info, " \t") == "vrn-plan" {
			inPlan = true
			payloadLines = payloadLines[:0]
			continue
		}
		outerChar = ch
		outerLen = n
	}
	return "", false
}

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

func AppendProposalPlanDraft(body string, rows []Criteria) (string, error) {
	if len(rows) == 0 {
		return body, nil
	}
	if _, found := findProposalPlanDraftPayload(body); found {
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

func ExtractProposalPlanDraft(body string) ([]Criteria, bool, error) {
	rawPayload, found := findProposalPlanDraftPayload(body)
	if !found {
		return nil, false, nil
	}
	payload := strings.TrimSpace(rawPayload)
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

type LetterDraftProvenance struct {
	Channel         string `json:"channel"`
	SenderKind      string `json:"sender_kind"`
	Integrity       string `json:"integrity"`
	Confidentiality string `json:"confidentiality"`
}

func IsTrustedPlanDraftProvenance(imported, private bool, prov *LetterDraftProvenance) bool {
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

func (w Work) letterDraftSourceByID(letterID int64) (string, bool, error) {
	row, err := dbgen.New(w.Tx).GetLetterDraftByID(w.Context, letterID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	var prov *LetterDraftProvenance
	if row.HasProvenance {
		prov = &LetterDraftProvenance{
			Channel:         row.Channel,
			SenderKind:      row.SenderKind,
			Integrity:       row.Integrity,
			Confidentiality: row.Confidentiality,
		}
	}
	return row.Body, IsTrustedPlanDraftProvenance(row.Imported, row.Private, prov), nil
}

func (w Work) applyTakePlanDraft(taskID string, letterID int64, private, trusted bool, c Command, out *Result) error {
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
			rows, found, err := ExtractProposalPlanDraft(body)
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
		if err := w.AfterApprove(planReqID); err != nil {
			return err
		}
	}
	return nil
}
