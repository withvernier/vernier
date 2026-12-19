package completion

import (
	"errors"
	"testing"
	"time"
)

func TestStoreTimestampIsolation(t *testing.T) {
	store := NewStore()
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	timestamp := now
	store.RecordCodeFact("VRN-1", CodeCompletionFact{ReviewedSHA: "one", TargetBranch: "refs/heads/main", VerifiedAt: &timestamp})
	store.RecordSpecFact("VRN-1", 7, "one", SpecPublicationFact{Status: SpecFactUnknown, CanAutoRetry: true, UpdatedAt: &timestamp})
	search := store.RecordSearchFact("repo", "main", "one", "one", nil, false, timestamp)
	timestamp = time.Time{}
	*search.CheckedAt = time.Time{}
	for range 2 {
		code, ok := store.GetCodeFactForBranch("", "main", "one")
		if !ok || code.VerifiedAt == nil || !code.VerifiedAt.Equal(now) {
			t.Fatalf("code timestamp: %+v", code)
		}
		spec, ok := store.GetSpecFact("", 7, "")
		if !ok || spec.CanAutoRetry || spec.UpdatedAt == nil || !spec.UpdatedAt.Equal(now) {
			t.Fatalf("publication: %+v", spec)
		}
		idx, ok := store.GetSearchFact("repo", "main")
		if !ok || idx.CheckedAt == nil || !idx.CheckedAt.Equal(now) {
			t.Fatalf("index timestamp: %+v", idx)
		}
		*code.VerifiedAt = time.Time{}
		*spec.UpdatedAt = time.Time{}
		*idx.CheckedAt = time.Time{}
	}
}

func TestStoreKeepsBranchAndRequestScope(t *testing.T) {
	store := NewStore()
	store.RecordCodeFact("VRN-1", BuildCodeCompletionFact("one", "feature", "two", true, nil))
	if _, ok := store.GetCodeFactForBranch("VRN-1", "main", "one"); ok {
		t.Fatal("feature proof reused on main")
	}
	store.RecordSpecFact("VRN-1", 1, "one", SpecPublicationFact{Status: SpecFactUnknown})
	store.RecordSpecFact("VRN-1", 2, "two", SpecPublicationFact{Status: SpecFactPublished})
	if got, ok := store.GetSpecFact("VRN-1", 1, "two"); !ok || got.Status != SpecFactUnknown {
		t.Fatalf("request lost its publication status: %+v", got)
	}
	now := time.Now()
	store.RecordSearchFact("repo", "main", "one", "one", nil, false, now)
	lag := store.RecordSearchFact("repo", "main", "two", "", errors.New("offline"), true, now)
	if lag.IndexedSHA != "one" || lag.Status != SearchFactLagging || !lag.CanReindex {
		t.Fatalf("forgot last indexed commit: %+v", lag)
	}
	if got := store.PrevIndexedSHA("repo", "feature"); got != "" {
		t.Fatalf("leaked index from main: %q", got)
	}
}
