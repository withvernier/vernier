package coordinator

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"vernier/internal/coordinator/acp"
)

const (
	// DefaultWarmACPIdleTTL is the idle time-to-live before a warm ACP process is reaped.
	DefaultWarmACPIdleTTL      = 15 * time.Minute
	defaultWarmACPReapInterval = 30 * time.Second
	minWarmACPReapInterval     = 10 * time.Millisecond
)

// WarmACPPoolConfig configures WarmACPSessionPool lifecycle, idle eviction, and Context Rot limits.
type WarmACPPoolConfig struct {
	IdleTTL, ReapInterval, CancelBudget, StopGrace time.Duration
	MaxTurns                                       int
	MaxTokens, ContextWindowTokens                 int64
	Now                                            func() time.Time
}

// WarmACPKey uniquely identifies one warm ACP process slot per project and runner profile.
type WarmACPKey struct{ ProjectDir, ProfileKey string }

// WarmACPPoolStats reports thread-safe counters for pool observability.
type WarmACPPoolStats struct {
	ActiveSessions                                     int
	WarmHits, ColdStarts, Evictions, Rotations, Reaped int64
}

// WarmACPSession owns a long-lived ACP subprocess and its initialized sessionID.
type WarmACPSession struct {
	key                          WarmACPKey
	cmd                          *exec.Cmd
	stdinPipe                    io.WriteCloser
	pid, pgid                    int
	cleanupContainer, cleanupEnv func()
	client                       *acp.Client
	stderrDone                   chan struct{}
	sessionID                    string
	createdAt, lastUsedAt        time.Time
	turnCount                    int
	totalTokens, stepInputTokens int64
	closed                       atomic.Bool
	closeOnce                    sync.Once
	cbMu                         sync.RWMutex
	onRawLine                    func(StreamKind, string)
	onEvent                      func(ParsedEvent)
	closing                      bool
}

type warmACPSlot struct {
	turnSem     chan struct{}
	invalidated atomic.Bool
	session     *WarmACPSession
}

// WarmACPSessionPool maintains at most one warm ACP subprocess per (project, profile) key,
// reusing Initialize + NewSession and sessionID across Prompt turns until idle TTL,
// process error, or Context Rot triggers recreation.
type WarmACPSessionPool struct {
	cfg                                                WarmACPPoolConfig
	now                                                func() time.Time
	mu                                                 sync.Mutex
	closed                                             bool
	slots                                              map[WarmACPKey]*warmACPSlot
	warmHits, coldStarts, evictions, rotations, reaped atomic.Int64
	stopReap, reapDone                                 chan struct{}
	closeOnce                                          sync.Once
}

// NewWarmACPSessionPool constructs a WarmACPSessionPool and starts its background idle reaper.
func NewWarmACPSessionPool(cfg WarmACPPoolConfig) *WarmACPSessionPool {
	cfg.IdleTTL = cmp.Or(max(cfg.IdleTTL, 0), DefaultWarmACPIdleTTL)
	cfg.ReapInterval = cmp.Or(max(cfg.ReapInterval, 0), max(min(cfg.IdleTTL/2, defaultWarmACPReapInterval), minWarmACPReapInterval))
	cfg.MaxTurns = cmp.Or(cfg.MaxTurns, DefaultChiefMaxTurns)
	cfg.MaxTokens = cmp.Or(cfg.MaxTokens, DefaultChiefMaxTokens)
	cfg.CancelBudget = cmp.Or(max(cfg.CancelBudget, 0), acpCancelBudget)
	cfg.StopGrace = cmp.Or(max(cfg.StopGrace, 0), DefaultStopGrace)
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	p := &WarmACPSessionPool{
		cfg: cfg, now: nowFn, slots: make(map[WarmACPKey]*warmACPSlot),
		stopReap: make(chan struct{}), reapDone: make(chan struct{}),
	}
	go p.reapLoop()
	return p
}

// WarmACPKeyForOptions computes the deterministic pool key for a project and runner profile.
func WarmACPKeyForOptions(opts StartProcessOptions) WarmACPKey {
	type envPair struct{ K, V string }
	sortMap := func(m map[string]string) []envPair {
		out := make([]envPair, 0, len(m))
		for _, k := range slices.Sorted(maps.Keys(m)) {
			out = append(out, envPair{k, m[k]})
		}
		return out
	}
	raw, _ := json.Marshal(struct {
		Label, Binary, Parser, PromptMode string
		Args, EnvAllow                    []string
		ProfileEnv, ExtraEnv              []envPair
		MCPServers                        []acp.MCPServerConfig
	}{
		Label: strings.TrimSpace(opts.Profile.Label), Binary: firstNonEmpty(opts.Binary, opts.Profile.Binary),
		Parser: strings.TrimSpace(opts.Profile.Parser), PromptMode: strings.TrimSpace(opts.Profile.PromptMode),
		Args: opts.Profile.Args, EnvAllow: opts.Profile.EnvAllow,
		ProfileEnv: sortMap(opts.Profile.Env), ExtraEnv: sortMap(opts.ExtraEnv), MCPServers: opts.MCPServers,
	})
	sum := sha256.Sum256(raw)
	return WarmACPKey{ProjectDir: canonicalPath(opts.WorkDir), ProfileKey: hex.EncodeToString(sum[:16])}
}

// StartTurn executes one ACP Prompt turn on a warm session for the (project, profile) key.
func (p *WarmACPSessionPool) StartTurn(parentCtx context.Context, opts StartProcessOptions) (*ManagedProcess, error) {
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	if err := parentCtx.Err(); err != nil {
		return nil, err
	}
	grace := cmp.Or(max(opts.StopGrace, 0), p.cfg.StopGrace)
	key := WarmACPKeyForOptions(opts)
	slot, err := p.getOrCreateSlot(key)
	if err != nil {
		return nil, err
	}
	select {
	case slot.turnSem <- struct{}{}:
	case <-parentCtx.Done():
		return nil, parentCtx.Err()
	}
	sess, err := p.acquireOrSpawnSession(slot, key, opts, grace)
	if err != nil {
		<-slot.turnSem
		return nil, err
	}
	evidence := newACPCallEvidence(opts)
	policy := acp.DefaultGatekeeperPolicy(opts.WorkDir, opts.AllowedPaths...)
	policy.OnDecision = evidence.onDecision
	gk := acp.NewGatekeeper(policy)
	sess.attachTurn(opts, evidence, gk)

	runCtx, cancelRun := context.WithCancel(parentCtx)
	mp := &ManagedProcess{
		cmd: sess.cmd, cancel: cancelRun, pid: sess.pid, pgid: sess.pgid,
		startedAt: p.now().UTC(), grace: grace,
		acpClient: sess.client, acpGatekeeper: gk, acpSessionID: sess.sessionID,
		done: make(chan struct{}),
	}
	go p.runWarmTurn(parentCtx, runCtx, slot, sess, mp, opts, grace)
	return mp, nil
}

func (p *WarmACPSessionPool) getOrCreateSlot(key WarmACPKey) (*warmACPSlot, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, errors.New("warm acp session pool is closed")
	}
	slot := p.slots[key]
	if slot == nil {
		slot = &warmACPSlot{turnSem: make(chan struct{}, 1)}
		p.slots[key] = slot
	}
	return slot, nil
}

func (p *WarmACPSessionPool) snapshotSlots() []*warmACPSlot {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Collect(maps.Values(p.slots))
}

func (p *WarmACPSessionPool) forEachIdleSlot(fn func(*warmACPSlot), onBusy func()) {
	for _, slot := range p.snapshotSlots() {
		select {
		case slot.turnSem <- struct{}{}:
			fn(slot)
			<-slot.turnSem
		default:
			if onBusy != nil {
				onBusy()
			}
		}
	}
}

func (p *WarmACPSessionPool) acquireOrSpawnSession(slot *warmACPSlot, key WarmACPKey, opts StartProcessOptions, grace time.Duration) (*WarmACPSession, error) {
	p.mu.Lock()
	closed := p.closed
	p.mu.Unlock()
	if closed {
		return nil, errors.New("warm acp session pool is closed")
	}
	if sess := slot.session; sess != nil {
		resumeID := strings.TrimSpace(opts.ResumeSessionID)
		staleResume := resumeID != "" && sess.sessionID != "" && resumeID != sess.sessionID
		expired := p.now().Sub(sess.lastUsedAt) >= p.cfg.IdleTTL
		if slot.invalidated.Swap(false) || sess.isDead() || expired || staleResume || sess.shouldRotate(p.cfg) {
			if expired {
				p.reaped.Add(1)
			}
			p.evictSlotSession(slot, grace)
		}
	}
	if slot.session != nil {
		return slot.session, nil
	}
	sess, err := p.spawnWarmSession(key, opts)
	if err != nil {
		return nil, err
	}
	slot.session = sess
	return sess, nil
}

func (p *WarmACPSessionPool) evictSlotSession(slot *warmACPSlot, grace time.Duration) {
	if slot.session != nil {
		slot.session.close(grace)
		slot.session = nil
		p.evictions.Add(1)
	}
}

func (p *WarmACPSessionPool) spawnWarmSession(key WarmACPKey, opts StartProcessOptions) (*WarmACPSession, error) {
	binary, prep, err := prepareACPCommand(opts)
	if err != nil {
		return nil, err
	}
	cmd, stdinPipe, stdoutPipe, stderrPipe, err := spawnACPSubprocess(binary, prep.args, opts.WorkDir, prep.env)
	if err != nil {
		runCleanup(prep.cleanupEnv)
		return nil, err
	}
	pid, pgid := cmd.Process.Pid, cmd.Process.Pid
	if resolved, pgErr := syscall.Getpgid(pid); pgErr == nil && resolved > 0 {
		pgid = resolved
	}
	now := p.now()
	sess := &WarmACPSession{
		key: key, cmd: cmd, stdinPipe: stdinPipe, pid: pid, pgid: pgid,
		cleanupContainer: prep.cleanupContainer, cleanupEnv: prep.cleanupEnv,
		stderrDone: make(chan struct{}), createdAt: now, lastUsedAt: now,
	}
	sess.client = acp.NewClient(stdoutPipe, stdinPipe, acp.WithOnReadError(sess.handleReadError))
	maxLineBytes := opts.MaxLineBytes
	go func() {
		defer close(sess.stderrDone)
		_ = ScanStream(stderrPipe, StreamStderr, textLineParser{}, maxLineBytes, sess.handleStderrEvent)
	}()
	return sess, nil
}

func (p *WarmACPSessionPool) runWarmTurn(
	parentCtx, runCtx context.Context, slot *warmACPSlot, sess *WarmACPSession,
	mp *ManagedProcess, opts StartProcessOptions, grace time.Duration,
) {
	var protoErr error
	var keepWarm bool
	defer func() {
		sess.detachTurn()
		shouldEvict := !keepWarm || slot.invalidated.Swap(false) || sess.isDead()
		if !shouldEvict && sess.shouldRotate(p.cfg) {
			p.rotations.Add(1)
			shouldEvict = true
		}
		if shouldEvict {
			p.evictSlotSession(slot, grace)
		} else {
			sess.lastUsedAt = p.now()
		}
		<-slot.turnSem

		endedAt := p.now().UTC()
		mp.cancel()
		exitCode := 0
		if protoErr != nil {
			exitCode = -1
		}
		timedOut := errors.Is(protoErr, context.DeadlineExceeded) || errors.Is(parentCtx.Err(), context.DeadlineExceeded)
		mp.mu.Lock()
		mp.result = RunResult{
			ExitCode: exitCode, Err: protoErr, StartedAt: mp.startedAt, EndedAt: endedAt,
			Duration: endedAt.Sub(mp.startedAt), Stopped: mp.stopRequested, TimedOut: timedOut,
		}
		mp.mu.Unlock()
		close(mp.done)
	}()

	sessionID, err := p.ensureSessionReady(runCtx, sess, mp, opts)
	if err != nil {
		protoErr = err
		return
	}
	res, err, reusable := p.executeWarmPrompt(parentCtx, runCtx, sess, mp, sessionID, opts.Prompt, grace)
	if err != nil {
		protoErr, keepWarm = err, reusable
		return
	}
	usage := parseACPUsage(res.Usage)
	sess.turnCount++
	sess.observeUsage(usage)
	if opts.OnEvent != nil {
		opts.OnEvent(ParsedEvent{
			Timestamp: p.now().UTC(), Stream: StreamStdout, Kind: EventResult,
			SessionID: sessionID, Summary: firstNonEmpty(res.StopReason, "end_turn"), Done: true, Usage: usage,
		})
	}
	keepWarm = true
}

func (p *WarmACPSessionPool) ensureSessionReady(runCtx context.Context, sess *WarmACPSession, mp *ManagedProcess, opts StartProcessOptions) (string, error) {
	if sess.sessionID != "" {
		p.warmHits.Add(1)
		if opts.OnEvent != nil {
			opts.OnEvent(ParsedEvent{
				Timestamp: p.now().UTC(), Stream: StreamStdout, Kind: EventProgress,
				SessionID: sess.sessionID, Summary: "acp warm session reused: " + sess.sessionID,
			})
		}
		return sess.sessionID, nil
	}
	if _, err := sess.client.Initialize(runCtx, acp.InitializeParams{
		ProtocolVersion: acp.ProtocolVersion,
		ClientInfo:      &acp.ClientInfo{Name: "vernier-coordinator", Version: "1.0.0"},
	}); err != nil {
		return "", err
	}
	sessRes, err := sess.client.NewSession(runCtx, acp.NewSessionParams{Cwd: opts.WorkDir, MCPServers: opts.MCPServers})
	if err != nil {
		return "", err
	}
	sessionID := strings.TrimSpace(sessRes.SessionID)
	sess.sessionID = sessionID
	mp.mu.Lock()
	mp.acpSessionID = sessionID
	mp.mu.Unlock()
	p.coldStarts.Add(1)
	if sessionID != "" && opts.OnEvent != nil {
		opts.OnEvent(ParsedEvent{
			Timestamp: p.now().UTC(), Stream: StreamStdout, Kind: EventProgress,
			SessionID: sessionID, Summary: "acp session started: " + sessionID,
		})
	}
	return sessionID, nil
}

func (p *WarmACPSessionPool) executeWarmPrompt(
	parentCtx, runCtx context.Context, sess *WarmACPSession, mp *ManagedProcess,
	sessionID, prompt string, grace time.Duration,
) (acp.PromptResult, error, bool) {
	promptCtx, cancelPrompt := context.WithCancel(context.Background())
	defer cancelPrompt()
	type promptOutcome struct {
		res acp.PromptResult
		err error
	}
	promptDone := make(chan promptOutcome, 1)
	go func() {
		res, err := sess.client.Prompt(promptCtx, acp.PromptParams{
			SessionID: sessionID, Prompt: []acp.ContentBlock{acp.TextBlock(prompt)},
		})
		promptDone <- promptOutcome{res: res, err: err}
	}()

	select {
	case out := <-promptDone:
		return out.res, out.err, out.err == nil
	case <-runCtx.Done():
		budget := cmp.Or(max(min(grace, p.cfg.CancelBudget), 0), acpCancelBudget)
		if !mp.isStopRequested() && sessionID != "" {
			cancelCtx, cancelSend := context.WithTimeout(context.Background(), budget)
			_ = sess.client.Cancel(cancelCtx, sessionID)
			cancelSend()
		}
		cancelErr := cmp.Or(parentCtx.Err(), runCtx.Err())
		timer := time.NewTimer(budget)
		defer timer.Stop()
		select {
		case out := <-promptDone:
			var rpcErr *acp.RPCError
			fatal := out.err != nil && !errors.As(out.err, &rpcErr)
			return acp.PromptResult{}, cancelErr, !sess.isDead() && !fatal
		case <-timer.C:
			cancelPrompt()
			<-promptDone
			return acp.PromptResult{}, cancelErr, false
		}
	}
}

// Invalidate marks the warm session for key for recreation and closes it immediately if idle.
func (p *WarmACPSessionPool) Invalidate(key WarmACPKey) {
	p.mu.Lock()
	slot := p.slots[key]
	p.mu.Unlock()
	if slot == nil {
		return
	}
	slot.invalidated.Store(true)
	select {
	case slot.turnSem <- struct{}{}:
		defer func() { <-slot.turnSem }()
		slot.invalidated.Store(false)
		p.evictSlotSession(slot, p.cfg.StopGrace)
	default:
	}
}

// InvalidateSession marks any idle warm session matching sessionID for recreation.
func (p *WarmACPSessionPool) InvalidateSession(sessionID string) {
	target := strings.TrimSpace(sessionID)
	if target == "" {
		return
	}
	p.forEachIdleSlot(func(slot *warmACPSlot) {
		if slot.session != nil && slot.session.sessionID == target {
			p.evictSlotSession(slot, p.cfg.StopGrace)
		}
	}, nil)
}

// ReapIdle closes all idle warm sessions whose IdleTTL has expired or whose transport died.
func (p *WarmACPSessionPool) ReapIdle() int {
	reaped, now := 0, p.now()
	p.forEachIdleSlot(func(slot *warmACPSlot) {
		if sess := slot.session; sess != nil && (sess.isDead() || now.Sub(sess.lastUsedAt) >= p.cfg.IdleTTL) {
			p.evictSlotSession(slot, p.cfg.StopGrace)
			p.reaped.Add(1)
			reaped++
		}
	}, nil)
	return reaped
}

// Stats returns a thread-safe snapshot of pool activity counters.
func (p *WarmACPSessionPool) Stats() WarmACPPoolStats {
	active := 0
	p.forEachIdleSlot(func(slot *warmACPSlot) {
		if slot.session != nil && !slot.session.isDead() {
			active++
		}
	}, func() { active++ })
	return WarmACPPoolStats{
		ActiveSessions: active, WarmHits: p.warmHits.Load(), ColdStarts: p.coldStarts.Load(),
		Evictions: p.evictions.Load(), Rotations: p.rotations.Load(), Reaped: p.reaped.Load(),
	}
}

// Close stops the idle reaper and terminates all warm ACP subprocesses cleanly.
func (p *WarmACPSessionPool) Close() error {
	p.closeOnce.Do(func() {
		p.mu.Lock()
		p.closed = true
		p.mu.Unlock()
		close(p.stopReap)
		<-p.reapDone
		for _, slot := range p.snapshotSlots() {
			slot.invalidated.Store(true)
			slot.turnSem <- struct{}{}
			p.evictSlotSession(slot, p.cfg.StopGrace)
			<-slot.turnSem
		}
	})
	return nil
}

func (p *WarmACPSessionPool) reapLoop() {
	defer close(p.reapDone)
	ticker := time.NewTicker(p.cfg.ReapInterval)
	defer ticker.Stop()
	for {
		select {
		case <-p.stopReap:
			return
		case <-ticker.C:
			p.ReapIdle()
		}
	}
}

func (s *WarmACPSession) attachTurn(opts StartProcessOptions, evidence *acpCallEvidence, gk *acp.Gatekeeper) {
	s.cbMu.Lock()
	s.onRawLine, s.onEvent, s.closing = opts.OnRawLine, opts.OnEvent, false
	s.cbMu.Unlock()
	s.client.OnPermission(evidence.permissionHandler(gk))
	s.client.OnUpdate(evidence.onUpdate)
}

func (s *WarmACPSession) detachTurn() {
	s.client.OnUpdate(nil)
	s.client.OnPermission(nil)
	s.cbMu.Lock()
	s.onRawLine, s.onEvent = nil, nil
	s.cbMu.Unlock()
}

func (s *WarmACPSession) handleReadError(readErr error) {
	if readErr == nil {
		return
	}
	s.cbMu.RLock()
	closing, onRaw := s.closing, s.onRawLine
	s.cbMu.RUnlock()
	if !closing && onRaw != nil {
		onRaw(StreamStderr, "[acp:transport] "+readErr.Error())
	}
}

func (s *WarmACPSession) handleStderrEvent(ev ParsedEvent) {
	s.cbMu.RLock()
	onRaw, onEv := s.onRawLine, s.onEvent
	s.cbMu.RUnlock()
	if onRaw != nil {
		onRaw(StreamStderr, ev.RawLine)
	}
	if onEv != nil {
		onEv(ev)
	}
}

func (s *WarmACPSession) isDead() bool {
	return s.closed.Load() || waitClosedWithin(s.client.Done(), 0) || waitClosedWithin(s.stderrDone, 0)
}

func (s *WarmACPSession) observeUsage(u *TokenUsage) {
	if u == nil {
		return
	}
	if step := u.StepInputTokens; step > 0 {
		s.stepInputTokens = step
	} else if u.InputTokens > 0 {
		s.stepInputTokens = u.InputTokens
	}
	if turnTotal := u.InputTokens + u.OutputTokens; turnTotal > 0 {
		if u.Cumulative {
			s.totalTokens = max(s.totalTokens, turnTotal)
		} else {
			s.totalTokens += turnTotal
		}
	}
}

func (s *WarmACPSession) shouldRotate(cfg WarmACPPoolConfig) bool {
	return (cfg.MaxTurns > 0 && s.turnCount >= cfg.MaxTurns) ||
		(cfg.MaxTokens > 0 && s.totalTokens >= cfg.MaxTokens) ||
		(cfg.ContextWindowTokens > 0 && contextPct(s.stepInputTokens, cfg.ContextWindowTokens) >= 80)
}

func (s *WarmACPSession) close(grace time.Duration) {
	s.closeOnce.Do(func() {
		s.closed.Store(true)
		s.cbMu.Lock()
		s.closing, s.onRawLine, s.onEvent = true, nil, nil
		s.cbMu.Unlock()
		s.client.OnUpdate(nil)
		s.client.OnPermission(nil)
		_ = s.stdinPipe.Close()
		waitClosedWithin(s.client.Done(), min(grace, acpCancelBudget))
		_ = s.client.Close()
		if !waitClosedWithin(s.stderrDone, min(grace, acpCancelBudget)) {
			_ = signalProcessGroup(s.pgid, syscall.SIGTERM)
			if !waitClosedWithin(s.stderrDone, grace) {
				_ = signalProcessGroup(s.pgid, syscall.SIGKILL)
				<-s.stderrDone
			}
		}
		_ = s.cmd.Wait()
		if s.cleanupContainer != nil {
			s.cleanupContainer()
		}
		runCleanup(s.cleanupEnv)
	})
}
