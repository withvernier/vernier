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
	col := &preLockTaskCollector{
		ctx:  ctx,
		q:    dbgen.New(db),
		seen: make(map[string]struct{}),
	}
	col.addRef(c.Task)
	switch c.Action {
	case "approve", "return":
		col.addByID(c.ID, col.q.SubmitGetInboxTaskID)
	case "answer", "link", "dismiss":
		col.addByID(c.ID, col.q.GetMessageTaskID)
	case "close_task":
		col.addRef(c.Task)
	case "decide":
		if txSvc != nil {
			col.addAll(txSvc.ResolveBatchDecisionTaskIDs(ctx, c.Decisions))
		}
	case "request_sync":
		col.collectRequestSync(c)
	case "receive":
		col.collectReceive(c)
	case "return_merge":
		col.collectReturnMerge(c, returnMergeExtra)
	}
	slices.Sort(col.ids)
	return col.ids
}

type preLockTaskCollector struct {
	ctx  context.Context
	q    *dbgen.Queries
	seen map[string]struct{}
	ids  []string
}

func (p *preLockTaskCollector) add(id string) {
	id = strings.TrimSpace(id)
	if !deskkit.IsUUID(id) {
		return
	}
	if _, dup := p.seen[id]; dup {
		return
	}
	p.seen[id] = struct{}{}
	p.ids = append(p.ids, id)
}

func (p *preLockTaskCollector) addAll(ids []string) {
	for _, id := range ids {
		p.add(id)
	}
}

func (p *preLockTaskCollector) addRef(ref string) {
	ref = strings.TrimSpace(ref)
	if deskkit.IsUUID(ref) {
		p.add(ref)
		return
	}
	upper := strings.ToUpper(ref)
	if !planning.IsTask(upper) {
		return
	}
	num, err := strconv.Atoi(strings.TrimPrefix(upper, "VRN-"))
	if err != nil || num <= 0 {
		return
	}
	n32 := int32(num)
	if id, err := p.q.SubmitGetTaskIDByNumber(p.ctx, &n32); err == nil {
		p.add(id)
	}
}

func (p *preLockTaskCollector) addByID(id int64, lookup func(context.Context, int64) (string, error)) {
	if id <= 0 {
		return
	}
	if taskID, err := lookup(p.ctx, id); err == nil {
		p.add(taskID)
	}
}

func (p *preLockTaskCollector) collectRequestSync(c transaction.Command) {
	for _, ref := range c.Tasks {
		p.addRef(ref)
	}
	for _, item := range c.SyncItems {
		for _, ref := range item.Tasks {
			p.addRef(ref)
		}
	}
}

func (p *preLockTaskCollector) collectReceive(c transaction.Command) {
	if c.ID > 0 {
		if parent, err := p.q.SubmitGetReplyParent(p.ctx, c.ID); err == nil {
			p.add(parent.TaskID)
		}
		return
	}
	if len(p.ids) == 0 && !transaction.DiscoveredFromLine.MatchString(c.Body) {
		p.add(LookupSingleTicketTaskID(p.ctx, p.q, c.Title, c.Body))
	}
}

func (p *preLockTaskCollector) collectReturnMerge(
	c transaction.Command,
	returnMergeExtra func(ctx context.Context, q *dbgen.Queries, repo, sha string) []string,
) {
	if c.ID > 0 {
		if rows, err := p.q.RecheckListApprovedReviewRequests(p.ctx, []int64{c.ID}); err == nil {
			for _, row := range rows {
				p.add(row.TaskID)
			}
		}
	}
	if len(p.ids) == 0 && returnMergeExtra != nil && strings.TrimSpace(c.SHA) != "" {
		p.addAll(returnMergeExtra(p.ctx, p.q, c.Repo, c.SHA))
	}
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
