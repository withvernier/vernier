package desk

import (
	"context"
	_ "embed"
	"time"

	"vernier/internal/desk/completion"
	"vernier/internal/desk/orchestration/delivery"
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
var ErrPublicationOutcomeUnknown = delivery.ErrPublicationOutcomeUnknown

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

type SpecPublicationTarget = delivery.SpecPublicationTarget
type SpecPublisher = delivery.SpecPublisher

func deliveryFor(a *App) *delivery.Service {
	if a == nil {
		return nil
	}
	return &delivery.Service{DB: a.db, Project: a.project, Repos: a.repos, Jira: a.jira, StateQuery: stateQuery, Facts: &a.facts, NewWork: a.transactions().NewWork, Publish: a.stream.Publish, BaseBranch: branchesFor(a).BaseBranch,
		ResolveSearchFact: func(ctx context.Context, repo, branch string) SearchIndexFact {
			return a.mergeService().ResolveSearchFactForRepo(ctx, repo, branch)
		}}
}
func (a *App) CompletionFacts(ctx context.Context) (map[string]TaskCompletionFacts, error) {
	return deliveryFor(a).CompletionFacts(ctx)
}
func (a *App) TaskCompletionFacts(ctx context.Context, taskIDOrKey string) (TaskCompletionFacts, bool, error) {
	return deliveryFor(a).TaskCompletionFacts(ctx, taskIDOrKey)
}
func (a *App) PublishSpecRevision(ctx context.Context, target SpecPublicationTarget, publish SpecPublisher) (SpecPublicationFact, error) {
	return deliveryFor(a).PublishSpecRevision(ctx, target, publish)
}
func (a *App) ResolveUnknownPublication(taskKey string, requestID int64, reviewedSHA, change, revision, publishedSHA string) SpecPublicationFact {
	return deliveryFor(a).ResolveUnknownPublication(taskKey, requestID, reviewedSHA, change, revision, publishedSHA)
}
