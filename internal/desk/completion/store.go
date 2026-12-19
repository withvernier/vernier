package completion

import (
	"strings"
	"sync"
	"time"
)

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

// Store indexes completion facts for one Desk instance. Use NewStore to
// initialize it. Neither the store nor its records retain application objects.
type Store struct {
	mu            sync.RWMutex
	codeBySHA     map[branchSHAKey]CodeCompletionFact
	codeByTask    map[string]CodeCompletionFact
	specByRequest map[int64]SpecPublicationFact
	specByTask    map[string]SpecPublicationFact
	specBySHA     map[string]SpecPublicationFact
	searchByRepo  map[string]SearchIndexFact
}

func NewStore() *Store {
	return &Store{
		codeBySHA:     map[branchSHAKey]CodeCompletionFact{},
		codeByTask:    map[string]CodeCompletionFact{},
		specByRequest: map[int64]SpecPublicationFact{},
		specByTask:    map[string]SpecPublicationFact{},
		specBySHA:     map[string]SpecPublicationFact{},
		searchByRepo:  map[string]SearchIndexFact{},
	}
}

func SearchRepoBranchKey(repo, branch string) string {
	return strings.TrimSpace(repo) + "\x00" + strings.TrimSpace(branch)
}

func (s *Store) RecordCodeFact(taskKey string, fact CodeCompletionFact) {
	fact.VerifiedAt = cloneTimePtr(fact.VerifiedAt)
	s.mu.Lock()
	defer s.mu.Unlock()
	if fact.ReviewedSHA != "" {
		s.codeBySHA[makeBranchSHAKey(fact.TargetBranch, fact.ReviewedSHA)] = fact
	}
	if key := strings.TrimSpace(taskKey); key != "" {
		s.codeByTask[key] = fact
	}
}

func (s *Store) GetCodeFactForBranch(taskKey, branch, reviewedSHA string) (CodeCompletionFact, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	normKey := makeBranchSHAKey(branch, reviewedSHA)
	if normKey.sha != "" {
		if fact, ok := s.codeBySHA[normKey]; ok {
			fact.VerifiedAt = cloneTimePtr(fact.VerifiedAt)
			return fact, true
		}
	}
	if key := strings.TrimSpace(taskKey); key != "" {
		if fact, ok := s.codeByTask[key]; ok {
			factBranch := strings.TrimPrefix(strings.TrimSpace(fact.TargetBranch), "refs/heads/")
			if normKey.branch == "" || factBranch == "" || factBranch == normKey.branch {
				fact.VerifiedAt = cloneTimePtr(fact.VerifiedAt)
				return fact, true
			}
		}
	}
	return CodeCompletionFact{}, false
}

func (s *Store) RecordSpecFact(taskKey string, requestID int64, reviewedSHA string, fact SpecPublicationFact) {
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

func (s *Store) GetSpecFact(taskKey string, requestID int64, reviewedSHA string) (SpecPublicationFact, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if requestID > 0 {
		if fact, ok := s.specByRequest[requestID]; ok {
			fact.UpdatedAt = cloneTimePtr(fact.UpdatedAt)
			return fact, true
		}
	}
	if key := strings.TrimSpace(taskKey); key != "" {
		if fact, ok := s.specByTask[key]; ok {
			fact.UpdatedAt = cloneTimePtr(fact.UpdatedAt)
			return fact, true
		}
	}
	if sha := strings.TrimSpace(reviewedSHA); sha != "" {
		if fact, ok := s.specBySHA[sha]; ok {
			fact.UpdatedAt = cloneTimePtr(fact.UpdatedAt)
			return fact, true
		}
	}
	return SpecPublicationFact{}, false
}

func (s *Store) RecordSearchFact(repo, branch, targetSHA, indexedSHA string, lastErr error, preservePrev bool, checkedAt time.Time) SearchIndexFact {
	key := SearchRepoBranchKey(repo, branch)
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
	fact.CheckedAt = cloneTimePtr(fact.CheckedAt)
	return fact
}

func (s *Store) GetSearchFact(repo, branch string) (SearchIndexFact, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	fact, ok := s.searchByRepo[SearchRepoBranchKey(repo, branch)]
	fact.CheckedAt = cloneTimePtr(fact.CheckedAt)
	return fact, ok
}

func (s *Store) PrevIndexedSHA(repo, branch string) string {
	fact, ok := s.GetSearchFact(repo, branch)
	if !ok {
		return ""
	}
	return fact.IndexedSHA
}
