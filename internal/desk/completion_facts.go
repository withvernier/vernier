package desk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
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

// ErrPublicationOutcomeUnknown is returned when automatic retry is blocked
// because the previous publication outcome is unknown.
var ErrPublicationOutcomeUnknown = errors.New("исход предыдущей публикации неизвестен; автоматический повтор запрещён")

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

type branchSHAKey struct {
	branch string
	sha    string
}

func makeBranchSHAKey(branch, sha string) branchSHAKey {
	return branchSHAKey{
		branch: strings.TrimPrefix(strings.TrimSpace(branch), "refs/heads/"),
		sha:    strings.TrimSpace(sha),
	}
}

type completionFactsStore struct {
	mu            sync.RWMutex
	codeBySHA     map[branchSHAKey]CodeCompletionFact
	codeByTask    map[string]CodeCompletionFact
	specByRequest map[int64]SpecPublicationFact
	specByTask    map[string]SpecPublicationFact
	specBySHA     map[string]SpecPublicationFact
	searchByRepo  map[string]SearchIndexFact
}

func newCompletionFactsStore() *completionFactsStore {
	return &completionFactsStore{
		codeBySHA:     map[branchSHAKey]CodeCompletionFact{},
		codeByTask:    map[string]CodeCompletionFact{},
		specByRequest: map[int64]SpecPublicationFact{},
		specByTask:    map[string]SpecPublicationFact{},
		specBySHA:     map[string]SpecPublicationFact{},
		searchByRepo:  map[string]SearchIndexFact{},
	}
}

var completionFactsRegistry struct {
	mu     sync.Mutex
	stores map[*App]*completionFactsStore
}

func (a *App) completionStore() *completionFactsStore {
	if a == nil {
		return newCompletionFactsStore()
	}
	completionFactsRegistry.mu.Lock()
	defer completionFactsRegistry.mu.Unlock()
	if completionFactsRegistry.stores == nil {
		completionFactsRegistry.stores = map[*App]*completionFactsStore{}
	}
	store, ok := completionFactsRegistry.stores[a]
	if !ok {
		store = newCompletionFactsStore()
		completionFactsRegistry.stores[a] = store
	}
	return store
}

func searchRepoBranchKey(repo, branch string) string {
	return strings.TrimSpace(repo) + "\x00" + strings.TrimSpace(branch)
}

func (s *completionFactsStore) recordCodeFact(taskKey string, fact CodeCompletionFact) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if fact.ReviewedSHA != "" {
		s.codeBySHA[makeBranchSHAKey(fact.TargetBranch, fact.ReviewedSHA)] = fact
	}
	if key := strings.TrimSpace(taskKey); key != "" {
		s.codeByTask[key] = fact
	}
}

func (s *completionFactsStore) getCodeFact(taskKey, reviewedSHA string) (CodeCompletionFact, bool) {
	return s.getCodeFactForBranch(taskKey, "", reviewedSHA)
}

func (s *completionFactsStore) getCodeFactForBranch(taskKey, branch, reviewedSHA string) (CodeCompletionFact, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	normKey := makeBranchSHAKey(branch, reviewedSHA)
	if normKey.sha != "" {
		if fact, ok := s.codeBySHA[normKey]; ok {
			return fact, true
		}
	}
	if key := strings.TrimSpace(taskKey); key != "" {
		if fact, ok := s.codeByTask[key]; ok {
			factBranch := strings.TrimPrefix(strings.TrimSpace(fact.TargetBranch), "refs/heads/")
			if normKey.branch == "" || factBranch == "" || factBranch == normKey.branch {
				return fact, true
			}
		}
	}
	return CodeCompletionFact{}, false
}

func (s *completionFactsStore) recordSpecFact(taskKey string, requestID int64, reviewedSHA string, fact SpecPublicationFact) {
	fact = NormalizeSpecPublicationFact(fact)
	if requestID > 0 && fact.RequestID == 0 {
		fact.RequestID = requestID
	}
	if reviewedSHA != "" && fact.ReviewedSHA == "" {
		fact.ReviewedSHA = strings.TrimSpace(reviewedSHA)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if fact.RequestID > 0 {
		s.specByRequest[fact.RequestID] = fact
	}
	if key := strings.TrimSpace(taskKey); key != "" {
		s.specByTask[key] = fact
	}
	if fact.ReviewedSHA != "" {
		s.specBySHA[fact.ReviewedSHA] = fact
	}
}

func (s *completionFactsStore) getSpecFact(taskKey string, requestID int64, reviewedSHA string) (SpecPublicationFact, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if requestID > 0 {
		if fact, ok := s.specByRequest[requestID]; ok {
			return fact, true
		}
	}
	if key := strings.TrimSpace(taskKey); key != "" {
		if fact, ok := s.specByTask[key]; ok {
			return fact, true
		}
	}
	if sha := strings.TrimSpace(reviewedSHA); sha != "" {
		if fact, ok := s.specBySHA[sha]; ok {
			return fact, true
		}
	}
	return SpecPublicationFact{}, false
}

func (s *completionFactsStore) recordSearchFact(repo, branch, targetSHA, indexedSHA string, lastErr error, preservePrev bool, checkedAt time.Time) SearchIndexFact {
	key := searchRepoBranchKey(repo, branch)
	s.mu.Lock()
	defer s.mu.Unlock()
	if preservePrev && strings.TrimSpace(indexedSHA) == "" {
		if prev, ok := s.searchByRepo[key]; ok && prev.IndexedSHA != "" {
			indexedSHA = prev.IndexedSHA
		}
	}
	ts := checkedAt.UTC()
	fact := ComputeSearchIndexFact(repo, branch, targetSHA, indexedSHA, lastErr, &ts)
	s.searchByRepo[key] = fact
	return fact
}

func (s *completionFactsStore) getSearchFact(repo, branch string) (SearchIndexFact, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	fact, ok := s.searchByRepo[searchRepoBranchKey(repo, branch)]
	return fact, ok
}

func (s *completionFactsStore) prevIndexedSHA(repo, branch string) string {
	fact, ok := s.getSearchFact(repo, branch)
	if !ok {
		return ""
	}
	return fact.IndexedSHA
}

type completionFactsStateSnapshot struct {
	Tasks []completionFactsTaskRow `json:"tasks"`
}

type completionFactsTaskRow struct {
	ID      string                      `json:"id"`
	Number  int                         `json:"number"`
	Repo    string                      `json:"repo"`
	Branch  string                      `json:"branch"`
	State   string                      `json:"state"`
	Plan    int64                       `json:"plan"`
	Request int64                       `json:"request"`
	Verdict string                      `json:"verdict"`
	Parts   []completionFactsPartRow    `json:"parts"`
	History []completionFactsHistoryRow `json:"history"`
}

type completionFactsPartRow struct {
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
func (a *App) CompletionFacts(ctx context.Context) (map[string]TaskCompletionFacts, error) {
	if a == nil || a.db == nil {
		return map[string]TaskCompletionFacts{}, nil
	}
	var raw json.RawMessage
	if err := a.db.QueryRow(ctx, stateQuery).Scan(&raw); err != nil {
		return nil, err
	}
	return a.computeCompletionFactsFromState(ctx, raw)
}

// TaskCompletionFacts returns the three independent completion facts for a single
// task identified by its UUID or VRN-N key.
func (a *App) TaskCompletionFacts(ctx context.Context, taskIDOrKey string) (TaskCompletionFacts, bool, error) {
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

func (a *App) computeCompletionFactsFromState(ctx context.Context, raw json.RawMessage) (map[string]TaskCompletionFacts, error) {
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
		key := searchRepoBranchKey(task.Repo, task.Branch)
		searchFact, cached := searchCache[key]
		if !cached {
			searchFact = a.resolveSearchFactForRepo(ctx, task.Repo, task.Branch)
			searchCache[key] = searchFact
		}
		out[task.ID] = a.deriveTaskCompletionFacts(task, searchFact)
	}
	return out, nil
}

func (a *App) deriveTaskCompletionFacts(task completionFactsTaskRow, searchFact SearchIndexFact) TaskCompletionFacts {
	store := a.completionStore()
	taskKey := fmt.Sprintf("VRN-%d", task.Number)
	reviewedSHA, partReqID, partDecision := latestTaskSubmission(task)
	targetBranch := strings.TrimSpace(task.Branch)
	if targetBranch == "" {
		targetBranch = a.baseBranch()
	}
	codeFact := deriveCodeFact(store, task, targetBranch, taskKey, reviewedSHA, partReqID)
	specFact := deriveSpecFact(store, task, taskKey, reviewedSHA, partReqID)
	acceptanceVerdict := partDecision
	if acceptanceVerdict == "" && (task.State == "merge_due" || task.State == "evidence_complete") {
		acceptanceVerdict = "approve"
	}
	return BuildTaskCompletionFacts(task.ID, taskKey, acceptanceVerdict, codeFact, specFact, searchFact)
}

func latestTaskSubmission(task completionFactsTaskRow) (reviewedSHA string, requestID int64, decision string) {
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

func deriveCodeFact(store *completionFactsStore, task completionFactsTaskRow, targetBranch, taskKey, reviewedSHA string, partReqID int64) CodeCompletionFact {
	var proofHead string
	for _, h := range task.History {
		if h.Key != "" && h.Proof != "" && (partReqID == 0 || h.ID == partReqID) {
			proofHead = h.Proof
			break
		}
	}
	stored, hasStored := store.getCodeFactForBranch(taskKey, targetBranch, reviewedSHA)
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
