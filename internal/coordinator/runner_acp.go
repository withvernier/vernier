package coordinator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"vernier/internal/coordinator/acp"
)

const acpCancelBudget = 200 * time.Millisecond

func isACPProfile(profile RunnerProfile) bool {
	return strings.EqualFold(strings.TrimSpace(profile.Parser), ParserACP) ||
		strings.EqualFold(strings.TrimSpace(profile.PromptMode), PromptModeACP)
}

func startACPProcess(parentCtx context.Context, opts StartProcessOptions) (*ManagedProcess, error) {
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	grace := opts.StopGrace
	if grace <= 0 {
		grace = DefaultStopGrace
	}

	binary, args, env, cleanup, err := prepareACPCommand(opts)
	if err != nil {
		return nil, err
	}
	cmd, stdinPipe, stdoutPipe, stderrPipe, err := spawnACPSubprocess(binary, args, opts.WorkDir, env)
	if err != nil {
		return nil, err
	}

	pid, pgid := cmd.Process.Pid, cmd.Process.Pid
	if resolved, pgErr := syscall.Getpgid(pid); pgErr == nil && resolved > 0 {
		pgid = resolved
	}

	policy := acp.DefaultGatekeeperPolicy(opts.WorkDir, opts.AllowedPaths...)
	policy.OnDecision = func(entry acp.AuditEntry) {
		if opts.OnRawLine != nil {
			opts.OnRawLine(StreamStderr, formatACPGatekeeperDecision(entry))
		}
		if opts.OnEvent != nil {
			opts.OnEvent(gatekeeperDecisionEvent(entry))
		}
	}
	gk := acp.NewGatekeeper(policy)
	runCtx, cancel := context.WithCancel(parentCtx)
	mp := &ManagedProcess{
		cleanupContainer: cleanup, cmd: cmd, cancel: cancel, pid: pid, pgid: pgid,
		startedAt: time.Now().UTC(), grace: grace, acpGatekeeper: gk, done: make(chan struct{}),
	}
	mp.acpClient = acp.NewClient(
		stdoutPipe, stdinPipe, acp.WithGatekeeper(gk),
		acp.WithOnUpdate(func(upd acp.SessionUpdate) { handleACPUpdate(upd, opts.OnRawLine, opts.OnEvent) }),
		acp.WithOnReadError(func(readErr error) {
			if readErr != nil && opts.OnRawLine != nil && !mp.isACPClosing() {
				opts.OnRawLine(StreamStderr, "[acp:transport] "+readErr.Error())
			}
		}),
	)

	var stderrWG sync.WaitGroup
	stderrWG.Go(func() {
		_ = ScanStream(stderrPipe, StreamStderr, textLineParser{}, opts.MaxLineBytes, func(ev ParsedEvent) {
			if opts.OnRawLine != nil {
				opts.OnRawLine(StreamStderr, ev.RawLine)
			}
			if opts.OnEvent != nil {
				opts.OnEvent(ev)
			}
		})
	})
	go func() {
		sessionID, protoErr := mp.executeACPProtocol(runCtx, opts)
		mp.finishACPProcess(parentCtx, runCtx, stdinPipe, &stderrWG, sessionID, protoErr)
	}()
	return mp, nil
}

func prepareACPCommand(opts StartProcessOptions) (string, []string, []string, func(), error) {
	binary := firstNonEmpty(opts.Binary, opts.Profile.Binary)
	if binary == "" {
		return "", nil, nil, nil, errors.New("runner binary is required")
	}
	args := slices.Clone(opts.Profile.Args)
	env := BuildAgentEnv(opts.Profile, opts.ExtraEnv, opts.LookupEnv)
	var cleanup func()
	if opts.Isolation != nil {
		if !filepath.IsAbs(opts.Binary) || filepath.Base(opts.Binary) != "docker" {
			return "", nil, nil, nil, errors.New("isolation: Docker CLI required")
		}
		var err error
		if args, cleanup, err = isolatedCommand(opts, args); err != nil {
			return "", nil, nil, nil, err
		}
		env = dockerClientEnv()
	}
	return binary, args, env, cleanup, nil
}

func spawnACPSubprocess(binary string, args []string, workDir string, env []string) (*exec.Cmd, io.WriteCloser, io.ReadCloser, io.ReadCloser, error) {
	cmd := exec.Command(binary, args...)
	cmd.Dir, cmd.Env = workDir, env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var stdinPipe io.WriteCloser
	var stdoutPipe, stderrPipe io.ReadCloser
	ok := false
	defer func() {
		if ok {
			return
		}
		for _, c := range []io.Closer{stdinPipe, stdoutPipe, stderrPipe} {
			if c != nil {
				_ = c.Close()
			}
		}
	}()
	var err error
	if stdinPipe, err = cmd.StdinPipe(); err != nil {
		return nil, nil, nil, nil, fmt.Errorf("acp stdin pipe: %w", err)
	}
	if stdoutPipe, err = cmd.StdoutPipe(); err != nil {
		return nil, nil, nil, nil, fmt.Errorf("acp stdout pipe: %w", err)
	}
	if stderrPipe, err = cmd.StderrPipe(); err != nil {
		return nil, nil, nil, nil, fmt.Errorf("acp stderr pipe: %w", err)
	}
	if err = cmd.Start(); err != nil {
		return nil, nil, nil, nil, fmt.Errorf("start %s: %w", binary, err)
	}
	ok = true
	return cmd, stdinPipe, stdoutPipe, stderrPipe, nil
}

func (p *ManagedProcess) executeACPProtocol(runCtx context.Context, opts StartProcessOptions) (string, error) {
	initParams := acp.InitializeParams{
		ProtocolVersion: acp.ProtocolVersion,
		ClientInfo:      &acp.ClientInfo{Name: "vernier-coordinator", Version: "1.0.0"},
	}
	if _, err := p.acpClient.Initialize(runCtx, initParams); err != nil {
		return "", err
	}
	sessRes, err := p.acpClient.NewSession(runCtx, acp.NewSessionParams{Cwd: opts.WorkDir, MCPServers: opts.MCPServers})
	if err != nil {
		return "", err
	}
	sessionID := strings.TrimSpace(sessRes.SessionID)
	p.mu.Lock()
	p.acpSessionID = sessionID
	p.mu.Unlock()
	if sessionID != "" && opts.OnEvent != nil {
		opts.OnEvent(ParsedEvent{
			Timestamp: time.Now().UTC(), Stream: StreamStdout, Kind: EventProgress,
			SessionID: sessionID, Summary: "acp session started: " + sessionID,
		})
	}
	promptRes, err := p.acpClient.Prompt(runCtx, acp.PromptParams{
		SessionID: sessionID, Prompt: []acp.ContentBlock{acp.TextBlock(opts.Prompt)},
	})
	if err != nil {
		return sessionID, err
	}
	if opts.OnEvent != nil {
		opts.OnEvent(ParsedEvent{
			Timestamp: time.Now().UTC(), Stream: StreamStdout, Kind: EventResult,
			SessionID: sessionID, Summary: firstNonEmpty(promptRes.StopReason, "end_turn"),
			Done: true, Usage: parseACPUsage(promptRes.Usage),
		})
	}
	return sessionID, nil
}

func (p *ManagedProcess) finishACPProcess(
	parentCtx, runCtx context.Context, stdinPipe io.Closer, stderrWG *sync.WaitGroup, sessionID string, protoErr error,
) {
	p.mu.Lock()
	p.acpClosing = true
	stopped, grace := p.stopRequested, p.grace
	if p.stopGrace > 0 {
		grace = p.stopGrace
	}
	p.mu.Unlock()

	if protoErr != nil && !stopped && sessionID != "" && parentCtx.Err() != nil {
		p.cancelACPSessionBestEffort(sessionID, grace)
	}
	stderrDone := make(chan struct{})
	go func() { stderrWG.Wait(); close(stderrDone) }()

	if protoErr == nil && !stopped && runCtx.Err() == nil {
		_ = stdinPipe.Close()
		waitClosedWithin(p.acpClient.Done(), grace)
	}
	_ = p.acpClient.Close()

	waitWin := grace
	if stopped || runCtx.Err() != nil {
		waitWin = 0
	} else if protoErr != nil {
		waitWin = min(grace, acpCancelBudget)
	}
	if !waitClosedWithin(stderrDone, waitWin) {
		_ = signalProcessGroup(p.pgid, syscall.SIGTERM)
		if !waitClosedWithin(stderrDone, grace) {
			_ = signalProcessGroup(p.pgid, syscall.SIGKILL)
			<-stderrDone
		}
	}

	waitErr := p.cmd.Wait()
	if (waitErr != nil || protoErr != nil) && p.cleanupContainer != nil {
		p.cleanupContainer()
	}
	endedAt := time.Now().UTC()
	p.cancel()

	finalErr, exitCode := resolveACPExit(protoErr, waitErr)
	timedOut := errors.Is(protoErr, context.DeadlineExceeded) || errors.Is(parentCtx.Err(), context.DeadlineExceeded)
	p.mu.Lock()
	p.result = RunResult{
		ExitCode: exitCode, Err: finalErr, StartedAt: p.startedAt, EndedAt: endedAt,
		Duration: endedAt.Sub(p.startedAt), Stopped: p.stopRequested, TimedOut: timedOut,
	}
	p.mu.Unlock()
	close(p.done)
}

func (p *ManagedProcess) cancelACPSessionBestEffort(sessionID string, grace time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), min(grace, acpCancelBudget))
	defer cancel()
	_ = p.acpClient.Cancel(ctx, sessionID)
}

func (p *ManagedProcess) isACPClosing() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.acpClosing
}

func (p *ManagedProcess) stopACP(ctx context.Context, grace time.Duration) error {
	p.mu.Lock()
	p.stopRequested = true
	if grace > 0 {
		p.stopGrace = grace
	}
	canCancel := p.acpClient != nil && !p.acpClosing && p.acpSessionID != ""
	sid, pgid := p.acpSessionID, p.pgid
	p.mu.Unlock()
	if waitClosedWithin(p.done, 0) {
		return nil
	}
	if canCancel {
		p.cancelACPSessionBestEffort(sid, grace)
	}
	p.cancel()
	timer := time.NewTimer(grace + 2*time.Second)
	defer timer.Stop()
	var fallbackErr error
	select {
	case <-p.done:
		return nil
	case <-ctx.Done():
		fallbackErr = ctx.Err()
	case <-timer.C:
		fallbackErr = fmt.Errorf("process group %d did not exit after SIGKILL", pgid)
	}
	_ = signalProcessGroup(pgid, syscall.SIGKILL)
	if waitClosedWithin(p.done, 2*time.Second) {
		return nil
	}
	return fallbackErr
}

func waitClosedWithin(ch <-chan struct{}, d time.Duration) bool {
	if d <= 0 {
		select {
		case <-ch:
			return true
		default:
			return false
		}
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ch:
		return true
	case <-timer.C:
		return false
	}
}

func resolveACPExit(protoErr, waitErr error) (error, int) {
	exitCode := 0
	if waitErr != nil {
		exitCode = -1
		if exitErr, ok := errors.AsType[*exec.ExitError](waitErr); ok {
			exitCode = exitErr.ExitCode()
		}
	}
	if protoErr != nil {
		if exitCode == 0 {
			exitCode = -1
		}
		return protoErr, exitCode
	}
	return waitErr, exitCode
}

func handleACPUpdate(upd acp.SessionUpdate, onRawLine func(StreamKind, string), onEvent func(ParsedEvent)) {
	rawLine := string(bytes.TrimSpace(upd.Update))
	if rawLine == "" {
		if encoded, err := json.Marshal(upd); err == nil {
			rawLine = string(encoded)
		}
	}
	if onRawLine != nil && rawLine != "" {
		onRawLine(StreamStdout, rawLine)
	}
	if onEvent == nil {
		return
	}
	ev := ParsedEvent{
		Timestamp: time.Now().UTC(), Stream: StreamStdout, Kind: EventProgress,
		SessionID: strings.TrimSpace(upd.SessionID), RawLine: rawLine,
	}
	detail, err := upd.DecodeDetail()
	if err != nil {
		ev.Summary = truncateSummary(rawLine)
		onEvent(ev)
		return
	}
	text := ""
	if detail.Content != nil {
		text = detail.Content.Text
	}
	switch strings.ToLower(strings.TrimSpace(detail.SessionUpdate)) {
	case "agent_message_chunk":
		ev.Kind, ev.Delta, ev.Summary = EventDelta, text, truncateSummary(strings.TrimSpace(text))
	case "agent_message":
		ev.Kind, ev.Delta, ev.Summary = EventText, text, truncateSummary(strings.TrimSpace(text))
	case "agent_thought_chunk", "agent_thought":
		ev.Kind, ev.Delta, ev.Summary = EventThinking, text, truncateSummary(strings.TrimSpace(text))
	case "tool_call":
		ev.Kind, ev.ToolName = EventToolStart, firstNonEmpty(detail.Kind, detail.Title, "tool")
		ev.Tool = buildACPToolEvent(detail, "")
		ev.Summary = truncateSummary(firstNonEmpty(detail.Title, detail.Kind, detail.ToolCallID, "tool_call"))
	case "tool_call_update":
		ev.ToolName = firstNonEmpty(detail.Kind, detail.Title, "tool")
		status := strings.ToLower(strings.TrimSpace(detail.Status))
		if slices.Contains([]string{"completed", "done", "success"}, status) {
			ev.Kind = EventToolEnd
		} else if slices.Contains([]string{"failed", "error", "cancelled", "rejected"}, status) {
			ev.Kind, ev.IsError = EventToolEnd, true
		}
		ev.Tool = buildACPToolEvent(detail, status)
		ev.Summary = truncateSummary(firstNonEmpty(detail.Title, status, detail.Kind, detail.ToolCallID, "tool_call_update"))
	default:
		ev.Summary = truncateSummary(firstNonEmpty(detail.Title, detail.Status, detail.SessionUpdate, "session_update"))
	}
	onEvent(ev)
}

func gatekeeperDecisionEvent(entry acp.AuditEntry) ParsedEvent {
	ts := entry.Timestamp
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	toolName := firstNonEmpty(entry.ToolKind, entry.Title, "tool")
	kind := EventProgress
	denyCode := ""
	if !entry.Allowed {
		kind = EventToolEnd
		denyCode = entry.Reason
	}
	return ParsedEvent{
		Timestamp: ts,
		Stream:    StreamStderr,
		Kind:      kind,
		SessionID: strings.TrimSpace(entry.SessionID),
		ToolName:  toolName,
		Summary:   formatACPGatekeeperDecision(entry),
		IsError:   !entry.Allowed,
		Tool: &ToolEvent{
			CallID:   entry.ToolCallID,
			Action:   normalizeToolAction(entry.ToolKind),
			ToolName: toolName,
			Paths:    slices.Clone(entry.Paths),
			Command:  entry.Command,
			Denied:   !entry.Allowed,
			DenyCode: denyCode,
		},
	}
}

func buildACPToolEvent(detail acp.SessionUpdateDetail, status string) *ToolEvent {
	toolName := firstNonEmpty(detail.Kind, detail.Title, "tool")
	action := normalizeToolAction(firstNonEmpty(detail.Kind, detail.Title))
	te := &ToolEvent{
		CallID:   detail.ToolCallID,
		Action:   action,
		ToolName: toolName,
		Paths:    detail.ExtractPaths(),
		Command:  detail.ExtractCommand(action == "exec"),
	}
	if status == "rejected" {
		te.Denied = true
		te.DenyCode = "rejected"
	}
	return te
}

func formatACPGatekeeperDecision(entry acp.AuditEntry) string {
	parts := []string{fmt.Sprintf("[acp:gatekeeper] decision=%s reason=%s tool=%s", entry.Decision, entry.Reason, entry.ToolKind)}
	if entry.ToolCallID != "" {
		parts = append(parts, "call="+entry.ToolCallID)
	}
	if len(entry.Paths) > 0 {
		parts = append(parts, "paths="+strings.Join(entry.Paths, ","))
	}
	if entry.Command != "" {
		parts = append(parts, fmt.Sprintf("cmd=%q", truncateSummary(entry.Command)))
	}
	if entry.LoopDetected {
		parts = append(parts, "loop=true")
	}
	return strings.Join(parts, " ")
}

func parseACPUsage(raw json.RawMessage) *TokenUsage {
	var obj map[string]any
	if len(bytes.TrimSpace(raw)) == 0 || json.Unmarshal(raw, &obj) != nil || obj == nil {
		return nil
	}
	if u := extractTokenUsage(map[string]any{"usage": obj}); u != nil {
		u.Cumulative = true
		return u
	}
	return nil
}
