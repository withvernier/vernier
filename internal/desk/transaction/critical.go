package transaction

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/reviewpolicy"
)

const MissingConfirmation = deskkit.MissingConfirmation

// A critical request never occupies the plan or result review slot.
func (w Work) requestCritical(c Command, out *Result) (string, error) {
	change := strings.TrimSpace(c.Change)
	if c.Task == "" || c.Plan <= 0 || c.Part == "" || c.ID != 0 || change == "" || c.Body == "" ||
		len([]rune(change)) > 4000 || len([]rune(c.Body)) > 4000 {
		return "", problem("Укажите часть, изменение и последствия до 4000 символов каждое")
	}
	if err := ensureTaskOpenForWork(w.Context, w.Tx, c.Task); err != nil {
		return "", err
	}
	q := dbgen.New(w.Tx)
	base, err := q.CriticalGetRequestBaseline(w.Context, dbgen.CriticalGetRequestBaselineParams{
		TaskID:  c.Task,
		PlanRev: int32(c.Plan),
		Part:    c.Part,
	})
	if err != nil {
		return "", err
	}
	criterion, title, ref := base.Meaning, base.Title, base.ArtifactRef
	subject := "Изменение " + c.Part + " · " + title
	if len([]rune(subject)) > 160 {
		subject = string([]rune(subject)[:157]) + "..."
	}
	task, id, err := w.ReceiveID(Command{Task: c.Task, Title: subject, Sender: "Vernier", Body: c.Body}, "local", "")
	if err != nil {
		return "", err
	}
	page, err := json.Marshal([]any{id, task, c.Plan, ref, c.Part, criterion, change, c.Body})
	if err != nil {
		return "", err
	}
	out.Letter = id
	return task, q.CriticalInsertRequest(w.Context, dbgen.CriticalInsertRequestParams{
		LetterID:   id,
		TaskID:     task,
		PlanRev:    int32(c.Plan),
		Part:       c.Part,
		Baseline:   criterion,
		ChangeText: change,
		PageSha256: fmt.Sprintf("%x", sha256.Sum256(page)),
	})
}

type criticalLetterDetail struct {
	Task     string `json:"task"`
	Private  bool   `json:"private"`
	Imported bool   `json:"imported"`
	Obsolete bool   `json:"obsolete"`
	Critical *struct {
		Part       string `json:"part"`
		Plan       int    `json:"plan"`
		Allowed    bool   `json:"allowed"`
		Verdict    string `json:"verdict"`
		PageSHA256 string `json:"page_sha256"`
	} `json:"critical"`
	Provenance *struct {
		Integrity string `json:"integrity"`
	} `json:"provenance"`
}

func (w Work) loadPendingCriticalDetail(letterID int64) (criticalLetterDetail, bool) {
	row, err := dbgen.New(w.Tx).MailGetLetterDetailJSON(w.Context, letterID)
	if err != nil {
		return criticalLetterDetail{}, false
	}
	var detail criticalLetterDetail
	if json.Unmarshal(row.Letter, &detail) != nil || detail.Private || detail.Obsolete ||
		detail.Critical == nil || !detail.Critical.Allowed || detail.Critical.Verdict != "" {
		return criticalLetterDetail{}, false
	}
	return detail, true
}

func (w Work) maybeAutoApproveCritical(taskID string, c Command, out *Result) {
	if out == nil || out.Letter <= 0 || w.Services == nil {
		return
	}
	q := dbgen.New(w.Tx)
	cfg, chiefEnabled, ok := LoadAutonomySettingsWithChief(w.Context, q)
	stage, maxRisk, _, _, _, axesOK := coord.EffectiveAutonomyAxes(cfg, time.Now().UTC())
	if !ok || !axesOK || chiefEnabled ||
		coord.AutoStageRank(stage) < coord.AutoStageRank(coord.AutoStageReview) ||
		coord.AutoRiskRank(maxRisk) < coord.AutoRiskRank(coord.AutoRiskAll) {
		return
	}
	detail, valid := w.loadPendingCriticalDetail(out.Letter)
	if !valid {
		return
	}
	var allPaths []string
	if rows, err := q.AutonomyListTaskPlanPaths(w.Context, taskID); err == nil {
		for _, raw := range rows {
			allPaths = append(allPaths, reviewpolicy.JSONPathsToStrings(raw)...)
		}
	}
	risk := reviewpolicy.RiskHigh
	if len(allPaths) > 0 {
		risk = reviewpolicy.AssessRiskWithPolicy(allPaths, 0, w.Services.LoadActivePolicy()).Tier
	}
	tainted, _ := q.AutonomyHasTaskTaint(w.Context, dbgen.AutonomyHasTaskTaintParams{TaskID: taskID, RunID: c.Run})
	untrusted := detail.Imported || (detail.Provenance != nil && !strings.EqualFold(detail.Provenance.Integrity, "trusted"))
	dec, _ := evaluateAutonomyGateWithLiveHedwig(w.Context, q, cfg, coord.AutonomyGateInput{
		Stage: "A3", ItemKind: "critical", TaskID: taskID, PartKey: detail.Critical.Part,
		PlanVersion: detail.Critical.Plan, LetterID: out.Letter, Risk: risk, Paths: allPaths,
		Tainted: tainted, SourceUntrusted: untrusted,
	}, allPaths)
	if dec.Allowed {
		// A failed automatic answer leaves the request pending. Roll back both
		// writes to a savepoint before committing the request.
		err := pgx.BeginFunc(w.Context, w.Tx, func(tx pgx.Tx) error {
			auto := Work{w.Context, tx, w.Services}
			return auto.insertCriticalDecision(Command{
				ID: out.Letter, Task: taskID, Plan: detail.Critical.Plan, Part: detail.Critical.Part,
				Verdict: "approve", Body: dec.Reason, PageSHA256: detail.Critical.PageSHA256,
			}, AutonomyActorSystem)
		})
		if err != nil {
			return
		}
	}
	RecordAutonomyDecisionLog(w.Context, q, taskID, "", detail.Critical.Part, detail.Critical.Plan, 0, "A3", "", "", "", cfg.AutonomyMode, risk, dec)
}

func (w Work) decideCritical(c Command) (string, error) {
	shortAnswer := c.ID > 0 && c.Answer == "approve" && c.Task == "" && c.Part == "" && c.Plan == 0 &&
		c.Verdict == "" && !c.ConfirmL3 && c.PageSHA256 == "" && !c.Publish && len(c.Decisions) == 0
	if !shortAnswer {
		if c.Task == "" || c.Part == "" || c.Plan <= 0 || c.ID <= 0 ||
			(c.Verdict != "approve" && c.Verdict != "return") || c.Publish || len(c.Decisions) > 0 {
			return "", problem("Выберите решение для одной части")
		}
		if !c.ConfirmL3 {
			return "", MissingConfirmation
		}
		if c.Verdict == "return" && c.Body == "" {
			return "", problem("Укажите, что доработать")
		}
	}
	if err := w.ensureCriticalTaskOpen(c.ID); err != nil {
		return "", err
	}
	if shortAnswer {
		detail, ok := w.loadPendingCriticalDetail(c.ID)
		if !ok {
			return "", pgx.ErrNoRows
		}
		c.Task, c.Part, c.Plan, c.PageSHA256 = detail.Task, detail.Critical.Part, detail.Critical.Plan, detail.Critical.PageSHA256
		c.Verdict = "approve"
		if c.Body == "" {
			c.Body = strings.TrimSpace(c.Reason)
		}
	}
	return c.Task, w.insertCriticalDecision(c, currentActorID(w.Context))
}

// Recheck on submit even for runs opened before the change was raised.
func (w Work) CheckCritical(task, part string) error {
	if task == "" || part == "" {
		return problem("Укажите задачу и часть")
	}
	status, err := dbgen.New(w.Tx).CriticalGetGateStatus(w.Context, dbgen.CriticalGetGateStatusParams{
		TaskID: task,
		Part:   part,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if status != "approved" {
		return problem("Сначала согласуйте критическое изменение для " + part)
	}
	return nil
}
