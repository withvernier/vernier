package desk

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
)

var (
	checkSourcePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)
	gitSHAPattern      = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
)

type checkOutcomeItem struct {
	CheckKey      string `json:"check_key" required:"false"`
	Passed        bool   `json:"passed" required:"false"`
	ExitCode      int    `json:"exit_code" required:"false"`
	DurationMS    int64  `json:"duration_ms" required:"false"`
	EvidenceRef   string `json:"evidence_ref" required:"false"`
	OutputExcerpt string `json:"output_excerpt,omitempty"`
}

type checkOutcomeRequest struct {
	Rev     int64              `json:"rev" required:"false"`
	Run     int64              `json:"run" required:"false"`
	Plan    int                `json:"plan" required:"false"`
	Task    string             `json:"task" required:"false"`
	Part    string             `json:"part" required:"false"`
	Repo    string             `json:"repo" required:"false"`
	Root    string             `json:"root" required:"false"`
	Branch  string             `json:"branch" required:"false"`
	SHA     string             `json:"sha" required:"false"`
	TreeSHA string             `json:"tree_sha,omitempty"`
	Holder  string             `json:"holder,omitempty"`
	Source  string             `json:"source,omitempty"`
	Checks  []checkOutcomeItem `json:"checks" required:"false"`
}

type checkOutcomeResponse struct {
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

func validateCheckOutcomeRequest(in *checkOutcomeRequest, project string) (string, error) {
	if in.Rev < 1 || in.Run < 1 || in.Plan < 1 ||
		strings.TrimSpace(in.Task) == "" || strings.TrimSpace(in.Part) == "" ||
		in.Repo != project || strings.TrimSpace(in.Root) == "" ||
		strings.TrimSpace(in.Branch) == "" || !gitSHAPattern.MatchString(in.SHA) ||
		len(in.Checks) == 0 || len(in.Checks) > 64 {
		return "", problem("Проверьте проект, запуск, версию плана, SHA и список результатов проверок.")
	}
	in.TreeSHA = strings.TrimSpace(in.TreeSHA)
	if in.TreeSHA != "" && !gitSHAPattern.MatchString(in.TreeSHA) {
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
	}
	return source, nil
}

func (a *App) validateOutcomeBinding(b runScope, c Command, plan int) error {
	if holder := strings.TrimSpace(c.Holder); holder != "" && holder != b.holder {
		return problem(c.Part + ": запуск принадлежит другому исполнителю. Проверьте next.")
	}
	if b.repo == "" || a.project != b.repo || b.root != c.Root || b.branch != c.Branch {
		return problem(c.Part + ": проверьте проект, рабочий каталог и ветку запуска через next.")
	}
	if b.plan != plan {
		return stale
	}
	return nil
}

func decodeOutcomeScope(planRev int32, repo string, updatedRev int64, root, branch, baseSha, holder string, rawPaths []byte) (runScope, error) {
	paths, err := decodeRunPaths(rawPaths)
	if err != nil {
		return runScope{}, err
	}
	return runScope{
		plan:       int(planRev),
		updatedRev: updatedRev,
		repo:       repo,
		root:       root,
		branch:     branch,
		base:       baseSha,
		holder:     holder,
		paths:      paths,
	}, nil
}

func (a *App) preflightCheckOutcome(ctx context.Context, in checkOutcomeRequest, cmd Command) (runScope, error) {
	row, err := dbgen.New(a.db).HookGetActiveRunForOutcome(ctx, dbgen.HookGetActiveRunForOutcomeParams{
		ID:     in.Run,
		TaskID: in.Task,
		Part:   in.Part,
	})
	if err != nil {
		return runScope{}, err
	}
	scope, err := decodeOutcomeScope(row.PlanRev, row.Repo, row.UpdatedRev, row.Root, row.Branch, row.BaseSha, row.Holder, row.Paths)
	if err != nil {
		return runScope{}, err
	}
	if scope.updatedRev > in.Rev {
		return runScope{}, stale
	}
	if err := a.validateOutcomeBinding(scope, cmd, in.Plan); err != nil {
		return runScope{}, err
	}
	if err := a.verifyRunWorktreeHead(ctx, scope, in.Part, in.SHA); err != nil {
		return runScope{}, err
	}
	return scope, nil
}

// executeRecordCheckOutcome persists authoritative Stop-gate check outcomes for an active work_run.
// Git WorktreeHead verification runs lock-free before opening a short DB transaction that locks
// only the target item and work_run row, avoiding global desk_meta contention and false 409s.
func (a *App) executeRecordCheckOutcome(ctx context.Context, in checkOutcomeRequest) (checkOutcomeResponse, error) {
	source, valErr := validateCheckOutcomeRequest(&in, a.project)
	if valErr != nil {
		return checkOutcomeResponse{}, valErr
	}

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	cmd := Command{
		Task:   in.Task,
		Run:    in.Run,
		Part:   in.Part,
		Root:   in.Root,
		Branch: in.Branch,
		SHA:    in.SHA,
		Holder: in.Holder,
	}
	preflightScope, err := a.preflightCheckOutcome(ctx, in, cmd)
	var (
		newRev    int64
		openReqID int64
		ids       []int64
		allPassed bool
	)
	if err == nil {
		err = pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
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
			scope, err := decodeOutcomeScope(row.PlanRev, row.Repo, row.UpdatedRev, row.Root, row.Branch, row.BaseSha, row.Holder, row.Paths)
			if err != nil {
				return err
			}
			if err := a.validateOutcomeBinding(scope, cmd, in.Plan); err != nil {
				return err
			}
			if scope.base != preflightScope.base {
				return stale
			}
			wk := work{ctx, tx, a}
			if err := wk.checkCritical(in.Task, in.Part); err != nil {
				return err
			}
			if err := wk.checkRunTaint(in.Run, in.Task, "check-outcome"); err != nil {
				return err
			}

			// Mirror to check_attempt/check_outcome when an open review_request already exists.
			part := in.Part
			openReqID, err = q.HookGetOpenReviewRequest(ctx, dbgen.HookGetOpenReviewRequestParams{
				TaskID:  in.Task,
				PlanRev: int32(in.Plan),
				Part:    &part,
			})
			if errors.Is(err, pgx.ErrNoRows) {
				openReqID = 0
			} else if err != nil {
				return err
			}

			ids, allPassed, err = recordRunCheckOutcomes(ctx, q, in, source, openReqID)
			if err != nil {
				return err
			}

			newRev, err = q.BumpDeskRev(ctx)
			if err != nil {
				return err
			}
			_, err = q.BumpItemRev(ctx, dbgen.BumpItemRevParams{
				TaskID:    in.Task,
				GlobalRev: newRev,
			})
			return err
		})
	}
	if errors.Is(err, ErrTaintBlocked) {
		return checkOutcomeResponse{}, huma.Error403Forbidden(err.Error())
	}
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, stale) {
		return checkOutcomeResponse{}, huma.Error409Conflict("Запись проверки " + in.Part + " устарела. Сверьте запуск и план через next.")
	}
	if err != nil {
		return checkOutcomeResponse{}, err
	}

	a.publishEvent(StreamEvent{
		Rev:     newRev,
		Kind:    "check",
		Task:    in.Task,
		Request: openReqID,
	})

	reply := checkOutcomeResponse{
		Recorded: len(ids),
		Passed:   allPassed,
		Rev:      newRev,
		Run:      in.Run,
		Part:     in.Part,
		IDs:      ids,
	}
	if openReqID > 0 {
		reply.ReviewRequest = openReqID
	}
	return reply, nil
}

func recordRunCheckOutcomes(ctx context.Context, q *dbgen.Queries, in checkOutcomeRequest, source string, openReqID int64) ([]int64, bool, error) {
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
