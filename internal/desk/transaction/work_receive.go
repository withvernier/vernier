package transaction

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/core/planning"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/security"
)

var Ticket = regexp.MustCompile("(?i)\\bVRN-([0-9]{1,8})\\b")

var QuoteStart = regexp.MustCompile(`(?im)^(?:[ \t]*>|(?:от|from):[ \t]+|[- ]{3,}(?:original message|исходное сообщение))`)

var DiscoveredFromLine = regexp.MustCompile(`(?im)^[ \t]*discovered-from:[ \t]+\S`)

type ProvenanceInput struct {
	Channel             string
	SenderKind          string
	IngressPrincipalID  string
	AuthorPrincipalID   string
	Integrity           string
	Confidentiality     string
	SanitizedBlobSHA256 string
	OriginalSHA256      string
	AuditFindings       []security.AuditFinding
	SuggestedTaskID     string
	authorship          string
}

func (w Work) insertMessageProvenance(letterID int64, prov ProvenanceInput) error {
	channel := prov.Channel
	if channel == "" {
		channel = "local"
	}
	senderKind := prov.SenderKind
	if senderKind == "" {
		senderKind = "unknown"
	}
	integrity := prov.Integrity
	if integrity == "" {
		integrity = "untrusted"
	}
	confidentiality := prov.Confidentiality
	if confidentiality == "" {
		confidentiality = "public"
	}
	findings := prov.AuditFindings
	if findings == nil {
		findings = []security.AuditFinding{}
	}
	findingsJSON, err := json.Marshal(findings)
	if err != nil {
		return err
	}
	var ingressArg, authorArg, blobArg, origArg, suggestedArg *string
	if prov.IngressPrincipalID != "" {
		v := prov.IngressPrincipalID
		ingressArg = &v
	}
	if prov.AuthorPrincipalID != "" {
		v := prov.AuthorPrincipalID
		authorArg = &v
	}
	if prov.SanitizedBlobSHA256 != "" {
		v := prov.SanitizedBlobSHA256
		blobArg = &v
	}
	if prov.OriginalSHA256 != "" {
		v := prov.OriginalSHA256
		origArg = &v
	}
	if prov.SuggestedTaskID != "" {
		v := prov.SuggestedTaskID
		suggestedArg = &v
	}
	return dbgen.New(w.Tx).InsertAttributedMessageProvenance(w.Context, dbgen.InsertAttributedMessageProvenanceParams{
		MessageID:           letterID,
		Channel:             channel,
		SenderKind:          senderKind,
		IngressPrincipalID:  ingressArg,
		AuthorPrincipalID:   authorArg,
		Integrity:           integrity,
		Confidentiality:     confidentiality,
		SanitizedBlobSha256: blobArg,
		OriginalSha256:      origArg,
		AuditFindings:       json.RawMessage(findingsJSON),
		Authorship:          provenanceAuthorship(prov),
		SuggestedTaskID:     suggestedArg,
	})
}

func (w Work) receive(c Command) (string, error) {
	task, _, err := w.ReceiveID(c, "local", "")
	return task, err
}

func (w Work) ReceiveID(c Command, account, external string) (string, int64, error) {
	p := deskkit.PrincipalFromContext(w.Context)
	prov := ProvenanceInput{
		Channel:            "local",
		SenderKind:         "human",
		IngressPrincipalID: p.ID,
		AuthorPrincipalID:  p.ID,
		Integrity:          "trusted",
		Confidentiality:    "public",
	}
	if c.Private {
		prov.Confidentiality = "private"
	}
	switch {
	case account == "maildir":
		prov.Channel = "eml"
		prov.SenderKind = "unknown"
		prov.IngressPrincipalID = "maildir"
		prov.AuthorPrincipalID = ""
		prov.Integrity = "untrusted"
		prov.Confidentiality = "private"
		c.Private = true
	case p.IsAgent():
		if c.Action == "receive" {
			if err := w.CheckRunTaintOrAnyActive(c.Run, c.Task, "receive"); err != nil {
				return c.Task, 0, err
			}
			rep, err := security.AuditText(w.Context, "receive:agent", c.Title+"\n"+c.Body)
			if err != nil {
				return "", 0, problem("Проверка безопасности входящего сообщения завершилась ошибкой; сообщение отклонено")
			}
			prov.AuditFindings = rep.Findings
			c.Title, _ = security.StripIngressUnicode(c.Title)
			c.Body, _ = security.StripIngressUnicode(c.Body)
			c.Sender, _ = security.StripIngressUnicode(c.Sender)
			c.Title = strings.TrimSpace(c.Title)
			c.Body = strings.TrimSpace(c.Body)
			c.Sender = strings.TrimSpace(c.Sender)
		}
		prov.Channel = "local"
		prov.SenderKind = "agent"
		prov.IngressPrincipalID = p.ID
		prov.AuthorPrincipalID = p.ID
		prov.Integrity = "trusted"
		if c.Action == "receive" && (strings.EqualFold(c.Sender, "Система") || strings.EqualFold(c.Sender, "Vernier") || len(prov.AuditFindings) > 0) {
			prov.Integrity = "untrusted"
		}
	case account == "system":
		prov.Channel = "system"
		prov.SenderKind = "agent"
		prov.IngressPrincipalID = "system:desk"
		prov.AuthorPrincipalID = ""
		prov.Integrity = "trusted"
	case p.Role == deskkit.RoleUnknown:
		// Internal/Seed calls without HTTP request context (e.g. Seed.go, branch_notice.go).
		if c.Sender == "Система" || c.Sender == "Vernier" {
			prov.Channel = "system"
			prov.SenderKind = "agent"
			prov.IngressPrincipalID = "system:desk"
			prov.AuthorPrincipalID = ""
		} else {
			prov.IngressPrincipalID = "operator:local"
			prov.AuthorPrincipalID = "operator:local"
		}
	case p.IsOperator() && c.Action == "" && (c.Sender == "Система" || c.Sender == "Vernier"):
		// Desk-generated system notices triggered by operator actions (e.g. closeTask, requestSync).
		prov.Channel = "system"
		prov.SenderKind = "agent"
		prov.IngressPrincipalID = "system:desk"
		prov.AuthorPrincipalID = ""
		prov.Integrity = "trusted"
	}
	prov.authorship = w.receiveAuthorship(c, account)
	task, id, _, err := w.ReceiveWithProvenance(c, account, external, prov, false)
	return task, id, err
}

func (w Work) ReceiveWithProvenance(c Command, account, external string, prov ProvenanceInput, skipSecretCheck bool) (string, int64, bool, error) {
	if c.Title == "" || c.Body == "" || len([]rune(c.Title)) > 160 {
		return "", 0, false, problem("Заполните тему и текст")
	}
	if !skipSecretCheck {
		if err := CheckNoSecrets(w.Context, c.Title, c.Body); err != nil {
			return "", 0, false, err
		}
	}
	c.Part = strings.TrimSpace(c.Part)
	if c.Sender == "" {
		c.Sender = "Вы"
	}
	explicitThread := c.Task != "" || c.ID != 0
	untrusted := prov.Integrity != "trusted"
	if prov.Confidentiality == "private" {
		c.Private = true
	}
	q := dbgen.New(w.Tx)
	var thread string
	var hasParentCriterion bool
	var planRev, critRev int32
	var code string
	var planReqID int64
	if c.ID != 0 {
		var err error
		thread, hasParentCriterion, err = w.resolveLetterReply(&c, &prov)
		if err != nil {
			return "", 0, false, err
		}
	} else {
		if err := w.resolveIncomingLetterTask(&c, &prov); err != nil {
			return "", 0, false, err
		}
		if c.Part != "" && !untrusted {
			if c.Task == "" {
				return "", 0, false, problem("Для привязки к критерию укажите задачу и действующий план")
			}
			crit, err := q.SubmitGetCurrentPartCriterion(w.Context, dbgen.SubmitGetCurrentPartCriterionParams{
				TaskID: c.Task,
				Part:   c.Part,
			})
			if errors.Is(err, pgx.ErrNoRows) {
				return "", 0, false, problem("Часть не найдена в текущем плане задачи")
			}
			if err != nil {
				return "", 0, false, err
			}
			planRev, code, critRev, planReqID = crit.PlanRev, crit.Code, crit.Revision, crit.RequestID
		}
	}
	if c.Private {
		prov.Confidentiality = "private"
	} else {
		prov.Confidentiality = "public"
	}

	id, err := q.SubmitInsertMessage(w.Context, dbgen.SubmitInsertMessageParams{
		Account:    account,
		ThreadKey:  thread,
		ExternalID: external,
	})
	if err != nil {
		return "", 0, false, err
	}
	s := "pending"
	if !untrusted && c.Task != "" {
		s = "linked"
		if err = q.SubmitInsertMessageTask(w.Context, dbgen.SubmitInsertMessageTaskParams{
			MessageID: id,
			TaskID:    c.Task,
		}); err != nil {
			return "", 0, false, err
		}
	} else if !untrusted && c.ID != 0 {
		s = "dismissed"
	}
	err = q.SubmitInsertLetter(w.Context, dbgen.SubmitInsertLetterParams{
		ID:      id,
		Sender:  c.Sender,
		Title:   c.Title,
		Body:    c.Body,
		Private: c.Private,
		Status:  s,
	})
	if err == nil {
		err = w.insertMessageProvenance(id, prov)
	}
	if err == nil && c.ID != 0 {
		err = q.SubmitInsertReply(w.Context, dbgen.SubmitInsertReplyParams{
			LetterID: id,
			ParentID: c.ID,
		})
	}
	if err == nil && !untrusted && c.ID != 0 && hasParentCriterion {
		err = q.SubmitCopyLetterCriterionFromParent(w.Context, dbgen.SubmitCopyLetterCriterionFromParentParams{
			LetterID:       id,
			ParentLetterID: c.ID,
		})
	} else if err == nil && !untrusted && c.ID == 0 && c.Part != "" {
		err = q.SubmitInsertLetterCriterion(w.Context, dbgen.SubmitInsertLetterCriterionParams{
			LetterID:      id,
			TaskID:        c.Task,
			PlanRev:       planRev,
			Part:          c.Part,
			Code:          code,
			CriterionRev:  critRev,
			PlanRequestID: planReqID,
		})
	}
	return c.Task, id, c.Private, w.finishTaskMessage(c, id, prov, explicitThread, err)
}

func (w Work) resolveLetterReply(c *Command, prov *ProvenanceInput) (string, bool, error) {
	q := dbgen.New(w.Tx)
	untrusted := prov.Integrity != "trusted"
	parent, err := q.SubmitGetReplyParent(w.Context, c.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, problem("Исходное сообщение не найдено")
	}
	if err != nil {
		return "", false, err
	}
	thread := parent.ThreadKey
	task := parent.TaskID
	private := parent.Private
	parentPart := parent.Part
	hasParentCriterion := parent.HasParentCriterion
	parentConf := parent.Confidentiality
	if c.Task != "" && c.Task != task {
		return "", false, problem("Задача ответа отличается от задачи исходного сообщения")
	}
	if c.Part != "" {
		if !hasParentCriterion {
			return "", false, problem("Нельзя указать часть для ответа на письмо без привязки к критерию")
		}
		if c.Part != parentPart {
			return "", false, problem("Часть ответа отличается от привязки исходного письма")
		}
	}
	c.Private = private || c.Private || parentConf == "private"
	if untrusted {
		// Untrusted reply in an already-linked thread: preserve parent, thread_key, and strictest privacy,
		// record parent task as suggested_task_id, but DO NOT auto-link into message_task or letter_criterion.
		if task != "" && prov.SuggestedTaskID == "" {
			prov.SuggestedTaskID = task
		}
		c.Task = ""
		hasParentCriterion = false
	} else {
		c.Task = task
	}
	return thread, hasParentCriterion, nil
}

func (w Work) resolveIncomingLetterTask(c *Command, prov *ProvenanceInput) error {
	q := dbgen.New(w.Tx)
	untrusted := prov.Integrity != "trusted"
	if c.Task == "" {
		if !untrusted && DiscoveredFromLine.MatchString(c.Body) {
			return nil
		}
		text := c.Body
		if start := QuoteStart.FindStringIndex(text); start != nil {
			text = text[:start[0]]
		}
		found := Ticket.FindAllStringSubmatch(c.Title+" "+text, -1)
		if len(found) > 0 {
			num, _ := strconv.Atoi(found[0][1])
			for _, f := range found {
				if f[1] != found[0][1] {
					num = 0
				}
			}
			if num > 0 {
				num32 := int32(num)
				matchedTask, err := q.SubmitGetTaskIDByNumber(w.Context, &num32)
				if err != nil && !errors.Is(err, pgx.ErrNoRows) {
					return err
				}
				if matchedTask != "" {
					if untrusted {
						prov.SuggestedTaskID = matchedTask
					} else {
						c.Task = matchedTask
					}
				}
			}
		}
	} else if untrusted {
		// External untrusted ingress never auto-links directly into message_task.
		if prov.SuggestedTaskID == "" {
			prov.SuggestedTaskID = c.Task
		}
		c.Task = ""
	}
	return nil
}

func (w Work) validateProposalPlanDraft(c Command) error {
	var rows []Criteria
	if len(c.Rows) > 0 {
		rows = cloneCriteriaRows(c.Rows)
	} else if strings.Contains(c.Body, "vrn-plan") {
		extracted, found, err := ExtractProposalPlanDraft(c.Body)
		if err != nil || !found {
			return nil
		}
		rows = extracted
	}
	if len(rows) == 0 {
		return nil
	}
	if len(rows) > 24 {
		return problem("Нужно от 1 до 24 критериев")
	}
	repoKey := strings.TrimSpace(c.Repo)
	if repoKey == "" && w.Services != nil {
		repoKey = strings.TrimSpace(w.Services.Project)
	}
	if strings.EqualFold(repoKey, "none") {
		repoKey = ""
	}
	return w.normalizePlanCriteria("", repoKey, 0, rows)
}

func cloneCriteriaRows(rows []Criteria) []Criteria {
	out := make([]Criteria, len(rows))
	for i, row := range rows {
		row.Paths = slices.Clone(row.Paths)
		row.Depends = slices.Clone(row.Depends)
		row.RequiredChecks = slices.Clone(row.RequiredChecks)
		row.Inputs = slices.Clone(row.Inputs)
		out[i] = row
	}
	return out
}

func proposalEligibleForChiefGreenFastPath(risk reviewpolicy.RiskTier, paths []string, tainted, untrusted bool, preflightWarnings int) bool {
	if risk != reviewpolicy.RiskLow || tainted || untrusted || preflightWarnings > 0 {
		return false
	}
	return !slices.ContainsFunc(paths, coord.IsProtectedPerimeterPath)
}

func (w Work) maybeAutoAcceptProposal(letterID int64, c Command, out *Result) (string, error) {
	if w.Services == nil {
		return "", nil
	}
	q := dbgen.New(w.Tx)
	cfg, chiefEnabled, ok := LoadAutonomySettingsWithChief(w.Context, q)
	if !ok || coord.ControlLevelRank(cfg.ControlLevel) < coord.ControlLevelRank(coord.ControlLevelA1) {
		return "", nil
	}
	prop, err := q.AutonomyGetProposalContext(w.Context, letterID)
	if err != nil || prop.Private || prop.Status != "pending" || prop.IsQuestion || prop.IsCritical {
		return "", nil
	}
	rows := c.Rows
	if len(rows) == 0 && strings.Contains(prop.Body, "vrn-plan") {
		extracted, found, exErr := ExtractProposalPlanDraft(prop.Body)
		if exErr != nil {
			return "", exErr
		}
		if found {
			rows = extracted
		}
	}
	var allPaths []string
	for _, r := range rows {
		allPaths = append(allPaths, r.Paths...)
	}
	risk := reviewpolicy.RiskLow
	if len(allPaths) > 0 {
		risk = reviewpolicy.AssessRiskWithPolicy(allPaths, 0, w.Services.LoadActivePolicy()).Tier
	}
	untrusted := prop.Imported || !strings.EqualFold(prop.Integrity, "trusted")
	tainted := coord.HasActiveTaintFailClosed(w.Context, q)
	var preflightWarnings int
	if out != nil {
		preflightWarnings = planning.CountBlockingWarnings(out.Warnings)
	}
	if chiefEnabled && !proposalEligibleForChiefGreenFastPath(risk, allPaths, tainted, untrusted, preflightWarnings) {
		return "", nil
	}
	dec := coord.EvaluateAutonomyGate(cfg, coord.AutonomyGateInput{
		Stage:             "A1",
		ItemKind:          "proposal",
		TaskID:            fmt.Sprintf("letter:%d", prop.ID),
		PlanVersion:       1,
		LetterID:          prop.ID,
		Risk:              risk,
		Paths:             allPaths,
		Tainted:           tainted,
		SourceUntrusted:   untrusted,
		PreflightWarnings: preflightWarnings,
	})
	if !dec.Allowed {
		RecordAutonomyDecisionLog(w.Context, q, "", "", "", 1, 0, "A1", "", "", "", cfg.AutonomyMode, risk, dec)
		return "", nil
	}
	repoKey := strings.TrimSpace(c.Repo)
	if repoKey == "" {
		if w.Services.Project != "" {
			if _, hasProj := w.Services.Repos[w.Services.Project]; hasProj {
				repoKey = w.Services.Project
			}
		}
	} else if !strings.EqualFold(repoKey, "none") {
		if _, hasRepo := w.Services.Repos[repoKey]; !hasRepo {
			return "", nil
		}
	}
	subTx, err := w.Tx.Begin(w.Context)
	if err != nil {
		return "", err
	}
	subWork := Work{Context: w.Context, Tx: subTx, Services: w.Services}
	newTaskID, err := subWork.resolve(Command{Action: "take", ID: letterID, Repo: repoKey}, out)
	if err != nil {
		_ = subTx.Rollback(w.Context)
		if out != nil {
			out.Request = 0
		}
		return "", err
	}
	if newTaskID == "" {
		_ = subTx.Rollback(w.Context)
		if out != nil {
			out.Request = 0
		}
		return "", nil
	}
	if err := subTx.Commit(w.Context); err != nil {
		if out != nil {
			out.Request = 0
		}
		return "", err
	}
	RecordAutonomyDecisionLog(w.Context, q, newTaskID, "", "", 1, 0, "A1", "", "", "", cfg.AutonomyMode, risk, dec)
	if out != nil && out.Request > 0 && coord.ControlLevelRank(cfg.ControlLevel) >= coord.ControlLevelRank(coord.ControlLevelA2) {
		w.maybeAutoAcceptPlan(newTaskID, Command{Action: "plan", Task: newTaskID, Rows: rows}, out)
	}
	return newTaskID, nil
}
