package harness

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/core/planning"
	"vernier/internal/desk/core/revision"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/events"
	"vernier/internal/desk/transaction"
)

// ChangeOptions configures Base.Change execution.
type ChangeOptions struct {
	Timeout          time.Duration
	PublishEvent     bool
	BeforeTx         func(ctx context.Context, c transaction.Command) (func(), error)
	AfterTx          func(ctx context.Context, res *transaction.Result)
	ReturnMergeExtra func(ctx context.Context, q *dbgen.Queries, repo, sha string) []string
}

// EventKindForAction maps a Desk command action to its SSE event kind.
func EventKindForAction(act string) string {
	switch act {
	case "receive", "ask", "critical", "note", "request_sync":
		return "mail"
	case "answer", "take", "link", "dismiss", "decide_critical", "decide", "approve", "return", "return_merge", "plan", "submit":
		return "decision"
	case "verify":
		return "git"
	default:
		return "revision"
	}
}

// Change executes a Desk command inside a serializable/revision-locked transaction.
func (b *Base) Change(ctx context.Context, txSvc *transaction.Services, c transaction.Command, opts ChangeOptions) (transaction.Result, error) {
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 12 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if opts.BeforeTx != nil {
		unlock, err := opts.BeforeTx(ctx, c)
		if err != nil {
			return transaction.Result{}, err
		}
		if unlock != nil {
			defer unlock()
		}
	}

	snap := b.snapshot()
	perTask := revision.PerTask(c)
	var preflight *transaction.ActionPreflight
	if perTask && (c.Action == "start" || c.Action == "submit") {
		var err error
		preflight, err = preflightActionWithRevFloor(ctx, snap.db, txSvc, c)
		if err != nil {
			return transaction.Result{}, err
		}
		ctx = transaction.WithActionPreflight(ctx, preflight)
	}

	var preLockTasks []string
	if !perTask {
		preLockTasks = ResolvePreLockTaskIDs(ctx, snap.db, txSvc, c, opts.ReturnMergeExtra)
	}

	var (
		result  transaction.Result
		nextRev int64
	)
	err := pgx.BeginFunc(ctx, snap.db, func(tx pgx.Tx) error {
		repo := snap.project
		if repo == "" && preflight != nil {
			repo = preflight.Repository()
		}
		locked, err := revision.Acquire(ctx, tx, c, preLockTasks, repo)
		if err != nil {
			return err
		}
		var changedTasks []string
		result.Task, err = txSvc.NewWork(ctx, tx).Apply(c, &result, &changedTasks)
		if err != nil {
			return err
		}
		nextRev, err = locked.Advance(ctx, result.Task, changedTasks)
		return err
	})
	if err == nil {
		result.Rev = nextRev
		if opts.AfterTx != nil {
			opts.AfterTx(ctx, &result)
		}
		if opts.PublishEvent {
			b.Hub().Publish(events.StreamEvent{
				Rev:     nextRev,
				Kind:    EventKindForAction(c.Action),
				Task:    result.Task,
				Letter:  result.Letter,
				Request: result.Request,
				Private: result.Private,
			})
		}
	}
	return result, err
}

func preflightActionWithRevFloor(ctx context.Context, db *pgxpool.Pool, txSvc *transaction.Services, c transaction.Command) (*transaction.ActionPreflight, error) {
	pf, err := txSvc.PreflightAction(ctx, c)
	if err == nil || !errors.Is(err, deskkit.Stale) || c.Rev < 1 {
		return pf, err
	}
	q := dbgen.New(db)
	if err := revision.CheckSnapshot(ctx, q, c); err != nil {
		return nil, err
	}
	switch c.Action {
	case "start":
		return txSvc.PreflightStart(ctx, q, c)
	case "submit":
		return txSvc.PreflightSubmit(ctx, q, c)
	default:
		return nil, nil
	}
}

// ResolvePreLockTaskIDs resolves sorted UUIDs of tasks touched by a non-per-task command.
func ResolvePreLockTaskIDs(
	ctx context.Context,
	db *pgxpool.Pool,
	txSvc *transaction.Services,
	c transaction.Command,
	returnMergeExtra func(ctx context.Context, q *dbgen.Queries, repo, sha string) []string,
) []string {
	seen := make(map[string]struct{})
	var ids []string
	add := func(id string) {
		id = strings.TrimSpace(id)
		if !deskkit.IsUUID(id) {
			return
		}
		if _, dup := seen[id]; !dup {
			seen[id] = struct{}{}
			ids = append(ids, id)
		}
	}
	q := dbgen.New(db)
	addRef := func(ref string) {
		ref = strings.TrimSpace(ref)
		if deskkit.IsUUID(ref) {
			add(ref)
			return
		}
		upper := strings.ToUpper(ref)
		if planning.IsTask(upper) {
			if num, err := strconv.Atoi(strings.TrimPrefix(upper, "VRN-")); err == nil && num > 0 {
				n32 := int32(num)
				if id, err := q.SubmitGetTaskIDByNumber(ctx, &n32); err == nil {
					add(id)
				}
			}
		}
	}
	addRef(c.Task)
	switch c.Action {
	case "approve", "return":
		if c.ID > 0 {
			if id, err := q.SubmitGetInboxTaskID(ctx, c.ID); err == nil {
				add(id)
			}
		}
	case "answer", "link", "dismiss":
		if c.ID > 0 {
			if id, err := q.GetMessageTaskID(ctx, c.ID); err == nil {
				add(id)
			}
		}
	case "close_task":
		addRef(c.Task)
	case "decide":
		if txSvc != nil {
			for _, id := range txSvc.ResolveBatchDecisionTaskIDs(ctx, c.Decisions) {
				add(id)
			}
		}
	case "request_sync":
		for _, ref := range c.Tasks {
			addRef(ref)
		}
		for _, item := range c.SyncItems {
			for _, ref := range item.Tasks {
				addRef(ref)
			}
		}
	case "receive":
		if c.ID > 0 {
			if parent, err := q.SubmitGetReplyParent(ctx, c.ID); err == nil {
				add(parent.TaskID)
			}
		} else if len(ids) == 0 && !transaction.DiscoveredFromLine.MatchString(c.Body) {
			if id := LookupSingleTicketTaskID(ctx, q, c.Title, c.Body); id != "" {
				add(id)
			}
		}
	case "return_merge":
		if c.ID > 0 {
			if rows, err := q.RecheckListApprovedReviewRequests(ctx, []int64{c.ID}); err == nil {
				for _, row := range rows {
					add(row.TaskID)
				}
			}
		}
		if len(ids) == 0 && returnMergeExtra != nil && strings.TrimSpace(c.SHA) != "" {
			for _, id := range returnMergeExtra(ctx, q, c.Repo, c.SHA) {
				add(id)
			}
		}
	}
	slices.Sort(ids)
	return ids
}

// LookupSingleTicketTaskID extracts a unique VRN-N task UUID referenced in title/body.
func LookupSingleTicketTaskID(ctx context.Context, q *dbgen.Queries, title, body string) string {
	text := body
	if start := transaction.QuoteStart.FindStringIndex(text); start != nil {
		text = text[:start[0]]
	}
	found := transaction.Ticket.FindAllStringSubmatch(title+" "+text, -1)
	if len(found) == 0 {
		return ""
	}
	num, _ := strconv.Atoi(found[0][1])
	for _, f := range found {
		if f[1] != found[0][1] {
			return ""
		}
	}
	if num <= 0 {
		return ""
	}
	n32 := int32(num)
	id, err := q.SubmitGetTaskIDByNumber(ctx, &n32)
	if err != nil {
		return ""
	}
	return id
}
