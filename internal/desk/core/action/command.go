// Package action owns Desk command input and validation independent of storage.
package action

import (
	"strings"

	"vernier/internal/desk/deskkit"
	"vernier/internal/openspec"
)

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
	FilePath     string `json:"file_path"`
	LineNumber   int    `json:"line_number"`
	LineKey      string `json:"line_key,omitempty" required:"false"`
	CommitSHA    string `json:"commit_sha,omitempty" required:"false"`
	Body         string `json:"body"`
	SourceNoteID int64  `json:"source_note_id,omitempty" required:"false"`
}

type Command struct {
	CommandID                                                  string `json:"command_id,omitempty"`
	ConfirmL3                                                  bool     `json:"confirm_l3,omitempty"`
	AcceptUnobserved                                           bool     `json:"accept_unobserved,omitempty"`
	AcceptUnobservedPaths                                      []string `json:"accept_unobserved_paths,omitempty"`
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
	RemoteRef                                                  string        `json:"remote_ref,omitempty"`
	Conflicts                                                  []string      `json:"conflicts,omitempty"`
	Tasks                                                      []string      `json:"tasks,omitempty"`
	SyncItems                                                  []SyncRequest `json:"sync_items,omitempty"`
	Status                                                     string        `json:"status,omitempty"`
	Reason                                                     string        `json:"reason,omitempty"`
	SupersededBy                                               string        `json:"superseded_by,omitempty"`
}

type HandoffSummary struct {
	Dirty  bool     `json:"dirty"`
	Staged bool     `json:"staged"`
	Paths  []string `json:"paths,omitempty"`
}

type PartDecision struct {
	ID           int64              `json:"id"`
	Task         string             `json:"task,omitempty" required:"false"`
	Verdict      string             `json:"verdict"`
	Reason       string             `json:"reason,omitempty"`
	Publish      bool               `json:"publish,omitempty" required:"false"`
	DiffComments []DiffCommentInput `json:"diff_comments,omitempty" required:"false"`
}

type SyncRequest struct {
	Source    string   `json:"source"`
	Target    string   `json:"target"`
	SHA       string   `json:"sha,omitempty"`
	Conflicts []string `json:"conflicts,omitempty"`
	Tasks     []string `json:"tasks,omitempty"`
}

type InputRef struct {
	Task string `json:"task"`
	Part string `json:"part"`
}

// Prepare checks action-specific fields and normalizes a command before dispatch.
// The caller passes a copy so preflight and notification inputs stay unchanged.
func (c *Command) Prepare() error {
	if c.OpenSpec != nil && c.Action != "plan" {
		return deskkit.Problem("Укажите OpenSpec только при подаче плана")
	}
	if len(c.Evidence) > 0 && c.Action != "submit" {
		return deskkit.Problem("Укажите доказательства сценариев только при подаче результата")
	}
	if (c.AcceptUnobserved || len(c.AcceptUnobservedPaths) > 0) && c.Action != "submit" {
		return deskkit.Problem("Принятие unobserved_diff допускается только при подаче результата")
	}
	if len(c.AcceptUnobservedPaths) > 0 && !c.AcceptUnobserved {
		return deskkit.Problem("Для указания accept_unobserved_paths требуется явный флаг accept_unobserved")
	}
	if len(c.AcceptUnobservedPaths) > 0 {
		clean, err := normalizeAcceptUnobservedPaths(c.AcceptUnobservedPaths)
		if err != nil {
			return err
		}
		c.AcceptUnobservedPaths = clean
	}
	if len(c.DiffComments) > 0 && c.Action != "return" && c.Action != "return_merge" {
		return deskkit.Problem("Построчные комментарии к diff указываются только при возврате результата")
	}
	if len(c.Impacts) > 0 && c.Action != "ask" {
		return deskkit.Problem("Связи ожидания указываются только для уточнения")
	}
	if (strings.TrimSpace(c.RecommendedOption) != "" || strings.TrimSpace(c.RecommendReason) != "") && c.Action != "ask" {
		return deskkit.Problem("Рекомендуемый вариант указывается только для уточнения")
	}
	c.Body = strings.TrimSpace(c.Body)
	c.Title = strings.TrimSpace(c.Title)
	c.SHA = strings.TrimSpace(c.SHA)
	c.Reason = strings.TrimSpace(c.Reason)
	return nil
}

const (
	maxAcceptUnobservedPaths = 256
	maxAcceptUnobservedRunes = 512
)

func normalizeAcceptUnobservedPaths(raw []string) ([]string, error) {
	if len(raw) > maxAcceptUnobservedPaths {
		return nil, deskkit.Problem("Слишком много путей в accept_unobserved_paths (максимум 256)")
	}
	clean := make([]string, 0, len(raw))
	for _, item := range raw {
		p := strings.TrimSpace(strings.ReplaceAll(item, "\\", "/"))
		p = strings.TrimPrefix(p, "./")
		if p == "" || len([]rune(p)) > maxAcceptUnobservedRunes ||
			strings.HasPrefix(p, "/") || strings.Contains(p, "\x00") ||
			p == "." || p == ".." || strings.HasPrefix(p, "../") ||
			strings.Contains(p, "/../") || strings.HasSuffix(p, "/..") {
			return nil, deskkit.Problem("Укажите корректные относительные пути в accept_unobserved_paths")
		}
		clean = append(clean, p)
	}
	return clean, nil
}
