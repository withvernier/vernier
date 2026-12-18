package desk

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/jira"
)

// SpecPublicationTarget identifies the concrete specification revision and commit
// SHA to be published as an independent completion fact.
type SpecPublicationTarget struct {
	TaskKey     string
	RequestID   int64
	Change      string
	Revision    string
	ReviewedSHA string
}

// SpecPublisher executes the external specification publication and returns
// the concrete published commit/revision SHA on confirmed success.
type SpecPublisher func(ctx context.Context, target SpecPublicationTarget) (publishedSHA string, err error)

func (w work) attachComment(c Command, id int64) error {
	if w.app.jira == nil {
		return problem("Jira не подключена")
	}
	if err := jira.ValidateComment(c.Issue, c.JiraBody); err != nil {
		return problem(err.Error())
	}
	return dbgen.New(w.Tx).PubInsertJiraCommentDraft(w.Context, dbgen.PubInsertJiraCommentDraftParams{
		RequestID: id,
		Server:    w.app.jira.BaseURL(),
		Issue:     c.Issue,
		Body:      c.JiraBody,
	})
}

// A committed claim is never retried, even when the response was lost.
func (w work) claimComment(id int64) error {
	if w.app.jira == nil {
		return problem("Jira не подключена")
	}
	_, err := dbgen.New(w.Tx).PubClaimJiraComment(w.Context, dbgen.PubClaimJiraCommentParams{
		RequestID: id,
		Server:    w.app.jira.BaseURL(),
	})
	return err
}

func (a *App) publishComment(ctx context.Context, id int64) string {
	store := a.completionStore()
	if existing, ok := store.getSpecFact("", id, ""); ok {
		switch existing.Status {
		case SpecFactUnknown:
			// Never auto-retry once an earlier attempt produced an unknown outcome.
			return "unknown"
		case SpecFactPublished:
			return "sent"
		}
	}
	now := time.Now().UTC()
	recordUnknown := func(err error) string {
		msg := ""
		if err != nil {
			msg = err.Error()
		}
		ts := time.Now().UTC()
		store.recordSpecFact("", id, "", SpecPublicationFact{
			Status:       SpecFactUnknown,
			RequestID:    id,
			CanAutoRetry: false,
			LastError:    msg,
			UpdatedAt:    &ts,
		})
		return "unknown"
	}
	row, err := dbgen.New(a.db).PubGetClaimedJiraComment(ctx, dbgen.PubGetClaimedJiraCommentParams{
		RequestID: id,
		Server:    a.jira.BaseURL(),
	})
	if err != nil {
		return recordUnknown(err)
	}
	// Mark unknown before external side effect so concurrent or automatic retries are blocked.
	store.recordSpecFact("", id, "", SpecPublicationFact{
		Status:       SpecFactUnknown,
		RequestID:    id,
		CanAutoRetry: false,
		UpdatedAt:    &now,
	})
	key, err := a.jira.PostComment(ctx, row.Issue, row.Body)
	if err != nil {
		return recordUnknown(err)
	}
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	var nextRev int64
	err = pgx.BeginFunc(save, a.db, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		rev, e := q.BumpDeskRev(save)
		if e != nil {
			return e
		}
		nextRev = rev
		return q.PubMarkJiraCommentSent(save, dbgen.PubMarkJiraCommentSentParams{
			RequestID: id,
			CommentID: &key,
		})
	})
	if err != nil {
		return recordUnknown(err)
	}
	sentAt := time.Now().UTC()
	store.recordSpecFact("", id, "", SpecPublicationFact{
		Status:       SpecFactPublished,
		RequestID:    id,
		CommentID:    key,
		CanAutoRetry: false,
		UpdatedAt:    &sentAt,
	})
	a.publishEvent(StreamEvent{Rev: nextRev, Kind: "decision", Request: id})
	return "sent"
}

// PublishSpecRevision publishes a concrete specification revision and records
// the result as an independent completion fact. If a previous publication ended
// with an unknown outcome, automatic retry is refused without invoking publish.
func (a *App) PublishSpecRevision(ctx context.Context, target SpecPublicationTarget, publish SpecPublisher) (SpecPublicationFact, error) {
	if publish == nil {
		return SpecPublicationFact{}, errors.New("обработчик публикации спецификации не задан")
	}
	target.TaskKey = strings.TrimSpace(target.TaskKey)
	target.Change = strings.TrimSpace(target.Change)
	target.Revision = strings.TrimSpace(target.Revision)
	target.ReviewedSHA = strings.TrimSpace(target.ReviewedSHA)

	store := a.completionStore()
	if existing, ok := store.getSpecFact(target.TaskKey, target.RequestID, target.ReviewedSHA); ok {
		if existing.Status == SpecFactUnknown {
			return existing, ErrPublicationOutcomeUnknown
		}
		if existing.Status == SpecFactPublished && existing.Revision == target.Revision && existing.ReviewedSHA == target.ReviewedSHA {
			return existing, nil
		}
	}

	claimedAt := time.Now().UTC()
	unknownFact := NormalizeSpecPublicationFact(SpecPublicationFact{
		Status:       SpecFactUnknown,
		Revision:     target.Revision,
		ReviewedSHA:  target.ReviewedSHA,
		Change:       target.Change,
		RequestID:    target.RequestID,
		CanAutoRetry: false,
		UpdatedAt:    &claimedAt,
	})
	store.recordSpecFact(target.TaskKey, target.RequestID, target.ReviewedSHA, unknownFact)

	publishedSHA, err := publish(ctx, target)
	publishedSHA = strings.TrimSpace(publishedSHA)
	if err != nil || publishedSHA == "" {
		if err == nil {
			err = errors.New("публикация спецификации не вернула подтверждённый SHA")
		}
		failedAt := time.Now().UTC()
		unknownFact.LastError = err.Error()
		unknownFact.UpdatedAt = &failedAt
		unknownFact = NormalizeSpecPublicationFact(unknownFact)
		store.recordSpecFact(target.TaskKey, target.RequestID, target.ReviewedSHA, unknownFact)
		return unknownFact, err
	}

	doneAt := time.Now().UTC()
	publishedFact := NormalizeSpecPublicationFact(SpecPublicationFact{
		Status:       SpecFactPublished,
		Revision:     target.Revision,
		PublishedSHA: publishedSHA,
		ReviewedSHA:  target.ReviewedSHA,
		Change:       target.Change,
		RequestID:    target.RequestID,
		CanAutoRetry: false,
		UpdatedAt:    &doneAt,
	})
	store.recordSpecFact(target.TaskKey, target.RequestID, target.ReviewedSHA, publishedFact)
	return publishedFact, nil
}

// ResolveUnknownPublication records an explicit manual confirmation of a
// previously unknown publication outcome. It is never called automatically.
func (a *App) ResolveUnknownPublication(taskKey string, requestID int64, reviewedSHA, change, revision, publishedSHA string) SpecPublicationFact {
	now := time.Now().UTC()
	fact := NormalizeSpecPublicationFact(SpecPublicationFact{
		Status:       SpecFactPublished,
		Revision:     revision,
		PublishedSHA: publishedSHA,
		ReviewedSHA:  reviewedSHA,
		Change:       change,
		RequestID:    requestID,
		CanAutoRetry: false,
		UpdatedAt:    &now,
	})
	a.completionStore().recordSpecFact(taskKey, requestID, reviewedSHA, fact)
	return fact
}

func deriveSpecFact(store *completionFactsStore, task completionFactsTaskRow, taskKey, reviewedSHA string, partReqID int64) SpecPublicationFact {
	var (
		pubStatus   string
		pubComment  string
		pubReqID    int64
		pubPlan     int64
		pubProof    string
		specChange  string
		specPlanID  int64
		specPlanRev int64
	)
	for _, h := range task.History {
		if h.Publication != nil && pubStatus == "" {
			pubStatus = strings.TrimSpace(h.Publication.Status)
			pubComment = strings.TrimSpace(h.Publication.Comment)
			pubReqID = h.ID
			pubPlan = h.Plan
			pubProof = strings.TrimSpace(h.Proof)
		}
		if h.OpenSpec != nil && specChange == "" {
			specChange = strings.TrimSpace(h.OpenSpec.Change)
			specPlanID = h.ID
			specPlanRev = h.Plan
		}
	}
	lookupReqID := partReqID
	if pubReqID > 0 {
		lookupReqID = pubReqID
	} else if lookupReqID == 0 {
		lookupReqID = specPlanID
	}
	stored, hasStored := store.getSpecFact(taskKey, lookupReqID, reviewedSHA)
	if pubStatus == "unknown" || (hasStored && stored.Status == SpecFactUnknown) {
		fact := stored
		fact.Status = SpecFactUnknown
		fact.CanAutoRetry = false
		if fact.RequestID == 0 {
			fact.RequestID = lookupReqID
		}
		if fact.ReviewedSHA == "" {
			fact.ReviewedSHA = reviewedSHA
		}
		if fact.Change == "" {
			fact.Change = specChange
		}
		if fact.Revision == "" {
			fact.Revision = specRevisionLabel(specChange, max(pubPlan, specPlanRev))
		}
		return NormalizeSpecPublicationFact(fact)
	}
	if hasStored && (stored.Status == SpecFactPublished || stored.Status == SpecFactNeedsUpdate) {
		return NormalizeSpecPublicationFact(stored)
	}
	if pubStatus == "sent" {
		publishedSHA := reviewedSHA
		if publishedSHA == "" {
			publishedSHA = pubProof
		}
		return NormalizeSpecPublicationFact(SpecPublicationFact{
			Status:       SpecFactPublished,
			Revision:     specRevisionLabel(specChange, pubPlan),
			PublishedSHA: publishedSHA,
			ReviewedSHA:  reviewedSHA,
			Change:       specChange,
			RequestID:    pubReqID,
			CommentID:    pubComment,
			CanAutoRetry: false,
		})
	}
	if pubStatus == "draft" || specChange != "" {
		return NormalizeSpecPublicationFact(SpecPublicationFact{
			Status:       SpecFactPending,
			Revision:     specRevisionLabel(specChange, max(pubPlan, specPlanRev)),
			ReviewedSHA:  reviewedSHA,
			Change:       specChange,
			RequestID:    lookupReqID,
			CanAutoRetry: false,
		})
	}
	return NormalizeSpecPublicationFact(SpecPublicationFact{Status: SpecFactNotApplicable})
}
