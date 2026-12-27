package coordinator

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"go.uber.org/goleak"

	"vernier/internal/coordinator/acp"
)

type warmTurnMeta struct {
	PID          int    `json:"pid"`
	InitCount    int    `json:"init_count"`
	SessionCount int    `json:"session_count"`
	PromptCount  int    `json:"prompt_count"`
	CancelCount  int    `json:"cancel_count"`
	SessionID    string `json:"session_id"`
	Prompt       string `json:"prompt"`
}

func warmACPTestOpts(t *testing.T, workDir, label, prompt string) StartProcessOptions {
	t.Helper()
	bin := acpTestBinary(t)
	return StartProcessOptions{
		Binary: bin,
		Profile: RunnerProfile{
			Label:      label,
			Binary:     bin,
			Args:       []string{"-test.run=^TestHelperWarmACPProcess$", "--", "warm"},
			Parser:     ParserACP,
			PromptMode: PromptModeACP,
		},
		WorkDir:   workDir,
		Prompt:    prompt,
		StopGrace: 2 * time.Second,
		ExtraEnv:  map[string]string{"GO_WANT_WARM_ACP_HELPER": "1"},
	}
}

func runWarmTurnAndParseMeta(t *testing.T, ctx context.Context, opts StartProcessOptions) (warmTurnMeta, RunResult, int) {
	t.Helper()
	var (
		mu   sync.Mutex
		meta warmTurnMeta
		got  bool
	)
	opts.OnEvent = func(ev ParsedEvent) {
		if ev.Kind == EventDelta && strings.HasPrefix(ev.Delta, "{") {
			var parsed warmTurnMeta
			if json.Unmarshal([]byte(ev.Delta), &parsed) == nil && parsed.PID > 0 {
				mu.Lock()
				meta, got = parsed, true
				mu.Unlock()
			}
		}
	}
	proc, err := StartProcess(ctx, opts)
	if err != nil {
		t.Fatalf("StartProcess warm ACP: %v", err)
	}
	res := proc.Wait()
	mu.Lock()
	defer mu.Unlock()
	if res.Err == nil && !got {
		t.Fatalf("expected warmTurnMeta delta from helper, got result=%+v", res)
	}
	return meta, res, proc.PID()
}

func TestWarmACPSessionPoolReusesProcessAndSessionIDAcrossPrompts(t *testing.T) {
	defer goleak.VerifyNone(t)

	pool := NewWarmACPSessionPool(WarmACPPoolConfig{IdleTTL: DefaultWarmACPIdleTTL})
	defer func() { _ = pool.Close() }()
	ctx := ContextWithWarmACPPool(t.Context(), pool)

	dirA, dirB := t.TempDir(), t.TempDir()
	m1, res1, pid1 := runWarmTurnAndParseMeta(t, ctx, warmACPTestOpts(t, dirA, "chief-a", "turn-1"))
	if res1.Err != nil || res1.ExitCode != 0 {
		t.Fatalf("turn 1 failed: %+v", res1)
	}
	m2, res2, pid2 := runWarmTurnAndParseMeta(t, ctx, warmACPTestOpts(t, dirA, "chief-a", "turn-2"))
	if res2.Err != nil || res2.ExitCode != 0 {
		t.Fatalf("turn 2 failed: %+v", res2)
	}
	if pid1 != pid2 || m1.PID != m2.PID || m1.SessionID != m2.SessionID {
		t.Fatalf("expected warm reuse: turn1=%+v turn2=%+v", m1, m2)
	}
	if m2.InitCount != 1 || m2.SessionCount != 1 || m2.PromptCount != 2 {
		t.Fatalf("expected Initialize+NewSession once and 2 prompts, got %+v", m2)
	}

	// Distinct project and distinct profile each get their own warm process.
	mB, resB, _ := runWarmTurnAndParseMeta(t, ctx, warmACPTestOpts(t, dirB, "chief-a", "proj-b"))
	if resB.Err != nil || mB.PID == m1.PID || mB.SessionID == m1.SessionID {
		t.Fatalf("expected separate warm process for project B: m1=%+v mB=%+v err=%v", m1, mB, resB.Err)
	}
	mP2, resP2, _ := runWarmTurnAndParseMeta(t, ctx, warmACPTestOpts(t, dirA, "chief-b", "prof-b"))
	if resP2.Err != nil || mP2.PID == m1.PID {
		t.Fatalf("expected separate warm process for profile B: m1=%+v mP2=%+v err=%v", m1, mP2, resP2.Err)
	}

	// Ephemeral turn bypasses warm pool and does not disturb warm session.
	ephOpts := warmACPTestOpts(t, dirA, "chief-a", "ephemeral-turn")
	ephOpts.ExtraEnv["VRN_CHIEF_EPHEMERAL"] = "1"
	mEph, resEph, _ := runWarmTurnAndParseMeta(t, ctx, ephOpts)
	if resEph.Err != nil || mEph.PID == m1.PID {
		t.Fatalf("expected ephemeral turn to spawn cold process: warm=%+v eph=%+v err=%v", m1, mEph, resEph.Err)
	}

	stats := pool.Stats()
	if stats.ColdStarts != 3 || stats.WarmHits != 1 || stats.ActiveSessions != 3 {
		t.Fatalf("unexpected pool stats: %+v", stats)
	}
}

func TestWarmACPSessionPoolCancelViaSessionCancelAndHungEviction(t *testing.T) {
	defer goleak.VerifyNone(t)

	pool := NewWarmACPSessionPool(WarmACPPoolConfig{
		IdleTTL:      DefaultWarmACPIdleTTL,
		CancelBudget: 300 * time.Millisecond,
		StopGrace:    150 * time.Millisecond,
	})
	defer func() { _ = pool.Close() }()
	ctx := ContextWithWarmACPPool(t.Context(), pool)
	workDir := t.TempDir()

	// Warm up session.
	m1, res1, _ := runWarmTurnAndParseMeta(t, ctx, warmACPTestOpts(t, workDir, "chief", "warmup"))
	if res1.Err != nil {
		t.Fatalf("warmup failed: %+v", res1)
	}

	// Responsive cancel: agent receives session/cancel, returns promptly, warm process stays reusable.
	waitingCh := make(chan struct{}, 1)
	turnCtx, cancelTurn := context.WithCancel(ctx)
	opts := warmACPTestOpts(t, workDir, "chief", "slow-cancel")
	opts.OnEvent = func(ev ParsedEvent) {
		if ev.Kind == EventDelta && strings.Contains(ev.Delta, "waiting-cancel") {
			select {
			case waitingCh <- struct{}{}:
			default:
			}
		}
	}
	proc, err := StartProcess(turnCtx, opts)
	if err != nil {
		t.Fatalf("StartProcess slow-cancel: %v", err)
	}
	select {
	case <-waitingCh:
	case <-time.After(5 * time.Second):
		cancelTurn()
		t.Fatal("timed out waiting for slow-cancel prompt")
	}
	cancelTurn()
	resCancel := proc.Wait()
	if resCancel.Err == nil {
		t.Fatalf("expected cancellation error, got %+v", resCancel)
	}

	// Next turn reuses the SAME warm process and sees cancel_count == 1!
	m2, res2, _ := runWarmTurnAndParseMeta(t, ctx, warmACPTestOpts(t, workDir, "chief", "after-cancel"))
	if res2.Err != nil || m2.PID != m1.PID || m2.SessionID != m1.SessionID || m2.CancelCount != 1 {
		t.Fatalf("expected warm process reuse after graceful session/cancel: m1=%+v m2=%+v res=%+v", m1, m2, res2)
	}

	// Hung cancel: agent ignores session/cancel -> evicted and process group terminated.
	hungCh := make(chan struct{}, 1)
	hungOpts := warmACPTestOpts(t, workDir, "chief", "hang-ignore-cancel")
	hungOpts.StopGrace = 150 * time.Millisecond
	hungOpts.OnEvent = func(ev ParsedEvent) {
		if ev.Kind == EventDelta && strings.Contains(ev.Delta, "hanging-forever") {
			select {
			case hungCh <- struct{}{}:
			default:
			}
		}
	}
	hungProc, err := StartProcess(ctx, hungOpts)
	if err != nil {
		t.Fatalf("StartProcess hang-ignore-cancel: %v", err)
	}
	select {
	case <-hungCh:
	case <-time.After(5 * time.Second):
		_ = hungProc.Stop(t.Context(), 100*time.Millisecond)
		t.Fatal("timed out waiting for hang-ignore-cancel")
	}
	if err := hungProc.Stop(t.Context(), 150*time.Millisecond); err != nil {
		t.Fatalf("Stop hung warm process: %v", err)
	}
	if resHung := hungProc.Wait(); !resHung.Stopped {
		t.Fatalf("expected Stopped=true, got %+v", resHung)
	}
	if err := syscall.Kill(-hungProc.PGID(), 0); err != syscall.ESRCH {
		t.Fatalf("expected hung warm process group %d to be killed, err=%v", hungProc.PGID(), err)
	}

	// Subsequent turn spawns a fresh warm process.
	m3, res3, _ := runWarmTurnAndParseMeta(t, ctx, warmACPTestOpts(t, workDir, "chief", "after-hung"))
	if res3.Err != nil || m3.PID == m1.PID || m3.InitCount != 1 {
		t.Fatalf("expected fresh warm process after hung eviction: m1=%+v m3=%+v err=%v", m1, m3, res3.Err)
	}
}

func TestWarmACPSessionPoolIdleTTLEviction(t *testing.T) {
	defer goleak.VerifyNone(t)

	var clockMu sync.Mutex
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	getNow := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	pool := NewWarmACPSessionPool(WarmACPPoolConfig{
		IdleTTL:      DefaultWarmACPIdleTTL, // 15m
		ReapInterval: time.Hour,
		Now:          getNow,
	})
	defer func() { _ = pool.Close() }()
	ctx := ContextWithWarmACPPool(t.Context(), pool)
	workDir := t.TempDir()

	m1, res1, _ := runWarmTurnAndParseMeta(t, ctx, warmACPTestOpts(t, workDir, "chief", "t1"))
	if res1.Err != nil {
		t.Fatalf("t1 failed: %+v", res1)
	}
	advance(14*time.Minute + 59*time.Second)
	if reaped := pool.ReapIdle(); reaped != 0 {
		t.Fatalf("expected 0 reaped before 15m TTL, got %d", reaped)
	}
	m2, res2, _ := runWarmTurnAndParseMeta(t, ctx, warmACPTestOpts(t, workDir, "chief", "t2"))
	if res2.Err != nil || m2.PID != m1.PID {
		t.Fatalf("expected reuse before 15m TTL: m1=%+v m2=%+v err=%v", m1, m2, res2.Err)
	}

	advance(15 * time.Minute)
	if reaped := pool.ReapIdle(); reaped != 1 {
		t.Fatalf("expected 1 reaped at 15m TTL, got %d", reaped)
	}
	m3, res3, _ := runWarmTurnAndParseMeta(t, ctx, warmACPTestOpts(t, workDir, "chief", "t3"))
	if res3.Err != nil || m3.PID == m1.PID {
		t.Fatalf("expected fresh process after 15m idle TTL: m1=%+v m3=%+v err=%v", m1, m3, res3.Err)
	}
}

func TestWarmACPSessionPoolRecreatesOnErrorAndContextRot(t *testing.T) {
	defer goleak.VerifyNone(t)

	// 1) Process crash / error triggers recreation.
	pool := NewWarmACPSessionPool(WarmACPPoolConfig{
		MaxTurns:            2,
		ContextWindowTokens: 1000,
	})
	defer func() { _ = pool.Close() }()
	ctx := ContextWithWarmACPPool(t.Context(), pool)
	workDir := t.TempDir()

	m1, res1, _ := runWarmTurnAndParseMeta(t, ctx, warmACPTestOpts(t, workDir, "chief", "ok-1"))
	if res1.Err != nil {
		t.Fatalf("ok-1 failed: %+v", res1)
	}
	_, resCrash, _ := runWarmTurnAndParseMeta(t, ctx, warmACPTestOpts(t, workDir, "chief", "crash-now"))
	if resCrash.Err == nil || resCrash.ExitCode == 0 {
		t.Fatalf("expected crash error, got %+v", resCrash)
	}
	m2, res2, _ := runWarmTurnAndParseMeta(t, ctx, warmACPTestOpts(t, workDir, "chief", "after-crash"))
	if res2.Err != nil || m2.PID == m1.PID || m2.InitCount != 1 {
		t.Fatalf("expected fresh warm process after crash: m1=%+v m2=%+v err=%v", m1, m2, res2.Err)
	}

	// 2) MaxTurns (2) Context Rot triggers recreation after turn 2 on m2.
	m3, res3, _ := runWarmTurnAndParseMeta(t, ctx, warmACPTestOpts(t, workDir, "chief", "turn-2-hits-rot"))
	if res3.Err != nil || m3.PID != m2.PID {
		t.Fatalf("expected reuse on turn 2 before rot eviction: m2=%+v m3=%+v err=%v", m2, m3, res3.Err)
	}
	m4, res4, _ := runWarmTurnAndParseMeta(t, ctx, warmACPTestOpts(t, workDir, "chief", "after-max-turns-rot"))
	if res4.Err != nil || m4.PID == m2.PID {
		t.Fatalf("expected new process after MaxTurns Context Rot: m2=%+v m4=%+v err=%v", m2, m4, res4.Err)
	}

	// 3) Context window >= 80% usage triggers Context Rot immediately after turn.
	m5, res5, _ := runWarmTurnAndParseMeta(t, ctx, warmACPTestOpts(t, workDir, "chief", "high-usage-rot"))
	if res5.Err != nil || m5.PID != m4.PID {
		t.Fatalf("expected reuse on high-usage turn: m4=%+v m5=%+v err=%v", m4, m5, res5.Err)
	}
	m6, res6, _ := runWarmTurnAndParseMeta(t, ctx, warmACPTestOpts(t, workDir, "chief", "after-usage-rot"))
	if res6.Err != nil || m6.PID == m4.PID {
		t.Fatalf("expected new process after 80%% context window rot: m4=%+v m6=%+v err=%v", m4, m6, res6.Err)
	}

	// 4) Explicit InvalidateSession triggers recreation.
	pool.InvalidateSession(m6.SessionID)
	m7, res7, _ := runWarmTurnAndParseMeta(t, ctx, warmACPTestOpts(t, workDir, "chief", "after-invalidate"))
	if res7.Err != nil || m7.PID == m6.PID {
		t.Fatalf("expected new process after InvalidateSession: m6=%+v m7=%+v err=%v", m6, m7, res7.Err)
	}
	if stats := pool.Stats(); stats.Rotations < 2 {
		t.Fatalf("expected at least 2 Context Rot rotations, got %+v", stats)
	}
}

func TestWarmACPSessionPoolConcurrentTurnsAndDefaultPoolRace(t *testing.T) {
	defer goleak.VerifyNone(t)

	pool := NewWarmACPSessionPool(WarmACPPoolConfig{
		IdleTTL:      2 * time.Second,
		ReapInterval: 20 * time.Millisecond,
		MaxTurns:     -1,
		MaxTokens:    -1,
	})
	prev := SetDefaultWarmACPSessionPool(pool)
	defer func() {
		SetDefaultWarmACPSessionPool(prev)
		_ = pool.Close()
	}()

	workDir := t.TempDir()
	const workers = 6
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		pids = make(map[int]int)
	)
	for i := range workers {
		wg.Go(func() {
			prompt := fmt.Sprintf("concurrent-%d", i)
			meta, res, _ := runWarmTurnAndParseMeta(t, t.Context(), warmACPTestOpts(t, workDir, "chief-race", prompt))
			if res.Err != nil || res.ExitCode != 0 {
				t.Errorf("worker %d failed: %+v", i, res)
				return
			}
			mu.Lock()
			pids[meta.PID]++
			mu.Unlock()
			_ = pool.Stats()
			_ = pool.ReapIdle()
		})
	}
	wg.Wait()

	if len(pids) != 1 {
		t.Fatalf("expected all %d concurrent turns to serialize on 1 warm process, got pids=%v", workers, pids)
	}
	stats := pool.Stats()
	if stats.ColdStarts != 1 || stats.WarmHits != workers-1 {
		t.Fatalf("expected 1 cold start and %d warm hits, got %+v", workers-1, stats)
	}
}

// TestHelperWarmACPProcess implements a stateful fake ACP server subprocess for WarmACPSessionPool tests.
func TestHelperWarmACPProcess(t *testing.T) {
	if os.Getenv("GO_WANT_WARM_ACP_HELPER") != "1" {
		return
	}
	defer os.Exit(0)

	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	enc := json.NewEncoder(os.Stdout)

	var (
		initCount, sessionCount, promptCount, cancelCount int
		sessionID                                         string
	)
	for sc.Scan() {
		var msg helperRPCFrame
		if err := json.Unmarshal(sc.Bytes(), &msg); err != nil {
			continue
		}
		switch msg.Method {
		case acp.MethodInitialize:
			initCount++
			_ = enc.Encode(map[string]any{
				"jsonrpc": acp.JSONRPCVersion, "id": msg.ID,
				"result": acp.InitializeResult{
					ProtocolVersion: acp.ProtocolVersion,
					AgentInfo:       &acp.ClientInfo{Name: "warm-test-acp", Version: "1.0.0"},
				},
			})
		case acp.MethodSessionNew:
			sessionCount++
			sessionID = "warm-sess-" + strconv.Itoa(os.Getpid()) + "-" + strconv.Itoa(sessionCount)
			_ = enc.Encode(map[string]any{
				"jsonrpc": acp.JSONRPCVersion, "id": msg.ID,
				"result": acp.NewSessionResult{SessionID: sessionID},
			})
		case acp.MethodSessionCancel:
			cancelCount++
		case acp.MethodSessionPrompt:
			promptCount++
			handleWarmHelperPrompt(msg, sc, enc, sessionID, initCount, sessionCount, promptCount, &cancelCount)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("warm ACP helper stdin scan: %v", err)
	}
}

func handleWarmHelperPrompt(
	msg helperRPCFrame, sc *bufio.Scanner, enc *json.Encoder,
	sessionID string, initCount, sessionCount, promptCount int, cancelCount *int,
) {
	var params acp.PromptParams
	_ = json.Unmarshal(msg.Params, &params)
	promptText := ""
	if len(params.Prompt) > 0 {
		promptText = params.Prompt[0].Text
	}

	switch promptText {
	case "crash-now":
		os.Exit(3)
	case "slow-cancel":
		emitHelperUpdate(enc, sessionID, acp.SessionUpdateDetail{
			SessionUpdate: "agent_message_chunk",
			Content:       &acp.ContentBlock{Type: "text", Text: "waiting-cancel"},
		})
		for sc.Scan() {
			var next helperRPCFrame
			if json.Unmarshal(sc.Bytes(), &next) == nil && next.Method == acp.MethodSessionCancel {
				*cancelCount++
				_ = enc.Encode(map[string]any{
					"jsonrpc": acp.JSONRPCVersion, "id": msg.ID,
					"result": acp.PromptResult{StopReason: "cancelled"},
				})
				return
			}
		}
		return
	case "hang-ignore-cancel":
		sigCh := make(chan os.Signal, 2)
		signal.Notify(sigCh, syscall.SIGTERM)
		emitHelperUpdate(enc, sessionID, acp.SessionUpdateDetail{
			SessionUpdate: "agent_message_chunk",
			Content:       &acp.ContentBlock{Type: "text", Text: "hanging-forever"},
		})
		select {}
	}

	metaBytes, _ := json.Marshal(warmTurnMeta{
		PID: os.Getpid(), InitCount: initCount, SessionCount: sessionCount,
		PromptCount: promptCount, CancelCount: *cancelCount, SessionID: sessionID, Prompt: promptText,
	})
	emitHelperUpdate(enc, sessionID, acp.SessionUpdateDetail{
		SessionUpdate: "agent_message_chunk",
		Content:       &acp.ContentBlock{Type: "text", Text: string(metaBytes)},
	})
	res := acp.PromptResult{StopReason: "end_turn"}
	if promptText == "high-usage-rot" {
		res.Usage = json.RawMessage(`{"input_tokens":850,"output_tokens":50}`)
	}
	_ = enc.Encode(map[string]any{
		"jsonrpc": acp.JSONRPCVersion, "id": msg.ID, "result": res,
	})
}
