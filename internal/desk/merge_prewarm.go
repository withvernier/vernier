package desk

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/tmaxmax/go-sse"

	"vernier/internal/desk/merge"
	"vernier/internal/gitcheck"
)

type prewarmTrigger struct {
	reason string
	taskID string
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
	pendingReq prewarmTrigger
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

// triggerMergePrewarm enqueues an event-driven background pre-warm pass on the
// single serial worker bound to App's lifecycle. It must ONLY be invoked after
// mutating approval/decision or merge events — never from read endpoints.
func (a *App) triggerMergePrewarm(reason, taskID string) {
	if a == nil || a.project == "" || a.db == nil {
		return
	}
	if _, ok := a.repos[a.project]; !ok {
		return
	}
	p := &a.merges.prewarm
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
		p.pendingReq = prewarmTrigger{reason: reason, taskID: taskID}
	} else {
		if taskID == "" || p.pendingReq.taskID != taskID {
			p.pendingReq.taskID = ""
		}
		p.pendingReq.reason = reason
	}
	wakeup := p.wakeup
	p.mu.Unlock()

	select {
	case wakeup <- struct{}{}:
	default:
	}
}

func (a *App) runMergePrewarmWorker(ctx context.Context, p *mergePrewarmer) {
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
			p.pendingReq = prewarmTrigger{}
			p.running = true
			p.mu.Unlock()

			a.runMergePrewarmPass(ctx, req)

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

func (a *App) runMergePrewarmPass(ctx context.Context, req prewarmTrigger) {
	if ctx.Err() != nil || a.db == nil || a.project == "" {
		return
	}
	repo, ok := a.repos[a.project]
	if !ok {
		return
	}
	readCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	var data json.RawMessage
	err := a.db.QueryRow(readCtx, stateQuery).Scan(&data)
	cancel()
	if err != nil || ctx.Err() != nil {
		logNonFatalErr("merge_prewarm.read_state", err, context.Canceled)
		return
	}
	if req.taskID != "" && !snapshotTaskInMergeDue(data, req.taskID) {
		return
	}
	plans := a.integrations(ctx, data)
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
		logNonFatalErr("merge_prewarm.derived_rules", ruleErr, context.Canceled)
		return
	}
	for _, plan := range ready {
		if ctx.Err() != nil {
			return
		}
		targetRepo, ok := a.repoForBranch(repo.Key, plan.Target)
		if !ok {
			continue
		}
		transform := merge.DerivedTreeTransform(targetRepo, rules, derivedCommandTimeout)
		if plan.MergeMode == gitcheck.MergeModeThreeWay {
			suite, suiteErr := integrationSuite(ctx, targetRepo, plan, data)
			if suiteErr != nil {
				logNonFatalErr("merge_prewarm.integration_suite", suiteErr, context.Canceled)
				continue
			}
			_, checkErr := targetRepo.CheckIntegrationWithTransform(ctx, plan, suite.ID, transform, suite.RunCancelable(targetRepo))
			logNonFatalErr("merge_prewarm.check_integration", checkErr, context.Canceled)
			continue
		}
		if len(rules) > 0 && plan.SyncHead == "" {
			triggered, _, trigErr := merge.PlanTriggersDerivedRules(ctx, targetRepo, plan, rules)
			if trigErr != nil {
				logNonFatalErr("merge_prewarm.check_derived_trigger", trigErr, context.Canceled)
				continue
			}
			if !triggered {
				continue
			}
			suite, suiteErr := integrationSuite(ctx, targetRepo, plan, data)
			if suiteErr != nil {
				logNonFatalErr("merge_prewarm.ff_integration_suite", suiteErr, context.Canceled)
				continue
			}
			_, checkErr := targetRepo.CheckFastForwardWithTransform(ctx, plan, suite.ID, transform, suite.RunCancelable(targetRepo))
			logNonFatalErr("merge_prewarm.check_fast_forward", checkErr, context.Canceled)
		}
	}
	a.prewarmReadyBatches(ctx, repo, ready, data, rules)
}

func (a *App) prewarmReadyBatches(ctx context.Context, repo gitcheck.Repository, ready []gitcheck.Integration, data json.RawMessage, rules []merge.DerivedArtifactRule) {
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
		sameTarget := groups[key]
		if len(sameTarget) < 2 {
			continue
		}
		targetBranch, targetHead := key[0], key[1]
		targetRepo, ok := a.repoForBranch(repo.Key, targetBranch)
		if !ok {
			continue
		}
		compat := targetRepo.CheckBatchCompatibility(ctx, targetHead, sameTarget)
		if len(compat.Compatible) < 2 || ctx.Err() != nil {
			continue
		}
		batchSuite, suiteErr := batchIntegrationSuite(ctx, targetRepo, targetHead, compat.Compatible, data)
		if suiteErr != nil {
			logNonFatalErr("merge_prewarm.batch_integration_suite", suiteErr, context.Canceled)
			continue
		}
		transform := merge.DerivedTreeTransform(targetRepo, rules, derivedCommandTimeout)
		_, _, batchErr := targetRepo.CheckBatchIntegrationWithTransform(ctx, targetHead, compat.Compatible, batchSuite.ID, transform, batchSuite.RunCancelable(targetRepo))
		logNonFatalErr("merge_prewarm.check_batch_integration", batchErr, context.Canceled)
	}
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
	app       *App
	readyOnce sync.Once
	ready     chan struct{}
}

func (w *prewarmEventWriter) Send(m *sse.Message) error {
	w.readyOnce.Do(func() { close(w.ready) })
	ev, ok := parseStreamEventMessage(m)
	if !ok {
		return nil
	}
	if ev.Kind == "decision" {
		w.app.triggerMergePrewarm("decision", ev.Task)
	}
	return nil
}

func (w *prewarmEventWriter) Flush() error { return nil }

func parseStreamEventMessage(m *sse.Message) (StreamEvent, bool) {
	if m == nil || m.Type != sse.Type("update") {
		return StreamEvent{}, false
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
		return StreamEvent{}, false
	}
	var ev StreamEvent
	if err := json.Unmarshal([]byte(payload.String()), &ev); err != nil {
		return StreamEvent{}, false
	}
	return ev, true
}

// ensureMergePrewarmListener attaches one lifecycle-bound subscriber to App's
// event broker so committed L3 approvals/decisions trigger background pre-warm
// strictly after transaction commit, without ever firing on read endpoints.
func (a *App) ensureMergePrewarmListener() {
	if a == nil || a.project == "" || a.db == nil {
		return
	}
	if _, ok := a.repos[a.project]; !ok {
		return
	}
	a.brokerMu.Lock()
	b := a.broker
	a.brokerMu.Unlock()
	if b == nil || b.joe == nil {
		return
	}
	p := &a.merges.prewarm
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
		logNonFatalErr("merge_prewarm.sse_subscribe", b.joe.Subscribe(ctx, sse.Subscription{
			Client: writer,
			Topics: []string{sseTopicOperator},
		}), context.Canceled, sse.ErrProviderClosed)
	}()
	select {
	case <-ready:
	case <-ctx.Done():
	case <-time.After(150 * time.Millisecond):
	}
}

// waitMergePrewarmIdle blocks until any pending or running pre-warm pass finishes.
func (a *App) waitMergePrewarmIdle(ctx context.Context) error {
	p := &a.merges.prewarm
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

func (a *App) mergePrewarmCompletedCount() int64 {
	p := &a.merges.prewarm
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.completed
}
