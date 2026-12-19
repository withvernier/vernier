package agentcli

import (
	"errors"
	"fmt"

	"vernier/internal/openspec"
)

type searchResolvedRef struct {
	URI      string `json:"uri,omitempty"`
	Path     string `json:"path,omitempty"`
	ADR      string `json:"adr,omitempty"`
	Branch   string `json:"branch"`
	SHA      string `json:"sha,omitempty"`
	Status   string `json:"status"`
	Verified bool   `json:"verified"`
	Reason   string `json:"reason,omitempty"`
}

type searchGitRef struct {
	Branch string              `json:"branch"`
	SHA    string              `json:"sha,omitempty"`
	Status string              `json:"status"`
	Reason string              `json:"reason,omitempty"`
	Refs   []searchResolvedRef `json:"refs"`
}

type searchResponse struct {
	Available      bool          `json:"available"`
	Status         string        `json:"status"`
	Scope          string        `json:"scope,omitempty"`
	RequestedScope string        `json:"requested_scope,omitempty"`
	Backend        string        `json:"backend,omitempty"`
	Mode           string        `json:"mode,omitempty"`
	Reason         string        `json:"reason,omitempty"`
	Limitation     string        `json:"limitation,omitempty"`
	FilteredOut    int           `json:"filtered_out,omitempty"`
	Truncated      int           `json:"truncated,omitempty"`
	Hits           []object      `json:"hits"`
	GitRef         *searchGitRef `json:"git_ref,omitempty"`
}

type state struct {
	BaseBranch     string `json:"base_branch,omitempty"`
	ActiveBranch   string `json:"active_branch,omitempty"`
	CheckoutBranch string `json:"checkout_branch,omitempty"`
	CheckoutDirty  bool   `json:"checkout_dirty,omitempty"`
	Merges         []object
	Unblocks       map[string]decisionUnblocks
	Project        string
	Repos          map[string]struct{ Path, Branch string }
	Data           struct {
		Rev     int64
		Tasks   []task
		Letters []letter
		Sources []source
	}
}

type source struct {
	ID        int64  `json:"id"`
	SourceID  string `json:"source_id,omitempty"`
	ObjectKey string `json:"object_key,omitempty"`
	Title     string `json:"title"`
	Revision  string `json:"revision"`
	Digest    string `json:"digest"`
	Body      string `json:"body"`
	Links     []struct {
		From     string `json:"from_node"`
		To       string `json:"to_node"`
		Relation string `json:"relation"`
		Locator  string `json:"locator"`
	} `json:"links,omitempty"`
}

type letterCriterion struct {
	Part           string `json:"part"`
	Plan           int64  `json:"plan"`
	PlanRequest    int64  `json:"plan_request"`
	Version        int64  `json:"version"`
	CurrentVersion int64  `json:"current_version"`
	CurrentPlan    int64  `json:"current_plan"`
	Status         string `json:"status"`
}

type letter struct {
	Critical                     *criticalLetter
	Criterion                    *letterCriterion
	Title, Body, Sender          string
	ID, Parent                   int64
	Private                      *bool
	Obsolete                     bool
	Task, Status, Thread, Answer string
	Options                      []string
	RecommendedOption            string           `json:"recommended_option,omitempty"`
	RecommendReason              string           `json:"recommend_reason,omitempty"`
	AnsweredBy                   string           `json:"answered_by,omitempty"`
	Impacts                      []questionImpact `json:"impacts,omitempty"`
}

type binding struct {
	ID     int64  `json:"id"`
	Plan   int64  `json:"plan"`
	Part   string `json:"part"`
	Root   string `json:"root"`
	Branch string `json:"branch"`
	Base   string `json:"base"`
	Holder string `json:"holder,omitempty"`
}

type handoff struct {
	ID        int64  `json:"id"`
	Run       int64  `json:"run"`
	Part      string `json:"part"`
	Plan      int64  `json:"plan"`
	From      string `json:"from"`
	To        string `json:"to"`
	Status    string `json:"status"`
	Summary   object `json:"summary,omitempty"`
	CreatedAt string `json:"created_at,omitempty"`
}

type task struct {
	Priority                                              string                          `json:"priority,omitempty"`
	MergeCheckWarnings                                    []openspec.PlanPreflightWarning `json:"merge_check_warnings,omitempty"`
	Runs                                                  []binding
	Handoffs                                              []handoff
	InputChecks                                           []inputCheck `json:"input_checks,omitempty"`
	ID, Title, Kind, Repo, Branch, Parent, State, Verdict string
	ClosedStatus                                          string `json:"closed_status,omitempty"`
	ClosedReason                                          string `json:"closed_reason,omitempty"`
	SupersededBy                                          string `json:"superseded_by,omitempty"`
	ClosedAt                                              string `json:"closed_at,omitempty"`
	Number, Plan, Request                                 int64
	UpdatedRev                                            int64 `json:"updated_rev"`
	Parts                                                 []part
	History                                               []review
}

type diffComment struct {
	ID         int64  `json:"id"`
	FilePath   string `json:"file_path"`
	LineNumber int    `json:"line_number"`
	LineKey    string `json:"line_key,omitempty"`
	CommitSHA  string `json:"commit_sha,omitempty"`
	Body       string `json:"body"`
	Author     string `json:"author,omitempty"`
	CreatedAt  string `json:"created_at,omitempty"`
}

type part struct {
	Critical       *criticalRef      `json:"critical,omitempty"`
	Key            string            `json:"key"`
	Paths          []string          `json:"paths,omitempty"`
	Depends        []string          `json:"depends,omitempty"`
	RequiredChecks []string          `json:"required_checks,omitempty"`
	Version        int64             `json:"version"`
	Text           string            `json:"text,omitempty"`
	Source         int64             `json:"source,omitempty"`
	State          string            `json:"state"`
	Request        int64             `json:"request,omitempty"`
	Body           string            `json:"body,omitempty"`
	Reason         string            `json:"reason,omitempty"`
	Commits        map[string]string `json:"commits,omitempty"`
	Due            []string          `json:"due,omitempty"`
	ChecksDue      []string          `json:"checks_due,omitempty"`
	Inputs         []inputVersion    `json:"inputs,omitempty"`
	InputCheck     *inputCheck       `json:"input_check,omitempty"`
	DiffComments   []diffComment     `json:"diff_comments,omitempty"`
}

type review struct {
	OpenSpec     *openspec.Bundle            `json:"openspec,omitempty"`
	Evidence     []openspec.ScenarioEvidence `json:"evidence,omitempty"`
	DiffComments []diffComment               `json:"diff_comments,omitempty"`
	Body         string                      `json:"body,omitempty"`
	Commits      map[string]string           `json:"commits,omitempty"`
	At           string                      `json:"at,omitempty"`
	When         string                      `json:"when,omitempty"`

	Checkout *struct {
		Run    int64  `json:"run"`
		Branch string `json:"branch"`
		Base   string `json:"base"`
		Holder string `json:"holder,omitempty"`
	} `json:"checkout,omitempty"`
	Spec  string `json:"spec,omitempty"`
	Files []struct {
		Name   string `json:"name"`
		Digest string `json:"digest"`
	} `json:"files,omitempty"`
	ID       int64  `json:"id"`
	Plan     int64  `json:"plan"`
	Key      string `json:"key,omitempty"`
	Ref      string `json:"ref"`
	Decision string `json:"decision,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Proof    string `json:"proof,omitempty"`
}

type object map[string]any

// Levels describe individual actions. They grant no authority over a task.
type participation map[string]string

func (t task) key() string { return fmt.Sprintf("VRN-%d", t.Number) }

func (t task) closed() bool {
	return t.State == "cancelled" || t.State == "superseded"
}

func (s state) lookup(key string) (task, error) {
	for _, t := range s.Data.Tasks {
		if t.key() == key {
			return t, nil
		}
	}
	return task{}, errors.New("задача не найдена")
}

func (t task) current(r review) bool {
	if r.Key == "" {
		return r.ID == t.Request && r.Plan == t.Plan
	}
	for _, p := range t.Parts {
		if p.Key == r.Key {
			if p.Request != r.ID || t.Verdict != "approve" {
				return false
			}
			// An unchanged criterion can retain a result from a previous plan.
			return r.Plan == t.Plan || (r.Plan < t.Plan && p.State == "accepted" && r.Decision == "approve")
		}
	}
	return false
}
