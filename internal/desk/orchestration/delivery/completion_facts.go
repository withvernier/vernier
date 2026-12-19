package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"vernier/internal/desk/completion"
)

const (
	CodeFactPending       = completion.CodeFactPending
	CodeFactIncluded      = completion.CodeFactIncluded
	SpecFactNotApplicable = completion.SpecFactNotApplicable
	SpecFactPending       = completion.SpecFactPending
	SpecFactPublished     = completion.SpecFactPublished
	SpecFactNeedsUpdate   = completion.SpecFactNeedsUpdate
	SpecFactUnknown       = completion.SpecFactUnknown
	SearchFactPending     = completion.SearchFactPending
	SearchFactFresh       = completion.SearchFactFresh
	SearchFactLagging     = completion.SearchFactLagging
	SearchFactFailed      = completion.SearchFactFailed
)

// ErrPublicationOutcomeUnknown is returned when automatic retry is blocked
// because the previous publication outcome is unknown.
var ErrPublicationOutcomeUnknown = errors.New("исход предыдущей публикации неизвестен; автоматический повтор запрещён")

type CodeCompletionFact = completion.CodeCompletionFact
type SpecPublicationFact = completion.SpecPublicationFact
type SearchIndexFact = completion.SearchIndexFact
type TaskCompletionFacts = completion.TaskCompletionFacts

func BuildCodeCompletionFact(reviewedSHA, targetBranch, observedHead string, ancestor bool, verifiedAt *time.Time) CodeCompletionFact {
	return completion.BuildCodeCompletionFact(reviewedSHA, targetBranch, observedHead, ancestor, verifiedAt)
}

func NormalizeSpecPublicationFact(fact SpecPublicationFact) SpecPublicationFact {
	return completion.NormalizeSpecPublicationFact(fact)
}

func ComputeSearchIndexFact(repo, branch, targetSHA, indexedSHA string, lastErr error, checkedAt *time.Time) SearchIndexFact {
	return completion.ComputeSearchIndexFact(repo, branch, targetSHA, indexedSHA, lastErr, checkedAt)
}

func BuildTaskCompletionFacts(taskID, taskKey, acceptanceVerdict string, code CodeCompletionFact, spec SpecPublicationFact, search SearchIndexFact) TaskCompletionFacts {
	return completion.BuildTaskCompletionFacts(taskID, taskKey, acceptanceVerdict, code, spec, search)
}

func specRevisionLabel(change string, planID int64) string {
	change = strings.TrimSpace(change)
	switch {
	case change != "" && planID > 0:
		return fmt.Sprintf("%s@plan-%d", change, planID)
	case change != "":
		return change
	case planID > 0:
		return fmt.Sprintf("plan-%d", planID)
	default:
		return ""
	}
}

type CompletionFactsStore = completion.Store

func (a *Service) CompletionStore() *CompletionFactsStore {
	if a == nil {
		return completion.NewStore()
	}
	if store := a.Facts.Load(); store != nil {
		return store
	}
	store := completion.NewStore()
	if a.Facts.CompareAndSwap(nil, store) {
		return store
	}
	return a.Facts.Load()
}

type completionFactsStateSnapshot struct {
	Tasks []CompletionFactsTaskRow `json:"tasks"`
}

type CompletionFactsTaskRow struct {
	ID      string                      `json:"id"`
	Number  int                         `json:"number"`
	Repo    string                      `json:"repo"`
	Branch  string                      `json:"branch"`
	State   string                      `json:"state"`
	Plan    int64                       `json:"plan"`
	Request int64                       `json:"request"`
	Verdict string                      `json:"verdict"`
	Parts   []CompletionFactsPartRow    `json:"parts"`
	History []completionFactsHistoryRow `json:"history"`
}

type CompletionFactsPartRow struct {
	Key     string            `json:"key"`
	State   string            `json:"state"`
	Request int64             `json:"request"`
	Commits map[string]string `json:"commits"`
}

type completionFactsHistoryRow struct {
	ID          int64  `json:"id"`
	Plan        int64  `json:"plan"`
	Key         string `json:"key"`
	Decision    string `json:"decision"`
	Proof       string `json:"proof"`
	Publication *struct {
		Issue   string `json:"issue"`
		Body    string `json:"body"`
		Server  string `json:"server"`
		Status  string `json:"status"`
		Comment string `json:"comment"`
	} `json:"publication"`
	OpenSpec *struct {
		Change string `json:"change"`
	} `json:"openspec"`
}

// CompletionFacts computes the three independent completion facts for every task
// in the current desk state snapshot, keyed by task ID.
func (a *Service) CompletionFacts(ctx context.Context) (map[string]TaskCompletionFacts, error) {
	if a == nil || a.DB == nil {
		return map[string]TaskCompletionFacts{}, nil
	}
	var raw json.RawMessage
	if err := a.DB.QueryRow(ctx, a.StateQuery).Scan(&raw); err != nil {
		return nil, err
	}
	return a.computeCompletionFactsFromState(ctx, raw)
}

// TaskCompletionFacts returns the three independent completion facts for a single
// task identified by its UUID or VRN-N key.
func (a *Service) TaskCompletionFacts(ctx context.Context, taskIDOrKey string) (TaskCompletionFacts, bool, error) {
	ref := strings.TrimSpace(taskIDOrKey)
	if ref == "" {
		return TaskCompletionFacts{}, false, nil
	}
	all, err := a.CompletionFacts(ctx)
	if err != nil {
		return TaskCompletionFacts{}, false, err
	}
	if fact, ok := all[ref]; ok {
		return fact, true, nil
	}
	for _, fact := range all {
		if strings.EqualFold(fact.TaskKey, ref) {
			return fact, true, nil
		}
	}
	return TaskCompletionFacts{}, false, nil
}

func (a *Service) computeCompletionFactsFromState(ctx context.Context, raw json.RawMessage) (map[string]TaskCompletionFacts, error) {
	var snap completionFactsStateSnapshot
	if len(raw) == 0 {
		return map[string]TaskCompletionFacts{}, nil
	}
	if err := json.Unmarshal(raw, &snap); err != nil {
		return nil, err
	}
	searchCache := map[string]SearchIndexFact{}
	out := make(map[string]TaskCompletionFacts, len(snap.Tasks))
	for _, task := range snap.Tasks {
		key := completion.SearchRepoBranchKey(task.Repo, task.Branch)
		searchFact, cached := searchCache[key]
		if !cached {
			searchFact = a.ResolveSearchFact(ctx, task.Repo, task.Branch)
			searchCache[key] = searchFact
		}
		out[task.ID] = a.DeriveTaskCompletionFacts(task, searchFact)
	}
	return out, nil
}

func (a *Service) DeriveTaskCompletionFacts(task CompletionFactsTaskRow, searchFact SearchIndexFact) TaskCompletionFacts {
	store := a.CompletionStore()
	taskKey := fmt.Sprintf("VRN-%d", task.Number)
	reviewedSHA, partReqID, partDecision := latestTaskSubmission(task)
	targetBranch := strings.TrimSpace(task.Branch)
	if targetBranch == "" {
		targetBranch = a.BaseBranch()
	}
	codeFact := deriveCodeFact(store, task, targetBranch, taskKey, reviewedSHA, partReqID)
	specFact := deriveSpecFact(store, task, taskKey, reviewedSHA, partReqID)
	acceptanceVerdict := partDecision
	if acceptanceVerdict == "" && (task.State == "merge_due" || task.State == "evidence_complete") {
		acceptanceVerdict = "approve"
	}
	return BuildTaskCompletionFacts(task.ID, taskKey, acceptanceVerdict, codeFact, specFact, searchFact)
}

func latestTaskSubmission(task CompletionFactsTaskRow) (reviewedSHA string, requestID int64, decision string) {
	for _, part := range task.Parts {
		if part.Request > requestID {
			requestID = part.Request
			if sha := strings.TrimSpace(part.Commits[task.Repo]); sha != "" {
				reviewedSHA = sha
			}
			switch part.State {
			case "accepted":
				decision = "approve"
			case "returned":
				decision = "return"
			}
		}
	}
	for _, h := range task.History {
		if h.Key != "" && (requestID == 0 || h.ID == requestID) {
			if requestID == 0 {
				requestID = h.ID
			}
			if h.Decision != "" {
				decision = h.Decision
			}
			break
		}
	}
	return reviewedSHA, requestID, decision
}

func deriveCodeFact(store *CompletionFactsStore, task CompletionFactsTaskRow, targetBranch, taskKey, reviewedSHA string, partReqID int64) CodeCompletionFact {
	var proofHead string
	for _, h := range task.History {
		if h.Key != "" && h.Proof != "" && (partReqID == 0 || h.ID == partReqID) {
			proofHead = h.Proof
			break
		}
	}
	stored, hasStored := store.GetCodeFactForBranch(taskKey, targetBranch, reviewedSHA)
	if proofHead != "" {
		var verifiedAt *time.Time
		if hasStored {
			verifiedAt = stored.VerifiedAt
		}
		return BuildCodeCompletionFact(reviewedSHA, targetBranch, proofHead, true, verifiedAt)
	}
	if hasStored && stored.AncestorOfTarget {
		return stored
	}
	return BuildCodeCompletionFact(reviewedSHA, targetBranch, "", false, nil)
}
