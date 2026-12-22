package transaction

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

const (
	maxCheckCommandBytes           = 1024
	maxCheckFactsBytes             = 8192
	localCheckOutcomePreflightTTL  = 5 * time.Second
	remoteCheckOutcomePreflightTTL = 30 * time.Second
	checkOutcomeTxTimeout          = 5 * time.Second
)

var (
	checkSourcePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)
	GitSHAPattern      = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
)

type CheckOutcomeItem struct {
	CheckKey      string          `json:"check_key" required:"false"`
	Passed        bool            `json:"passed" required:"false"`
	ExitCode      int             `json:"exit_code" required:"false"`
	DurationMS    int64           `json:"duration_ms" required:"false"`
	EvidenceRef   string          `json:"evidence_ref" required:"false"`
	OutputExcerpt string          `json:"output_excerpt,omitempty"`
	Command       string          `json:"command,omitempty"`
	Facts         json.RawMessage `json:"facts,omitempty"`
	FactsJSON     json.RawMessage `json:"facts_json,omitempty"`
}

type CheckOutcomeRequest struct {
	Rev          int64              `json:"rev" required:"false"`
	Run          int64              `json:"run" required:"false"`
	Plan         int                `json:"plan" required:"false"`
	Task         string             `json:"task" required:"false"`
	Part         string             `json:"part" required:"false"`
	Repo         string             `json:"repo" required:"false"`
	Root         string             `json:"root" required:"false"`
	Branch       string             `json:"branch" required:"false"`
	SHA          string             `json:"sha" required:"false"`
	TreeSHA      string             `json:"tree_sha,omitempty"`
	Holder       string             `json:"holder,omitempty"`
	Source       string             `json:"source,omitempty"`
	Checks       []CheckOutcomeItem `json:"checks" required:"false"`
	RemoteClient bool               `json:"remote_client,omitempty" required:"false"`
	RemoteRef    string             `json:"remote_ref,omitempty" required:"false"`
}

type CheckOutcomeResponse struct {
	Recorded      int     `json:"recorded"`
	Passed        bool    `json:"passed"`
	Rev           int64   `json:"rev"`
	Run           int64   `json:"run"`
	Part          string  `json:"part"`
	IDs           []int64 `json:"ids"`
	ReviewRequest int64   `json:"review_request,omitempty"`
}

func sanitizeCheckText(s string, maxBytes int) string {
	s = strings.ReplaceAll(s, "\x00", "")
	s = strings.ToValidUTF8(s, "")
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func validCheckToken(s string, maxRunes int) bool {
	if s == "" || utf8.RuneCountInString(s) > maxRunes || strings.TrimSpace(s) != s {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func validateCheckOutcomeRequest(in *CheckOutcomeRequest, project string) (string, error) {
	if in.Rev < 1 || in.Run < 1 || in.Plan < 1 ||
		strings.TrimSpace(in.Task) == "" || strings.TrimSpace(in.Part) == "" ||
		in.Repo != project || strings.TrimSpace(in.Root) == "" ||
		strings.TrimSpace(in.Branch) == "" || !GitSHAPattern.MatchString(in.SHA) ||
		len(in.Checks) == 0 || len(in.Checks) > 64 {
		return "", problem("Проверьте проект, запуск, версию плана, SHA и список результатов проверок.")
	}
	in.TreeSHA = strings.TrimSpace(in.TreeSHA)
	if in.TreeSHA != "" && !GitSHAPattern.MatchString(in.TreeSHA) {
		return "", problem("Некорректный tree_sha дерева файлов.")
	}
	source := strings.TrimSpace(in.Source)
	if source == "" {
		source = "stop_gate"
	}
	if !checkSourcePattern.MatchString(source) {
		return "", problem("Некорректный источник проверки.")
	}
	seen := make(map[string]bool, len(in.Checks))
	for i := range in.Checks {
		item := &in.Checks[i]
		item.CheckKey = strings.TrimSpace(item.CheckKey)
		item.EvidenceRef = strings.TrimSpace(item.EvidenceRef)
		if !validCheckToken(item.CheckKey, 128) {
			return "", problem(fmt.Sprintf("Некорректный ключ проверки %q.", item.CheckKey))
		}
		if seen[item.CheckKey] {
			return "", problem(fmt.Sprintf("Повторный ключ проверки %q.", item.CheckKey))
		}
		seen[item.CheckKey] = true
		if !validCheckToken(item.EvidenceRef, 256) {
			return "", problem(fmt.Sprintf("Укажите корректный evidence_ref для проверки %q.", item.CheckKey))
		}
		if item.DurationMS < 0 || item.DurationMS > math.MaxInt32 {
			return "", problem(fmt.Sprintf("Некорректная длительность проверки %q.", item.CheckKey))
		}
		if item.Passed && item.ExitCode != 0 {
			return "", problem(fmt.Sprintf("Проверка %q помечена passed с ненулевым кодом возврата %d.", item.CheckKey, item.ExitCode))
		}
		item.OutputExcerpt = sanitizeCheckText(item.OutputExcerpt, 4096)
		item.Command = sanitizeCheckText(strings.TrimSpace(item.Command), maxCheckCommandBytes)
		factsRaw, err := normalizeCheckFactsJSON(item.Facts, item.FactsJSON, item.CheckKey)
		if err != nil {
			return "", err
		}
		item.FactsJSON = factsRaw
	}
	return source, nil
}

func validateCheckFactsObject(raw json.RawMessage, checkKey string) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	if len(trimmed) > maxCheckFactsBytes {
		return nil, problem(fmt.Sprintf("Слишком большой facts_json для проверки %q (максимум %d байт).", checkKey, maxCheckFactsBytes))
	}
	if !utf8.Valid(trimmed) || bytes.IndexByte(trimmed, 0) >= 0 {
		return nil, problem(fmt.Sprintf("Некорректная кодировка facts_json для проверки %q.", checkKey))
	}
	var obj map[string]json.RawMessage
	if trimmed[0] != '{' || json.Unmarshal(trimmed, &obj) != nil || obj == nil {
		return nil, problem(fmt.Sprintf("Поле facts_json для проверки %q должно быть валидным JSON-объектом.", checkKey))
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, trimmed); err != nil {
		return nil, problem(fmt.Sprintf("Некорректный JSON в facts_json для проверки %q.", checkKey))
	}
	return json.RawMessage(compact.Bytes()), nil
}

func normalizeCheckFactsJSON(facts, factsJSON json.RawMessage, checkKey string) (json.RawMessage, error) {
	primary, err := validateCheckFactsObject(facts, checkKey)
	if err != nil {
		return nil, err
	}
	fallback, err := validateCheckFactsObject(factsJSON, checkKey)
	if err != nil {
		return nil, err
	}
	if len(primary) > 0 {
		return primary, nil
	}
	return fallback, nil
}

func (a *Services) validateOutcomeBinding(b runScope, c Command, plan int) error {
	if holder := strings.TrimSpace(c.Holder); holder != "" && holder != b.holder {
		return problem(c.Part + ": запуск принадлежит другому исполнителю. Проверьте next.")
	}
	if b.repo == "" || a.Project != b.repo || b.root != c.Root || b.branch != c.Branch {
		return problem(c.Part + ": проверьте проект, рабочий каталог и ветку запуска через next.")
	}
	if b.plan != plan {
		return stale
	}
	return nil
}

func decodeOutcomeScope(planRev int32, repo, targetBranch string, updatedRev int64, root, branch, baseSha, holder string, rawPaths []byte) (runScope, error) {
	paths, err := DecodeRunPaths(rawPaths)
	if err != nil {
		return runScope{}, err
	}
	return runScope{
		plan:         int(planRev),
		updatedRev:   updatedRev,
		repo:         repo,
		targetBranch: targetBranch,
		root:         root,
		branch:       branch,
		base:         baseSha,
		holder:       holder,
		paths:        paths,
	}, nil
}

func (a *Services) preflightCheckOutcome(ctx context.Context, in CheckOutcomeRequest, cmd Command) (runScope, error) {
	row, err := dbgen.New(a.DB).HookGetActiveRunForOutcome(ctx, dbgen.HookGetActiveRunForOutcomeParams{
		ID:     in.Run,
		TaskID: in.Task,
		Part:   in.Part,
	})
	if err != nil {
		return runScope{}, err
	}
	scope, err := decodeOutcomeScope(row.PlanRev, row.Repo, row.TargetBranch, row.UpdatedRev, row.Root, row.Branch, row.BaseSha, row.Holder, row.Paths)
	if err != nil {
		return runScope{}, err
	}
	if scope.updatedRev > in.Rev {
		return runScope{}, stale
	}
	if err := a.validateOutcomeBinding(scope, cmd, in.Plan); err != nil {
		return runScope{}, err
	}
	if in.RemoteClient || strings.TrimSpace(in.RemoteRef) != "" {
		if err := a.verifyRemoteOutcomeGit(ctx, scope, in); err != nil {
			return runScope{}, err
		}
		return scope, nil
	}
	if err := a.verifyRunWorktreeHead(ctx, scope, in.Part, in.SHA); err != nil {
		return runScope{}, err
	}
	return scope, nil
}

func (a *Services) verifyRemoteOutcomeGit(ctx context.Context, scope runScope, in CheckOutcomeRequest) error {
	r, ok := a.RepoForBranch(scope.repo, scope.targetBranch)
	if !ok {
		return problem(in.Part + ": репозиторий не подключен на сервере.")
	}
	if remoteRef := strings.TrimSpace(in.RemoteRef); remoteRef != "" {
		if _, err := verifyRemoteRunSubmitCommit(ctx, r, scope, in.Run, in.Part, in.SHA, remoteRef); err != nil {
			return err
		}
	} else if err := r.CheckCommit(ctx, in.SHA); err != nil {
		// Remote Stop-gate may run before submit pushes refs/vernier/runs/<id>.
		// Active work_run ownership is verified above; final commit and tree_sha checks run on submit.
		return nil
	} else if !r.Contains(ctx, scope.base, in.SHA) {
		return problem(in.Part + ": HEAD изменился или не содержит исходный коммит запуска. Сверьте ветку и SHA.")
	}
	if in.TreeSHA != "" {
		commitTree, err := r.CommitTreeSHA(ctx, in.SHA)
		if err != nil {
			return problem(in.Part + ": не удалось подтвердить tree_sha коммита на сервере.")
		}
		if commitTree != in.TreeSHA {
			return problem(in.Part + ": tree_sha не совпадает с деревом коммита на сервере.")
		}
	}
	return nil
}

type checkOutcomeTxResult struct {
	newRev    int64
	openReqID int64
	ids       []int64
	allPassed bool
}

func (a *Services) applyCheckOutcomeTx(ctx context.Context, in CheckOutcomeRequest, cmd Command, source string, preflightScope runScope) (checkOutcomeTxResult, error) {
	var res checkOutcomeTxResult
	err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		itemRev, err := q.LockItemRevForUpdate(ctx, in.Task)
		if err != nil {
			return err
		}
		if itemRev.UpdatedRev > in.Rev {
			return stale
		}
		row, err := q.HookLockActiveRunForOutcome(ctx, dbgen.HookLockActiveRunForOutcomeParams{
			ID:     in.Run,
			TaskID: in.Task,
			Part:   in.Part,
		})
		if err != nil {
			return err
		}
		scope, err := decodeOutcomeScope(row.PlanRev, row.Repo, row.TargetBranch, row.UpdatedRev, row.Root, row.Branch, row.BaseSha, row.Holder, row.Paths)
		if err != nil {
			return err
		}
		if err := a.validateOutcomeBinding(scope, cmd, in.Plan); err != nil {
			return err
		}
		if scope.base != preflightScope.base {
			return stale
		}
		wk := Work{ctx, tx, a}
		if err := wk.CheckCritical(in.Task, in.Part); err != nil {
			return err
		}
		if err := wk.CheckRunTaint(in.Run, in.Task, "check-outcome"); err != nil {
			return err
		}

		// Mirror to check_attempt/check_outcome when an open review_request already exists.
		part := in.Part
		res.openReqID, err = q.HookGetOpenReviewRequest(ctx, dbgen.HookGetOpenReviewRequestParams{
			TaskID:  in.Task,
			PlanRev: int32(in.Plan),
			Part:    &part,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			res.openReqID = 0
		} else if err != nil {
			return err
		}

		res.ids, res.allPassed, err = recordRunCheckOutcomes(ctx, q, in, source, res.openReqID)
		if err != nil {
			return err
		}

		res.newRev, err = q.BumpDeskRev(ctx)
		if err != nil {
			return err
		}
		_, err = q.BumpItemRev(ctx, dbgen.BumpItemRevParams{
			TaskID:    in.Task,
			GlobalRev: res.newRev,
		})
		return err
	})
	return res, err
}

// ExecuteRecordCheckOutcome persists authoritative Stop-gate check outcomes for an active work_run.
// Git preflight runs lock-free under its own timeout budget before opening a fresh 5s DB write
// transaction so a slow remote git fetch never starves the Postgres write transaction.
func (a *Services) ExecuteRecordCheckOutcome(ctx context.Context, in CheckOutcomeRequest) (CheckOutcomeResponse, error) {
	source, valErr := validateCheckOutcomeRequest(&in, a.Project)
	if valErr != nil {
		return CheckOutcomeResponse{}, valErr
	}

	cmd := Command{
		Task:   in.Task,
		Run:    in.Run,
		Part:   in.Part,
		Root:   in.Root,
		Branch: in.Branch,
		SHA:    in.SHA,
		Holder: in.Holder,
	}
	preflightTimeout := localCheckOutcomePreflightTTL
	if in.RemoteClient || strings.TrimSpace(in.RemoteRef) != "" {
		preflightTimeout = remoteCheckOutcomePreflightTTL
	}
	preflightCtx, cancelPreflight := context.WithTimeout(ctx, preflightTimeout)
	preflightScope, err := a.preflightCheckOutcome(preflightCtx, in, cmd)
	cancelPreflight()

	var txRes checkOutcomeTxResult
	if err == nil {
		txCtx, cancelTx := context.WithTimeout(ctx, checkOutcomeTxTimeout)
		txRes, err = a.applyCheckOutcomeTx(txCtx, in, cmd, source, preflightScope)
		cancelTx()
	}
	if errors.Is(err, ErrTaintBlocked) {
		return CheckOutcomeResponse{}, deskkit.Forbidden(err.Error(), err)
	}
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, stale) {
		return CheckOutcomeResponse{}, deskkit.Conflict("Запись проверки "+in.Part+" устарела. Сверьте запуск и план через next.", err)
	}
	if err != nil {
		return CheckOutcomeResponse{}, err
	}

	a.PublishEvent(StreamEvent{
		Rev:     txRes.newRev,
		Kind:    "check",
		Task:    in.Task,
		Request: txRes.openReqID,
	})

	reply := CheckOutcomeResponse{
		Recorded: len(txRes.ids),
		Passed:   txRes.allPassed,
		Rev:      txRes.newRev,
		Run:      in.Run,
		Part:     in.Part,
		IDs:      txRes.ids,
	}
	if txRes.openReqID > 0 {
		reply.ReviewRequest = txRes.openReqID
	}
	return reply, nil
}

func recordRunCheckOutcomes(ctx context.Context, q *dbgen.Queries, in CheckOutcomeRequest, source string, openReqID int64) ([]int64, bool, error) {
	ids := make([]int64, 0, len(in.Checks))
	allPassed := true
	for _, item := range in.Checks {
		if !item.Passed {
			allPassed = false
		}
		rowID, err := q.HookInsertRunCheckOutcome(ctx, dbgen.HookInsertRunCheckOutcomeParams{
			RunID:         in.Run,
			TaskID:        in.Task,
			PlanRev:       int32(in.Plan),
			Part:          in.Part,
			CheckKey:      item.CheckKey,
			Source:        source,
			CodeSha:       in.SHA,
			TreeSha:       in.TreeSHA,
			Passed:        item.Passed,
			ExitCode:      int32(item.ExitCode),
			DurationMs:    int32(item.DurationMS),
			EvidenceRef:   item.EvidenceRef,
			OutputExcerpt: item.OutputExcerpt,
			Command:       item.Command,
			FactsJson:     item.FactsJSON,
		})
		if err != nil {
			return nil, false, err
		}
		ids = append(ids, rowID)

		if openReqID > 0 {
			attemptID, err := q.HookInsertCheckAttempt(ctx, dbgen.HookInsertCheckAttemptParams{
				RequestID: openReqID,
				CheckKey:  item.CheckKey,
			})
			if err != nil {
				return nil, false, err
			}
			if err := q.HookInsertCheckOutcome(ctx, dbgen.HookInsertCheckOutcomeParams{
				AttemptID:   attemptID,
				Passed:      item.Passed,
				EvidenceRef: item.EvidenceRef,
			}); err != nil {
				return nil, false, err
			}
		}
	}
	return ids, allPassed, nil
}
