package coordination

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/merge"
	"vernier/internal/desk/transaction"
	"vernier/internal/gitcheck"
)

type CoordinatorAutonomyOverrideRequest struct {
	ID     int64  `json:"id,omitempty"`
	CardID int64  `json:"card_id,omitempty"`
	Answer string `json:"answer,omitempty"`
	Reason string `json:"reason,omitempty"`
}

type coordinatorAutonomyOverrideInput struct {
	Body CoordinatorAutonomyOverrideRequest
}

func registerCoordinatorAutonomyOverrideRoute(api huma.API, eng *Autonomy, errs []int) {
	huma.Register(api, huma.Operation{
		OperationID:      "post-coordinator-autonomy-override",
		Method:           http.MethodPost,
		Path:             "/api/coordinator/autonomy/override",
		Summary:          "Override a delegated A1/A2/A4 decision and update calibration metrics (operator-only)",
		MaxBodyBytes:     deskkit.MaxAPIBodyBytes,
		SkipValidateBody: true,
		Errors:           errs,
	}, func(ctx context.Context, in *coordinatorAutonomyOverrideInput) (*coordinatorAutonomyEntryOutput, error) {
		res, err := eng.overrideDecision(ctx, in.Body)
		return &coordinatorAutonomyEntryOutput{Body: res}, mapAutonomyErr(err)
	})
}

func (e *Autonomy) overrideDecision(ctx context.Context, req CoordinatorAutonomyOverrideRequest) (AutonomyAuditEntry, error) {
	if req.ID <= 0 && req.CardID <= 0 {
		return AutonomyAuditEntry{}, deskkit.Problem("Укажите id записи автономии или card_id")
	}
	q := dbgen.New(e.app.DB)
	entry, err := loadAuditEntryForOverride(ctx, q, req.ID, req.CardID)
	if err != nil {
		return AutonomyAuditEntry{}, err
	}
	if entry.Stage == "config" || entry.OverriddenAt != nil || entry.Status == "overridden" {
		return AutonomyAuditEntry{}, errAutonomyConflict
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = "Переопределено оператором"
	}
	if err := transaction.CheckNoSecrets(ctx, reason, req.Answer); err != nil {
		return AutonomyAuditEntry{}, err
	}

	var overriddenTaskID string
	var overriddenLetterID int64
	if strings.EqualFold(entry.Stage, "A1") && strings.TrimSpace(req.Answer) != "" {
		letterID := resolveAuditLetterID(ctx, q, entry)
		if letterID <= 0 {
			return AutonomyAuditEntry{}, deskkit.Problem("Не удалось определить letter_id вопроса для переопределения ответа A1")
		}
		taskID, aErr := e.applyOperatorQuestionOverride(ctx, letterID, strings.TrimSpace(req.Answer))
		if aErr != nil {
			return AutonomyAuditEntry{}, aErr
		}
		overriddenTaskID, overriddenLetterID = taskID, letterID
	}

	actorID := autonomyActorForPrincipal(ctx)
	updated, err := q.AutonomyMarkOverridden(ctx, dbgen.AutonomyMarkOverriddenParams{
		ID:             entry.ID,
		OverrideReason: reason,
		OverrideActor:  actorID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return AutonomyAuditEntry{}, errAutonomyConflict
	}
	if err != nil {
		return AutonomyAuditEntry{}, err
	}

	cardID := entry.CardID
	if cardID <= 0 {
		cardID = req.CardID
	}
	if cardID > 0 {
		if card, cErr := q.CoordinatorCardMarkOverridden(ctx, dbgen.CoordinatorCardMarkOverriddenParams{
			ID:           cardID,
			DecidedBy:    actorID,
			DecisionNote: reason,
		}); cErr == nil {
			rev, _ := q.GetDeskRev(ctx)
			e.app.PublishEvent(StreamEvent{
				Rev:     rev,
				Kind:    "coordinator_card",
				Task:    card.TaskKey,
				Request: card.ID,
				Private: card.Confidentiality == coordinator.IntakeConfidentialityPrivate,
			})
		}
	}
	if overriddenLetterID > 0 {
		rev, _ := q.GetDeskRev(ctx)
		e.app.PublishEvent(StreamEvent{Rev: rev, Kind: "answer", Task: overriddenTaskID, Letter: overriddenLetterID})
	}
	taskRef := overriddenTaskID
	if taskRef == "" && updated.TaskID != nil {
		taskRef = *updated.TaskID
	}
	e.publishEvent(ctx, q, taskRef, updated.ID)
	return updated, nil
}

func loadAuditEntryForOverride(ctx context.Context, q *dbgen.Queries, id, cardID int64) (AutonomyAuditEntry, error) {
	var (
		row AutonomyAuditEntry
		err error
	)
	if id > 0 {
		row, err = q.AutonomyGetAuditByID(ctx, id)
	} else {
		row, err = q.AutonomyGetAuditByCardID(ctx, cardID)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return AutonomyAuditEntry{}, errAutonomyNotFound
	}
	return row, err
}

func resolveAuditLetterID(ctx context.Context, q *dbgen.Queries, entry AutonomyAuditEntry) int64 {
	var snap struct {
		LetterID int64 `json:"letter_id"`
	}
	if len(entry.GateSnapshot) > 0 && json.Unmarshal(entry.GateSnapshot, &snap) == nil && snap.LetterID > 0 {
		return snap.LetterID
	}
	if entry.CardID > 0 {
		if card, err := q.CoordinatorCardGetByID(ctx, entry.CardID); err == nil {
			var p coordinator.GateDecisionPayload
			if json.Unmarshal(card.ProposedAction, &p) == nil && p.LetterID > 0 {
				return p.LetterID
			}
		}
	}
	return 0
}

func (e *Autonomy) applyOperatorQuestionOverride(ctx context.Context, letterID int64, answer string) (string, error) {
	tx, err := e.app.DB.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := dbgen.New(tx)
	qCtx, err := q.AutonomyGetQuestionContext(ctx, letterID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", errAutonomyNotFound
	}
	if err != nil {
		return "", err
	}
	if !slices.Contains(qCtx.Options, answer) {
		return "", deskkit.Problem("Вариант ответа должен точно совпадать с одним из вариантов вопроса")
	}
	taskID, err := q.QuestionOverrideAnswer(ctx, dbgen.QuestionOverrideAnswerParams{
		Answer:     answer,
		AnsweredBy: autonomyActorForPrincipal(ctx),
		LetterID:   letterID,
	})
	if err != nil {
		return "", err
	}
	if _, err := q.BumpDeskRev(ctx); err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return taskID, nil
}

func autonomyActorForPrincipal(ctx context.Context) string {
	p := deskkit.PrincipalFromContext(ctx)
	if strings.TrimSpace(p.ActorID) != "" {
		return p.CommandActor()
	}
	return "operator"
}

func revertGitAuthorEnv(ctx context.Context) []string {
	env := merge.ScratchGitEnv("", "", "")
	p := deskkit.PrincipalFromContext(ctx)
	name := sanitizeRevertGitIdentity(p.GitName)
	email := sanitizeRevertGitIdentity(p.GitEmail)
	if name == "" {
		name = sanitizeRevertGitIdentity(p.DisplayName)
	}
	if name != "" && email != "" {
		env = append(env,
			"GIT_AUTHOR_NAME="+name,
			"GIT_AUTHOR_EMAIL="+email,
			"GIT_COMMITTER_NAME=Vernier Desk",
			"GIT_COMMITTER_EMAIL=vrn-desk@local",
		)
	}
	return env
}

func sanitizeRevertGitIdentity(raw string) string {
	clean := strings.NewReplacer("\r", " ", "\n", " ", "\x00", "", "<", "", ">", "").Replace(raw)
	return strings.TrimSpace(clean)
}

type revertGitRunner func(context.Context, ...string) ([]byte, error)

const revertCleanupTimeout = 5 * time.Second

func RevertAutoMergeGit(ctx context.Context, repo gitcheck.Repository, head, preMergeSHA, mergedSHA string) (string, error) {
	checkout, err := repo.CheckoutTarget(ctx)
	if err != nil {
		return "", err
	}
	gitEnv := revertGitAuthorEnv(ctx)
	runGitCtx := func(cmdCtx context.Context, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(cmdCtx, "git", append([]string{"-C", repo.Path}, args...)...)
		cmd.Env = gitEnv
		out, runErr := cmd.CombinedOutput()
		if runErr != nil && cmdCtx.Err() != nil && !errors.Is(runErr, cmdCtx.Err()) {
			return out, fmt.Errorf("%w: %w", cmdCtx.Err(), runErr)
		}
		return out, runErr
	}
	runGit := func(args ...string) ([]byte, error) {
		return runGitCtx(ctx, args...)
	}
	if checkout {
		if err := checkUntrackedRevertCollisions(runGit, head, preMergeSHA, mergedSHA); err != nil {
			return "", err
		}
	}
	if head == mergedSHA {
		args := []string{"update-ref", "refs/heads/" + repo.Branch, preMergeSHA, mergedSHA}
		if checkout {
			args = []string{"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "reset", "--hard", preMergeSHA}
		}
		if out, err := runGit(args...); err != nil {
			return "", fmt.Errorf("не удалось откатить ветку: %s", strings.TrimSpace(string(out)))
		}
		return preMergeSHA, nil
	}
	if !checkout {
		return "", errors.New("целевая ветка не активна для revert")
	}
	if out, err := runGit("merge-base", "--is-ancestor", mergedSHA, head); err != nil {
		return "", fmt.Errorf("откат отменён: %s не является предком текущей вершины %s (%s)", shortSHA(mergedSHA), shortSHA(head), strings.TrimSpace(string(out)))
	}
	if err := revertAutoMergeRange(ctx, runGitCtx, preMergeSHA, mergedSHA); err != nil {
		return "", err
	}
	revertSHA, err := repo.Head(ctx, repo.Branch)
	if err != nil {
		return "", err
	}
	if revertSHA == "" || revertSHA == head {
		return "", errors.New("откат не создал новый revert-коммит")
	}
	return revertSHA, nil
}

func checkUntrackedRevertCollisions(
	runGit func(...string) ([]byte, error),
	head, preMergeSHA, mergedSHA string,
) error {
	statusOut, err := runGit(
		"-c", "core.fsmonitor=false",
		"status", "--porcelain=v1", "-z", "--untracked-files=all", "--ignored=matching",
	)
	if err != nil {
		return fmt.Errorf("откат отменён: не удалось проверить untracked/ignored-файлы: %s", strings.TrimSpace(string(statusOut)))
	}
	untracked := parsePorcelainUntracked(statusOut)
	if len(untracked) == 0 {
		return nil
	}
	affected, err := collectRevertAffectedPaths(runGit, head, preMergeSHA, mergedSHA)
	if err != nil {
		return err
	}
	for _, uPath := range untracked {
		for _, aPath := range affected {
			if pathsConflictBySegment(uPath, aPath) {
				return fmt.Errorf("откат отменён: локальный неотслеживаемый или игнорируемый файл конфликтует с восстанавливаемым путём %q (локальный файл %q)", aPath, uPath)
			}
		}
	}
	return nil
}

func collectRevertAffectedPaths(
	runGit func(...string) ([]byte, error),
	head, preMergeSHA, mergedSHA string,
) ([]string, error) {
	seen := make(map[string]struct{})
	addDiff := func(from, to string) error {
		out, err := runGit("diff", "--name-only", "-z", from, to)
		if err != nil {
			return fmt.Errorf("откат отменён: не удалось вычислить затрагиваемые пути %s..%s: %s", shortSHA(from), shortSHA(to), strings.TrimSpace(string(out)))
		}
		for _, p := range parseNulPaths(out) {
			seen[p] = struct{}{}
		}
		return nil
	}
	if err := addDiff(preMergeSHA, mergedSHA); err != nil {
		return nil, err
	}
	if head == mergedSHA {
		if err := addDiff("HEAD", preMergeSHA); err != nil {
			return nil, err
		}
	}
	out := make([]string, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	slices.Sort(out)
	return out, nil
}

func revertAutoMergeRange(ctx context.Context, runGitCtx revertGitRunner, preMergeSHA, mergedSHA string) error {
	runGit := func(args ...string) ([]byte, error) { return runGitCtx(ctx, args...) }
	if out, err := runGit("merge-base", "--is-ancestor", preMergeSHA, mergedSHA); err != nil {
		return fmt.Errorf("откат отменён: %s не является предком %s (%s)", shortSHA(preMergeSHA), shortSHA(mergedSHA), strings.TrimSpace(string(out)))
	}
	revOut, err := runGit("rev-list", "--first-parent", preMergeSHA+".."+mergedSHA)
	if err != nil {
		return fmt.Errorf("откат отменён: не удалось получить список коммитов %s..%s: %s", shortSHA(preMergeSHA), shortSHA(mergedSHA), strings.TrimSpace(string(revOut)))
	}
	commits := strings.Fields(string(revOut))
	if len(commits) == 0 {
		return errors.New("откат отменён: диапазон коммитов для отката пуст")
	}
	baseArgs := []string{
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
		"-c", "commit.gpgSign=false",
		"-c", "user.name=Vernier Desk",
		"-c", "user.email=vrn-desk@local",
	}
	if len(commits) == 1 {
		return revertSingleCommit(ctx, runGitCtx, baseArgs, preMergeSHA, mergedSHA)
	}
	mergesOut, err := runGit("rev-list", "--merges", preMergeSHA+".."+mergedSHA)
	if err != nil {
		return fmt.Errorf("откат отменён: не удалось проверить merge-коммиты в диапазоне: %s", strings.TrimSpace(string(mergesOut)))
	}
	if len(strings.Fields(string(mergesOut))) > 0 {
		return errors.New("откат отменён: нелинейная цепочка коммитов с merge-коммитами требует ручного отката")
	}
	rangeSpec := preMergeSHA + ".." + mergedSHA
	if out, err := runGit(append(slices.Clone(baseArgs), "revert", "--no-commit", rangeSpec)...); err != nil {
		cleanupErr := cleanupFailedRevert(ctx, runGitCtx)
		return formatRevertFailure(fmt.Sprintf("git revert диапазона %s..%s не выполнен", shortSHA(preMergeSHA), shortSHA(mergedSHA)), out, err, cleanupErr)
	}
	msg := fmt.Sprintf("Revert auto-merge %s..%s", shortSHA(preMergeSHA), shortSHA(mergedSHA))
	if out, err := runGit(append(slices.Clone(baseArgs), "commit", "--no-edit", "-m", msg)...); err != nil {
		cleanupErr := cleanupFailedRevert(ctx, runGitCtx)
		return formatRevertFailure(fmt.Sprintf("не удалось зафиксировать откат %s..%s", shortSHA(preMergeSHA), shortSHA(mergedSHA)), out, err, cleanupErr)
	}
	return nil
}

func revertSingleCommit(ctx context.Context, runGitCtx revertGitRunner, baseArgs []string, preMergeSHA, mergedSHA string) error {
	runGit := func(args ...string) ([]byte, error) { return runGitCtx(ctx, args...) }
	pOut, err := runGit("rev-list", "--parents", "-n", "1", mergedSHA)
	if err != nil {
		return errors.New("не удалось прочитать родителей коммита для revert")
	}
	parents := strings.Fields(string(pOut))
	args := append(slices.Clone(baseArgs), "revert", "--no-edit")
	if len(parents) > 2 {
		if parents[1] != preMergeSHA {
			return fmt.Errorf("откат отменён: первый родитель merge-коммита %s не совпадает с %s", shortSHA(mergedSHA), shortSHA(preMergeSHA))
		}
		args = append(args, "-m", "1")
	}
	if out, err := runGit(append(args, mergedSHA)...); err != nil {
		cleanupErr := cleanupFailedRevert(ctx, runGitCtx)
		return formatRevertFailure("git revert не выполнен", out, err, cleanupErr)
	}
	return nil
}

// cleanupFailedRevert aborts an in-progress revert under a bounded context detached from caller cancellation.
func cleanupFailedRevert(ctx context.Context, runGitCtx revertGitRunner) error {
	abortCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), revertCleanupTimeout)
	defer cancel()
	safeGit := func(args ...string) ([]byte, error) {
		return runGitCtx(abortCtx, append([]string{"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false"}, args...)...)
	}
	abortOut, abortErr := safeGit("revert", "--abort")
	gitDirOut, gitDirErr := safeGit("rev-parse", "--absolute-git-dir")
	gitDir := strings.TrimSpace(string(gitDirOut))
	if abortErr != nil && (gitDirErr != nil || hasPendingRevertState(gitDir)) {
		return formatRevertFailure("не удалось очистить незавершённый git revert, требуется ручное восстановление", abortOut, abortErr, nil)
	}
	statusOut, statusErr := safeGit("status", "--porcelain=v1", "--untracked-files=no")
	if statusErr != nil {
		return formatRevertFailure("не удалось проверить состояние Git после отката, требуется ручное восстановление", statusOut, statusErr, nil)
	}
	if strings.TrimSpace(string(statusOut)) != "" {
		if resetOut, resetErr := safeGit("reset", "--merge", "HEAD"); resetErr != nil {
			resetFail := formatRevertFailure("не удалось сбросить индекс после отката (reset --merge), требуется ручное восстановление", resetOut, resetErr, nil)
			if abortErr != nil {
				return fmt.Errorf("%w; abort: %w", resetFail, abortErr)
			}
			return resetFail
		}
		verifyOut, verifyErr := safeGit("status", "--porcelain=v1", "--untracked-files=no")
		if verifyErr != nil {
			return formatRevertFailure("не удалось повторно проверить состояние Git после очистки, требуется ручное восстановление", verifyOut, verifyErr, nil)
		}
		if strings.TrimSpace(string(verifyOut)) != "" {
			return fmt.Errorf("после очистки отката в Git остались незафиксированные изменения, требуется ручное восстановление: %s", strings.TrimSpace(string(verifyOut)))
		}
	}
	if gitDirErr != nil || hasPendingRevertState(gitDir) {
		return errors.New("после очистки отката остались служебные файлы revert, требуется ручное восстановление")
	}
	return nil
}

func hasPendingRevertState(gitDir string) bool {
	if gitDir == "" {
		return true
	}
	for _, name := range []string{"REVERT_HEAD", "sequencer", "index.lock"} {
		if _, err := os.Lstat(filepath.Join(gitDir, name)); !os.IsNotExist(err) {
			return true
		}
	}
	return false
}

func formatRevertFailure(prefix string, out []byte, err, cleanupErr error) error {
	detail := strings.TrimSpace(string(out))
	var baseErr error
	if detail != "" {
		baseErr = fmt.Errorf("%s: %s (%w)", prefix, detail, err)
	} else {
		baseErr = fmt.Errorf("%s: %w", prefix, err)
	}
	if cleanupErr != nil {
		return fmt.Errorf("%w; %w", baseErr, cleanupErr)
	}
	return baseErr
}

func parsePorcelainUntracked(raw []byte) []string {
	parts := bytes.Split(raw, []byte{0})
	var untracked []string
	for i := 0; i < len(parts); i++ {
		entry := string(parts[i])
		if len(entry) < 4 {
			continue
		}
		if strings.HasPrefix(entry, "?? ") || strings.HasPrefix(entry, "!! ") {
			if p := cleanGitRelPath(entry[3:]); p != "" {
				untracked = append(untracked, p)
			}
			continue
		}
		x, y := entry[0], entry[1]
		if x == 'R' || x == 'C' || y == 'R' || y == 'C' {
			i++
		}
	}
	return untracked
}

func parseNulPaths(raw []byte) []string {
	parts := bytes.Split(raw, []byte{0})
	out := make([]string, 0, len(parts))
	for _, b := range parts {
		if p := cleanGitRelPath(string(b)); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func cleanGitRelPath(raw string) string {
	p := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	p = strings.TrimPrefix(p, "./")
	p = strings.TrimSuffix(p, "/")
	if p == "" || p == "." {
		return ""
	}
	return path.Clean(p)
}

func pathsConflictBySegment(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

func shortSHA(sha string) string {
	s := strings.TrimSpace(sha)
	if len(s) > 8 {
		return s[:8]
	}
	return s
}

func canonicalPlanCommits(plan gitcheck.Integration, fallbackSHA string) []string {
	var out []string
	for _, c := range plan.Commits {
		if s := strings.TrimSpace(c); s != "" {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		if s := strings.TrimSpace(plan.SHA); s != "" {
			out = append(out, s)
		} else if s := strings.TrimSpace(fallbackSHA); s != "" {
			out = append(out, s)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func resolvePlannedVetoScope(tracked pendingAutoMergeVeto, hasTracked bool, row AutonomyAuditEntry) (commits []string, headSHA, targetHead string) {
	if hasTracked {
		return tracked.Commits, tracked.PlanSHA, tracked.TargetHead
	}
	var snap AutonomyGateSnapshot
	if len(row.GateSnapshot) > 0 && json.Unmarshal(row.GateSnapshot, &snap) == nil {
		commits = slices.Clone(snap.PlannedCommits)
		slices.Sort(commits)
		commits = slices.Compact(commits)
		return commits, strings.TrimSpace(snap.PlannedHeadSHA), strings.TrimSpace(snap.PlannedTargetHead)
	}
	return nil, strings.TrimSpace(row.CommitSha), strings.TrimSpace(row.PreMergeSha)
}

func vetoPlanDrifted(plannedCommits []string, plannedSHA, plannedTargetHead string, currentCommits []string, plan gitcheck.Integration) bool {
	if len(plannedCommits) > 0 && !slices.Equal(plannedCommits, currentCommits) {
		return true
	}
	if plannedSHA != "" && strings.TrimSpace(plan.SHA) != "" && strings.TrimSpace(plan.SHA) != plannedSHA {
		return true
	}
	if plannedTargetHead != "" && strings.TrimSpace(plan.TargetHead) != "" && strings.TrimSpace(plan.TargetHead) != plannedTargetHead {
		return true
	}
	return false
}

func loadAutonomySettings(ctx context.Context, q *dbgen.Queries) (AutonomySettings, bool) {
	cfg, _, ok := transaction.LoadAutonomySettingsWithChief(ctx, q)
	return cfg, ok
}

func patchCoordinatorOpenAPI(api huma.API) {
	if oa := api.OpenAPI(); oa != nil && oa.Components != nil && oa.Components.Schemas != nil {
		if s := oa.Components.Schemas.Map()["CoordinatorActionCardView"]; s != nil {
			s.Required = slices.DeleteFunc(s.Required, func(f string) bool { return f == "executable" })
		}
	}
}
