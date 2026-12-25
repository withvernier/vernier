package integration

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/tmaxmax/go-sse"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/merge"
	"vernier/internal/desk/pgops"
	"vernier/internal/gitcheck"
)

type Trigger struct {
	Reason string
	TaskID string
}

type mergePrewarmer struct {
	mu         sync.Mutex
	started    bool
	listening  bool
	closed     bool
	ctx        context.Context
	cancel     context.CancelFunc
	wakeup     chan struct{}
	pending    bool
	pendingReq Trigger
	running    bool
	workerDone chan struct{}
	listenDone chan struct{}
	completed  int64
	waiters    []chan struct{}
}

func (p *mergePrewarmer) ensureContextLocked() context.Context {
	if p.ctx == nil {
		p.ctx, p.cancel = context.WithCancel(context.Background())
	}
	return p.ctx
}

func (p *mergePrewarmer) close() {
	p.mu.Lock()
	p.closed = true
	p.pending = false
	cancel := p.cancel
	workerDone := p.workerDone
	listenDone := p.listenDone
	for _, ch := range p.waiters {
		close(ch)
	}
	p.waiters = nil
	p.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if listenDone != nil {
		<-listenDone
	}
	if workerDone != nil {
		<-workerDone
	}
}

// TriggerMergePrewarm enqueues an event-driven background pre-warm pass on the
// single serial worker bound to Service's lifecycle. It must ONLY be invoked after
// mutating approval/decision or merge events — never from read endpoints.
func (a *Service) TriggerMergePrewarm(reason, taskID string) {
	if a == nil || a.Project == "" || a.DB == nil {
		return
	}
	if _, ok := a.Repos[a.Project]; !ok {
		return
	}
	p := &a.Worker.prewarm
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	if !p.started {
		ctx := p.ensureContextLocked()
		p.started = true
		p.wakeup = make(chan struct{}, 1)
		p.workerDone = make(chan struct{})
		go a.runMergePrewarmWorker(ctx, p)
	}
	if !p.pending {
		p.pending = true
		p.pendingReq = Trigger{Reason: reason, TaskID: taskID}
	} else {
		if taskID == "" || p.pendingReq.TaskID != taskID {
			p.pendingReq.TaskID = ""
		}
		p.pendingReq.Reason = reason
	}
	wakeup := p.wakeup
	p.mu.Unlock()

	select {
	case wakeup <- struct{}{}:
	default:
	}
}

func (a *Service) runMergePrewarmWorker(ctx context.Context, p *mergePrewarmer) {
	defer close(p.workerDone)
	for {
		select {
		case <-ctx.Done():
			return
		case <-p.wakeup:
		}
		for {
			p.mu.Lock()
			if p.closed || !p.pending {
				p.mu.Unlock()
				break
			}
			req := p.pendingReq
			p.pending = false
			p.pendingReq = Trigger{}
			p.running = true
			p.mu.Unlock()

			a.RunMergePrewarmPass(ctx, req)

			p.mu.Lock()
			p.running = false
			p.completed++
			if !p.pending || p.closed {
				for _, ch := range p.waiters {
					close(ch)
				}
				p.waiters = nil
			}
			more := p.pending && !p.closed
			p.mu.Unlock()
			if !more || ctx.Err() != nil {
				break
			}
		}
	}
}

func (a *Service) RunMergePrewarmPass(ctx context.Context, req Trigger) {
	if ctx.Err() != nil || a.DB == nil || a.Project == "" {
		return
	}
	repo, ok := a.Repos[a.Project]
	if !ok {
		return
	}
	if !a.hasMergeDueWork(ctx, req.TaskID) {
		return
	}
	readCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	var data json.RawMessage
	err := a.DB.QueryRow(readCtx, a.StateQuery).Scan(&data)
	cancel()
	if err != nil || ctx.Err() != nil {
		pgops.LogNonFatalErr("merge_prewarm.read_state", err, context.Canceled)
		return
	}
	if req.TaskID != "" && !snapshotTaskInMergeDue(data, req.TaskID) {
		return
	}
	plans := a.Integrations(ctx, data)
	if len(plans) == 0 || ctx.Err() != nil {
		return
	}
	ready := make([]gitcheck.Integration, 0, len(plans))
	for _, plan := range plans {
		if plan.CanMerge && len(plan.Warnings) == 0 && plan.MergeBlocked == "" && len(plan.Conflicts) == 0 {
			ready = append(ready, plan)
		}
	}
	if len(ready) == 0 {
		return
	}
	rules, ruleErr := merge.ApprovedDerivedArtifactRules(repo)
	if ruleErr != nil {
		pgops.LogNonFatalErr("merge_prewarm.derived_rules", ruleErr, context.Canceled)
		return
	}
	for _, plan := range ready {
		if ctx.Err() != nil {
			return
		}
		targetRepo, ok := a.RepoForBranch(repo.Key, plan.Target)
		if !ok {
			continue
		}
		a.prewarmReadyPlan(ctx, targetRepo, plan, data, rules)
	}
	a.prewarmReadyBatches(ctx, repo, ready, data, rules)
}

func (a *Service) prewarmReadyPlan(
	ctx context.Context,
	targetRepo gitcheck.Repository,
	plan gitcheck.Integration,
	data json.RawMessage,
	rules []merge.DerivedArtifactRule,
) {
	transform := merge.DerivedTreeTransform(targetRepo, rules, a.Worker.commandTimeout())
	if plan.MergeMode == gitcheck.MergeModeThreeWay {
		suite, suiteErr := IntegrationSuite(ctx, targetRepo, plan, data)
		if suiteErr != nil {
			pgops.LogNonFatalErr("merge_prewarm.integration_suite", suiteErr, context.Canceled)
			return
		}
		_, checkErr := targetRepo.CheckIntegrationWithTransform(ctx, plan, suite.ID, transform, suite.RunCancelable(targetRepo))
		pgops.LogNonFatalErr("merge_prewarm.check_integration", checkErr, context.Canceled)
		return
	}
	if len(rules) > 0 && plan.SyncHead == "" {
		triggered, _, trigErr := merge.PlanTriggersDerivedRules(ctx, targetRepo, plan, rules)
		if trigErr != nil {
			pgops.LogNonFatalErr("merge_prewarm.check_derived_trigger", trigErr, context.Canceled)
			return
		}
		if triggered {
			suite, suiteErr := IntegrationSuite(ctx, targetRepo, plan, data)
			if suiteErr != nil {
				pgops.LogNonFatalErr("merge_prewarm.ff_integration_suite", suiteErr, context.Canceled)
				return
			}
			_, checkErr := targetRepo.CheckFastForwardWithTransform(ctx, plan, suite.ID, transform, suite.RunCancelable(targetRepo))
			pgops.LogNonFatalErr("merge_prewarm.check_fast_forward", checkErr, context.Canceled)
			return
		}
	}
	suite, suiteErr := IntegrationSuite(ctx, targetRepo, plan, data)
	if suiteErr != nil {
		pgops.LogNonFatalErr("merge_prewarm.ff_suite", suiteErr, context.Canceled)
		return
	}
	if len(suite.Commands) <= 1 {
		return
	}
	_, checkErr := suite.FastForwardProofCancelable(ctx, targetRepo, plan)
	pgops.LogNonFatalErr("merge_prewarm.ff_proof", checkErr, context.Canceled)
}

func (a *Service) prewarmReadyBatches(ctx context.Context, repo gitcheck.Repository, ready []gitcheck.Integration, data json.RawMessage, rules []merge.DerivedArtifactRule) {
	if ctx.Err() != nil || len(ready) < 2 {
		return
	}
	type batchKey [2]string
	order := make([]batchKey, 0, len(ready))
	groups := make(map[batchKey][]gitcheck.Integration)
	for _, plan := range ready {
		if !isValidHexSHA40(plan.TargetHead) {
			continue
		}
		key := batchKey{plan.Target, plan.TargetHead}
		if _, exists := groups[key]; !exists {
			order = append(order, key)
		}
		groups[key] = append(groups[key], plan)
	}
	for _, key := range order {
		if ctx.Err() != nil {
			return
		}
		sameTarget := deduplicateBatchPrewarmCandidates(groups[key])
		if len(sameTarget) < 2 {
			continue
		}
		targetBranch, targetHead := key[0], key[1]
		targetRepo, ok := a.RepoForBranch(repo.Key, targetBranch)
		if !ok {
			continue
		}
		// Reuse the dry-run compatibility result already populated during Integrations -> AnnotateBatchCompatibility.
		compat := targetRepo.CheckBatchCompatibilityDryRun(ctx, targetHead, sameTarget)
		if len(compat.Compatible) < 2 || ctx.Err() != nil {
			continue
		}
		batchSuite, suiteErr := BatchIntegrationSuite(ctx, targetRepo, targetHead, compat.Compatible, data)
		if suiteErr != nil {
			pgops.LogNonFatalErr("merge_prewarm.batch_integration_suite", suiteErr, context.Canceled)
			continue
		}
		transform := merge.DerivedTreeTransform(targetRepo, rules, a.Worker.commandTimeout())
		_, _, batchErr := checkBatchIntegrationWithCompat(
			ctx, targetRepo, targetHead, compat.Compatible, batchSuite.ID, transform, batchSuite.RunCancelable(targetRepo), &compat,
		)
		pgops.LogNonFatalErr("merge_prewarm.check_batch_integration", batchErr, context.Canceled)
	}
}

func deduplicateBatchPrewarmCandidates(plans []gitcheck.Integration) []gitcheck.Integration {
	const maxPrewarmBatchPlans = 24
	out := make([]gitcheck.Integration, 0, min(len(plans), maxPrewarmBatchPlans))
	seen := make(map[string]struct{}, len(plans))
	for _, p := range plans {
		if strings.TrimSpace(p.Source) == "" {
			continue
		}
		if _, dup := seen[p.Source]; dup {
			continue
		}
		seen[p.Source] = struct{}{}
		out = append(out, p)
		if len(out) >= maxPrewarmBatchPlans {
			break
		}
	}
	return out
}

func snapshotTaskInMergeDue(data json.RawMessage, taskID string) bool {
	var snap struct {
		Tasks []struct {
			ID    string `json:"id"`
			State string `json:"state"`
		} `json:"tasks"`
	}
	if json.Unmarshal(data, &snap) != nil {
		return false
	}
	for _, t := range snap.Tasks {
		if t.ID == taskID {
			return t.State == "merge_due"
		}
	}
	return false
}

type prewarmEventWriter struct {
	app       *Service
	readyOnce sync.Once
	ready     chan struct{}
}

func (a *Service) hasMergeDueWork(ctx context.Context, taskID string) bool {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return true
	}
	checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	items, err := dbgen.New(a.DB).WorkListMergeDueItems(checkCtx, taskID)
	cancel()
	if err != nil {
		pgops.LogNonFatalErr("merge_prewarm.check_merge_due", err, context.Canceled)
		return false
	}
	return len(items) > 0
}

// ShouldTriggerMergePrewarmEvent reports whether an SSE event can affect
// merge_due state (approve/decide/verify/git) and should wake the prewarmer.
func ShouldTriggerMergePrewarmEvent(ev deskkit.StreamEvent) bool {
	switch ev.Kind {
	case "decision":
		if ev.Letter > 0 || (ev.Task == "" && ev.Request > 0) {
			return false
		}
		return true
	case "git":
		return true
	default:
		return false
	}
}

func (w *prewarmEventWriter) Send(m *sse.Message) error {
	w.readyOnce.Do(func() { close(w.ready) })
	ev, ok := parseStreamEventMessage(m)
	if !ok {
		return nil
	}
	if ShouldTriggerMergePrewarmEvent(ev) {
		w.app.TriggerMergePrewarm(ev.Kind, ev.Task)
	}
	return nil
}

func (w *prewarmEventWriter) Flush() error { return nil }

func parseStreamEventMessage(m *sse.Message) (deskkit.StreamEvent, bool) {
	if m == nil || m.Type != sse.Type("update") {
		return deskkit.StreamEvent{}, false
	}
	var payload strings.Builder
	for line := range strings.SplitSeq(m.String(), "\n") {
		if after, ok := strings.CutPrefix(line, "data:"); ok {
			if payload.Len() > 0 {
				payload.WriteByte('\n')
			}
			payload.WriteString(strings.TrimPrefix(after, " "))
		}
	}
	if payload.Len() == 0 {
		return deskkit.StreamEvent{}, false
	}
	var ev deskkit.StreamEvent
	if err := json.Unmarshal([]byte(payload.String()), &ev); err != nil {
		return deskkit.StreamEvent{}, false
	}
	return ev, true
}

// EnsureMergePrewarmListener attaches one lifecycle-bound subscriber to Service's
// event broker so committed L3 approvals/decisions trigger background pre-warm
// strictly after transaction commit, without ever firing on read endpoints.
func (a *Service) EnsureMergePrewarmListener() {
	if a == nil || a.Project == "" || a.DB == nil {
		return
	}
	if _, ok := a.Repos[a.Project]; !ok {
		return
	}
	subscribe := a.OperatorSubscriber()
	if subscribe == nil {
		return
	}
	p := &a.Worker.prewarm
	p.mu.Lock()
	if p.closed || p.listening {
		p.mu.Unlock()
		return
	}
	ctx := p.ensureContextLocked()
	p.listening = true
	p.listenDone = make(chan struct{})
	listenDone := p.listenDone
	p.mu.Unlock()

	ready := make(chan struct{})
	writer := &prewarmEventWriter{app: a, ready: ready}
	go func() {
		defer close(listenDone)
		pgops.LogNonFatalErr("merge_prewarm.sse_subscribe", subscribe(ctx, writer), context.Canceled, sse.ErrProviderClosed)
	}()
	select {
	case <-ready:
	case <-ctx.Done():
	case <-time.After(150 * time.Millisecond):
	}
}

// WaitMergePrewarmIdle blocks until any pending or running pre-warm pass finishes.
func (a *Service) WaitMergePrewarmIdle(ctx context.Context) error {
	p := &a.Worker.prewarm
	for {
		p.mu.Lock()
		if p.closed || (!p.pending && !p.running) {
			p.mu.Unlock()
			return nil
		}
		ch := make(chan struct{})
		p.waiters = append(p.waiters, ch)
		p.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (a *Service) MergePrewarmCompletedCount() int64 {
	p := &a.Worker.prewarm
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.completed
}
