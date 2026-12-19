// Package completion keeps code inclusion, specification publication and search
// freshness independent of one another and of the Desk application lifecycle.
package completion

import (
	"errors"
	"strings"
	"time"
)

const (
	CodeFactPending  = "pending"
	CodeFactIncluded = "included"

	SpecFactNotApplicable = "not_applicable"
	SpecFactPending       = "pending"
	SpecFactPublished     = "published"
	SpecFactNeedsUpdate   = "needs_update"
	SpecFactUnknown       = "unknown"

	SearchFactPending = "pending"
	SearchFactFresh   = "fresh"
	SearchFactLagging = "lagging"
	SearchFactFailed  = "failed"
)

// CodeCompletionFact records whether the accepted commit SHA is an ancestor of the target branch.
// It is tracked independently from the acceptance verdict, spec publication, and search freshness.
type CodeCompletionFact struct {
	Status           string     `json:"status"`
	ReviewedSHA      string     `json:"reviewed_sha,omitempty"`
	TargetBranch     string     `json:"target_branch,omitempty"`
	ObservedHead     string     `json:"observed_head,omitempty"`
	AncestorOfTarget bool       `json:"ancestor_of_target"`
	VerifiedAt       *time.Time `json:"verified_at,omitempty"`
}

// SpecPublicationFact records the concrete published specification revision and SHA,
// or an unknown publication outcome that must not be retried automatically.
type SpecPublicationFact struct {
	Status       string     `json:"status"`
	Revision     string     `json:"revision,omitempty"`
	PublishedSHA string     `json:"published_sha,omitempty"`
	ReviewedSHA  string     `json:"reviewed_sha,omitempty"`
	Change       string     `json:"change,omitempty"`
	RequestID    int64      `json:"request_id,omitempty"`
	CommentID    string     `json:"comment_id,omitempty"`
	LetterID     int64      `json:"letter_id,omitempty"`
	CanAutoRetry bool       `json:"can_auto_retry"`
	LastError    string     `json:"last_error,omitempty"`
	UpdatedAt    *time.Time `json:"updated_at,omitempty"`
}

// AllowsAutoRetry reports whether an automatic retry is permitted for this publication fact.
// Unknown and already-published outcomes never allow automatic retry.
func (f SpecPublicationFact) AllowsAutoRetry() bool {
	if f.Status == SpecFactUnknown || f.Status == SpecFactPublished {
		return false
	}
	return f.CanAutoRetry
}

// SearchIndexFact compares the target branch SHA with the SHA actually present in the search index.
// Index lag or failure never revokes acceptance or the code inclusion fact.
type SearchIndexFact struct {
	Status     string     `json:"status"`
	Repo       string     `json:"repo,omitempty"`
	Branch     string     `json:"branch,omitempty"`
	TargetSHA  string     `json:"target_sha,omitempty"`
	IndexedSHA string     `json:"indexed_sha,omitempty"`
	Lagging    bool       `json:"lagging"`
	CanReindex bool       `json:"can_reindex"`
	LastError  string     `json:"last_error,omitempty"`
	CheckedAt  *time.Time `json:"checked_at,omitempty"`
}

// TaskCompletionFacts holds the three independent completion facts for a task card,
// stored and evaluated separately from the acceptance verdict.
type TaskCompletionFacts struct {
	TaskID            string              `json:"task_id,omitempty"`
	TaskKey           string              `json:"task_key,omitempty"`
	AcceptanceVerdict string              `json:"acceptance_verdict,omitempty"`
	AcceptanceValid   bool                `json:"acceptance_valid"`
	Code              CodeCompletionFact  `json:"code"`
	Spec              SpecPublicationFact `json:"spec"`
	Search            SearchIndexFact     `json:"search"`
}

// BuildCodeCompletionFact constructs a normalized code inclusion fact.
func BuildCodeCompletionFact(reviewedSHA, targetBranch, observedHead string, ancestor bool, verifiedAt *time.Time) CodeCompletionFact {
	reviewedSHA = strings.TrimSpace(reviewedSHA)
	targetBranch = strings.TrimSpace(targetBranch)
	observedHead = strings.TrimSpace(observedHead)
	included := ancestor && reviewedSHA != "" && observedHead != ""
	status := CodeFactPending
	if included {
		status = CodeFactIncluded
	}
	return CodeCompletionFact{
		Status:           status,
		ReviewedSHA:      reviewedSHA,
		TargetBranch:     targetBranch,
		ObservedHead:     observedHead,
		AncestorOfTarget: included,
		VerifiedAt:       cloneTimePtr(verifiedAt),
	}
}

// NormalizeSpecPublicationFact enforces publication invariants, including never
// allowing automatic retry when the outcome is unknown or already published.
func NormalizeSpecPublicationFact(fact SpecPublicationFact) SpecPublicationFact {
	fact.Status = strings.TrimSpace(fact.Status)
	if fact.Status == "" {
		fact.Status = SpecFactNotApplicable
	}
	fact.Revision = strings.TrimSpace(fact.Revision)
	fact.PublishedSHA = strings.TrimSpace(fact.PublishedSHA)
	fact.ReviewedSHA = strings.TrimSpace(fact.ReviewedSHA)
	fact.Change = strings.TrimSpace(fact.Change)
	fact.CommentID = strings.TrimSpace(fact.CommentID)
	fact.LastError = strings.TrimSpace(fact.LastError)
	if fact.Status == SpecFactUnknown || fact.Status == SpecFactPublished {
		fact.CanAutoRetry = false
	}
	fact.UpdatedAt = cloneTimePtr(fact.UpdatedAt)
	return fact
}

// ComputeSearchIndexFact derives search freshness from the target SHA and the
// SHA actually stored in the search index.
func ComputeSearchIndexFact(repo, branch, targetSHA, indexedSHA string, lastErr error, checkedAt *time.Time) SearchIndexFact {
	repo = strings.TrimSpace(repo)
	branch = strings.TrimSpace(branch)
	targetSHA = strings.TrimSpace(targetSHA)
	indexedSHA = strings.TrimSpace(indexedSHA)

	fact := SearchIndexFact{
		Status:     SearchFactPending,
		Repo:       repo,
		Branch:     branch,
		TargetSHA:  targetSHA,
		IndexedSHA: indexedSHA,
		CheckedAt:  cloneTimePtr(checkedAt),
	}
	if lastErr != nil {
		fact.LastError = strings.TrimSpace(lastErr.Error())
	}
	if targetSHA == "" {
		if lastErr != nil {
			fact.Status = SearchFactFailed
			fact.CanReindex = true
		}
		return fact
	}
	if indexedSHA == targetSHA && lastErr == nil {
		fact.Status = SearchFactFresh
		fact.Lagging = false
		fact.CanReindex = false
		return fact
	}
	if indexedSHA != "" && indexedSHA != targetSHA {
		fact.Status = SearchFactLagging
		fact.Lagging = true
		fact.CanReindex = true
		return fact
	}
	if lastErr != nil {
		fact.Status = SearchFactFailed
		fact.Lagging = indexedSHA != targetSHA
		fact.CanReindex = true
		return fact
	}
	fact.Status = SearchFactPending
	fact.Lagging = true
	fact.CanReindex = true
	return fact
}

// BuildTaskCompletionFacts assembles all three independent facts while keeping
// acceptance validity decoupled from specification publication and search index lag.
func BuildTaskCompletionFacts(taskID, taskKey, acceptanceVerdict string, code CodeCompletionFact, spec SpecPublicationFact, search SearchIndexFact) TaskCompletionFacts {
	acceptanceVerdict = strings.TrimSpace(acceptanceVerdict)
	if code.Status == "" {
		code = BuildCodeCompletionFact(code.ReviewedSHA, code.TargetBranch, code.ObservedHead, code.AncestorOfTarget, code.VerifiedAt)
	}
	spec = NormalizeSpecPublicationFact(spec)
	if search.Status == "" {
		var err error
		if search.LastError != "" {
			err = errors.New(search.LastError)
		}
		search = ComputeSearchIndexFact(search.Repo, search.Branch, search.TargetSHA, search.IndexedSHA, err, search.CheckedAt)
	}
	return TaskCompletionFacts{
		TaskID:            strings.TrimSpace(taskID),
		TaskKey:           strings.TrimSpace(taskKey),
		AcceptanceVerdict: acceptanceVerdict,
		AcceptanceValid:   acceptanceVerdict == "approve" || code.AncestorOfTarget,
		Code:              code,
		Spec:              spec,
		Search:            search,
	}
}

func cloneTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	cp := t.UTC()
	return &cp
}
