package transaction

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/merge"
	"vernier/internal/desk/runtime"
	"vernier/internal/gitcheck"
)

const (
	HoldTriggerEnter      = "hold_enter"
	HoldTriggerRelease    = "hold_release"
	HoldOriginHumanDirect = "human_direct"
	HoldActorKindOperator = "operator"
	maxHoldReasonRunes    = 500
)

// ErrRunHeld marks fail-closed rejection when an active run is held by an operator.
var ErrRunHeld = errors.New("run held by operator")

func resolveHoldOperator(ctx context.Context, fallback string) (string, error) {
	p := deskkit.PrincipalFromContext(ctx)
	if p.Role != deskkit.RoleUnknown && !p.IsOperator() {
		return "", deskkit.Forbidden("Управление удержанием (hold) доступно только оператору.", ErrRunHeld)
	}
	if p.IsOperator() && p.IsViewer() {
		return "", deskkit.Forbidden("Роль viewer не допускает управление удержанием (hold).", ErrRunHeld)
	}
	actor := strings.TrimSpace(p.ActorID)
	if actor == "" {
		actor = strings.TrimSpace(fallback)
	}
	if actor == "" {
		actor = "local"
	}
	if strings.EqualFold(actor, "agent") {
		return "", deskkit.Forbidden("Управление удержанием (hold) должно выполняться оператором, а не агентом.", ErrRunHeld)
	}
	return actor, nil
}

func normalizeHoldReason(ctx context.Context, c Command) (string, error) {
	reason := strings.TrimSpace(c.Reason)
	if reason == "" {
		reason = strings.TrimSpace(c.Body)
	}
	if utf8.RuneCountInString(reason) > maxHoldReasonRunes {
		return "", problem("Причина удержания (hold) слишком длинная (максимум 500 символов)")
	}
	if err := CheckNoSecrets(ctx, reason); err != nil {
		return "", err
	}
	return reason, nil
}

func validateHoldTarget(c Command, row dbgen.RunLockForHoldRow) error {
	if part := strings.TrimSpace(c.Part); part != "" && part != row.Part {
		return problem(fmt.Sprintf("Запуск %d относится к части %s, а не %s", row.ID, row.Part, part))
	}
	taskRef := strings.TrimSpace(c.Task)
	if taskRef == "" {
		return nil
	}
	if deskkit.IsUUID(taskRef) {
		if !strings.EqualFold(taskRef, row.TaskID) {
			return problem("Запуск принадлежит другой задаче")
		}
		return nil
	}
	_, numRaw, ok := strings.Cut(strings.ToUpper(taskRef), "-")
	if !ok {
		return problem("Некорректный идентификатор задачи для удержания (hold)")
	}
	num, err := strconv.Atoi(numRaw)
	if err != nil || num <= 0 || num != RunTaskNumber(row.Number) {
		return problem("Запуск принадлежит другой задаче")
	}
	return nil
}

func computeHoldLeaseFingerprint(row dbgen.RunLockForHoldRow, paths []string, holdActive bool) string {
	item := runtime.HookBindingItem{
		RunID:           row.ID,
		TaskID:          row.TaskID,
		TaskKey:         fmt.Sprintf("VRN-%d", RunTaskNumber(row.Number)),
		Part:            row.Part,
		Plan:            int64(row.PlanRev),
		Verdict:         row.Verdict,
		PartState:       row.PartState,
		CriticalStatus:  row.CriticalStatus,
		HoldActive:      holdActive,
		AllowedPaths:    paths,
		Tainted:         row.Tainted,
		TaintEndorsedAt: row.TaintEndorsedAt,
		TaintEndorsedBy: row.TaintEndorsedBy,
	}
	return runtime.ComputeBindingLeaseFingerprint(item)
}

func marshalHoldJSON(v any, empty string) (json.RawMessage, error) {
	if v == nil {
		return json.RawMessage(empty), nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 || string(raw) == "null" {
		return json.RawMessage(empty), nil
	}
	return json.RawMessage(raw), nil
}

func (w Work) resolveRunRepo(repoKey, targetBranch string) (gitcheck.Repository, bool) {
	if w.Services == nil {
		return gitcheck.Repository{}, false
	}
	if w.Services.BranchResolver != nil {
		if r, ok := w.Services.RepoForBranch(repoKey, targetBranch); ok {
			return r, true
		}
	}
	r, ok := w.Services.Repos[repoKey]
	return r, ok
}

func (w Work) validateHoldReleasePaths(row dbgen.RunLockForHoldRow, allowedPaths, changedFiles []string) error {
	if len(changedFiles) == 0 {
		return nil
	}
	if strings.TrimSpace(row.Repo) != "" {
		repo, ok := w.resolveRunRepo(row.Repo, row.TargetBranch)
		if !ok {
			return problem(row.Part + ": репозиторий запуска не подключен на сервере.")
		}
		checks, err := merge.ApprovedChecks(repo)
		if err != nil {
			return err
		}
		if err := merge.CheckHoldoutIntegrity(checks, changedFiles); err != nil {
			return err
		}
	}
	if len(allowedPaths) > 0 {
		if err := checkRemoteRelativeWritePaths(allowedPaths, changedFiles); err != nil {
			return problem(row.Part + ": правки во время hold выходят за пределы allowed_paths: " + err.Error())
		}
	}
	return nil
}

// holdEnter atomically puts an active work_run into hold_active = true, captures a pre-hold
// WorktreeTreeSHA checkpoint in refs/vernier/live/<run_id> and run_live_snapshot, and returns
// the updated structural lease_fingerprint.
func (w Work) holdEnter(c Command, out *Result) (string, error) {
	actorID, err := resolveHoldOperator(w.Context, c.Sender)
	if err != nil {
		return "", err
	}
	if c.Run <= 0 {
		return "", problem("Укажите номер активного запуска для удержания (hold)")
	}
	reason, err := normalizeHoldReason(w.Context, c)
	if err != nil {
		return "", err
	}
	q := dbgen.New(w.Tx)
	row, err := q.RunLockForHold(w.Context, c.Run)
	if err != nil {
		return "", err
	}
	if err := ensureTaskOpenForWork(w.Context, w.Tx, row.TaskID); err != nil {
		return "", err
	}
	if err := validateHoldTarget(c, row); err != nil {
		return "", err
	}
	paths, err := DecodeRunPaths(row.AllowedPaths)
	if err != nil {
		return "", err
	}
	fp := computeHoldLeaseFingerprint(row, paths, true)
	if row.HoldActive {
		if row.HoldActorID != "" && row.HoldActorID != actorID {
			return "", deskkit.Conflict("Запуск уже удерживается другим оператором ("+row.HoldActorID+").", ErrRunHeld)
		}
		held := true
		out.Run = row.ID
		out.Part = row.Part
		out.HoldActive = &held
		out.LeaseFingerprint = fp
		out.CheckpointTreeSHA = row.HoldCheckpointTreeSha
		out.Origin = HoldOriginHumanDirect
		return row.TaskID, nil
	}
	cp, err := gitcheck.CaptureWorktreeCheckpoint(w.Context, row.Root, row.ID, row.BaseSha)
	if err != nil {
		return "", problem(row.Part + ": не удалось зафиксировать чекпоинт WorktreeTreeSHA перед hold: " + err.Error())
	}
	blobsJSON, err := marshalHoldJSON(cp.FileBlobs, `{}`)
	if err != nil {
		return "", err
	}
	if err := q.RunSetHoldEnter(w.Context, dbgen.RunSetHoldEnterParams{
		ID:                    row.ID,
		HoldActorID:           actorID,
		HoldReason:            reason,
		HoldCheckpointTreeSha: cp.TreeSHA,
	}); err != nil {
		return "", err
	}
	snapID, err := q.RunInsertLiveSnapshot(w.Context, dbgen.RunInsertLiveSnapshotParams{
		RunID:         row.ID,
		TaskID:        row.TaskID,
		Part:          row.Part,
		Repo:          row.Repo,
		BaseSha:       row.BaseSha,
		ParentTreeSha: cp.ParentTreeSHA,
		TreeSha:       cp.TreeSHA,
		FileBlobs:     blobsJSON,
		ChangedFiles:  json.RawMessage(`[]`),
		TriggerKind:   HoldTriggerEnter,
		OriginKind:    HoldOriginHumanDirect,
		ActorKind:     HoldActorKindOperator,
		ActorID:       actorID,
		Reason:        reason,
		A0Invalidated: false,
	})
	if err != nil {
		return "", err
	}
	held := true
	out.Run = row.ID
	out.Part = row.Part
	out.HoldActive = &held
	out.LeaseFingerprint = fp
	out.CheckpointTreeSHA = cp.TreeSHA
	out.LiveSnapshot = snapID
	out.Origin = HoldOriginHumanDirect
	return row.TaskID, nil
}

// holdRelease captures the post-hold WorktreeTreeSHA checkpoint, validates ProtectedPaths and
// allowed_paths fail-closed, records human_direct attribution, invalidates prior A0 evidence
// when the tree changed, and lifts hold_active = false.
func (w Work) holdRelease(c Command, out *Result) (string, error) {
	actorID, err := resolveHoldOperator(w.Context, c.Sender)
	if err != nil {
		return "", err
	}
	if c.Run <= 0 {
		return "", problem("Укажите номер активного запуска для снятия удержания (hold)")
	}
	reason, err := normalizeHoldReason(w.Context, c)
	if err != nil {
		return "", err
	}
	q := dbgen.New(w.Tx)
	row, err := q.RunLockForHold(w.Context, c.Run)
	if err != nil {
		return "", err
	}
	if err := ensureTaskOpenForWork(w.Context, w.Tx, row.TaskID); err != nil {
		return "", err
	}
	if err := validateHoldTarget(c, row); err != nil {
		return "", err
	}
	if !row.HoldActive {
		return "", problem("Запуск не находится в режиме удержания (hold)")
	}
	paths, err := DecodeRunPaths(row.AllowedPaths)
	if err != nil {
		return "", err
	}
	parentRef := strings.TrimSpace(row.HoldCheckpointTreeSha)
	if parentRef == "" {
		parentRef = strings.TrimSpace(row.BaseSha)
	}
	cp, err := gitcheck.InspectWorktreeCheckpoint(w.Context, row.Root, row.ID, parentRef)
	if err != nil {
		return "", problem(row.Part + ": не удалось зафиксировать чекпоинт WorktreeTreeSHA при снятии hold: " + err.Error())
	}
	if err := w.validateHoldReleasePaths(row, paths, cp.ChangedFiles); err != nil {
		return "", err
	}
	if _, err := gitcheck.PinLiveTreeRef(w.Context, row.Root, row.ID, cp.TreeSHA); err != nil {
		return "", problem(row.Part + ": не удалось обновить live-ссылку при снятии hold: " + err.Error())
	}
	blobsJSON, err := marshalHoldJSON(cp.FileBlobs, `{}`)
	if err != nil {
		return "", err
	}
	changedJSON, err := marshalHoldJSON(cp.ChangedFiles, `[]`)
	if err != nil {
		return "", err
	}
	a0Invalidated := cp.TreeSHA != row.HoldCheckpointTreeSha || len(cp.ChangedFiles) > 0
	if err := q.RunSetHoldRelease(w.Context, dbgen.RunSetHoldReleaseParams{
		RunID:                   row.ID,
		HoldLastReleasedBy:      actorID,
		HoldLastReleasedTreeSha: cp.TreeSHA,
		HoldLastOrigin:          HoldOriginHumanDirect,
		HoldLastActorKind:       HoldActorKindOperator,
		ChangedFiles:            changedJSON,
		A0Invalidated:           a0Invalidated,
	}); err != nil {
		return "", err
	}
	snapID, err := q.RunInsertLiveSnapshot(w.Context, dbgen.RunInsertLiveSnapshotParams{
		RunID:         row.ID,
		TaskID:        row.TaskID,
		Part:          row.Part,
		Repo:          row.Repo,
		BaseSha:       row.BaseSha,
		ParentTreeSha: cp.ParentTreeSHA,
		TreeSha:       cp.TreeSHA,
		FileBlobs:     blobsJSON,
		ChangedFiles:  changedJSON,
		TriggerKind:   HoldTriggerRelease,
		OriginKind:    HoldOriginHumanDirect,
		ActorKind:     HoldActorKindOperator,
		ActorID:       actorID,
		Reason:        reason,
		A0Invalidated: a0Invalidated,
	})
	if err != nil {
		return "", err
	}
	held := false
	out.Run = row.ID
	out.Part = row.Part
	out.HoldActive = &held
	out.LeaseFingerprint = computeHoldLeaseFingerprint(row, paths, false)
	out.CheckpointTreeSHA = cp.TreeSHA
	out.ChangedFiles = cp.ChangedFiles
	out.A0Invalidated = a0Invalidated
	out.LiveSnapshot = snapID
	out.Origin = HoldOriginHumanDirect
	return row.TaskID, nil
}
