package coordinator

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"vernier/internal/coordinator/acp"
)

type LoopMiningFormat string

const (
	LoopMiningEpisode    LoopMiningFormat = "episode_trace"
	LoopMiningProvider   LoopMiningFormat = "provider_jsonl"
	maxLoopMineLineBytes                  = 1 << 20
)

// LoopMiningInput is one physical run. Its reader is consumed once, in event order.
type LoopMiningInput struct {
	Format LoopMiningFormat
	Reader io.Reader
}

type loopMineRun struct {
	coverage    loopMineCoverage
	counts      LoopMiningEvidence
	occurrences map[loopMineKey]int
}

func (r *loopMineRun) read(input LoopMiningInput) error {
	if input.Reader == nil {
		return errors.New("loop mining input requires a reader")
	}
	switch input.Format {
	case LoopMiningEpisode:
		return r.readEpisode(input.Reader)
	case LoopMiningProvider:
		return r.readProvider(input.Reader)
	default:
		return errors.New("unsupported loop mining input format")
	}
}

func (r *loopMineRun) readEpisode(reader io.Reader) error {
	// Compact exports are at most 8 KiB. Allow additional room for pretty-printed exports.
	raw, err := io.ReadAll(io.LimitReader(reader, maxLoopMineLineBytes+1))
	if err != nil {
		return errors.New("could not read episode trace")
	}
	var trace EpisodeTrace
	if len(raw) > maxLoopMineLineBytes || json.Unmarshal(raw, &trace) != nil {
		return errors.New("invalid episode trace JSON")
	}
	if trace.SchemaVersion != EpisodeSchemaVersion {
		return errors.New("unsupported episode trace schema version")
	}
	r.coverage = episodeMineCoverage(trace)
	r.observeEpisode(trace)
	return nil
}

func (r *loopMineRun) readProvider(reader io.Reader) error {
	r.coverage = mineProvider
	br := bufio.NewReader(reader)
	replay := newLoopProviderReplay()
	for {
		line, overflow, err := readBoundedLine(br, maxLoopMineLineBytes)
		switch {
		case overflow != nil:
			r.counts.MalformedLines++
			r.coverage = mineProviderPartial
			r.finishProviderSegment(replay)
			replay = newLoopProviderReplay()
		case line != "":
			switch replay.readLine(line) {
			case mineMalformed:
				r.counts.MalformedLines++
				r.coverage = mineProviderPartial
				r.finishProviderSegment(replay)
				replay = newLoopProviderReplay()
			case mineTruncated:
				r.coverage = mineProviderPartial
				r.finishProviderSegment(replay)
				replay = newLoopProviderReplay()
			case mineIgnored:
				r.counts.IgnoredLines++
			}
		}
		if errors.Is(err, io.EOF) {
			r.finishProviderSegment(replay)
			return nil
		}
		if err != nil {
			return errors.New("could not read provider log")
		}
	}
}

type loopMineLine uint8

const (
	mineObserved loopMineLine = iota
	mineIgnored
	mineMalformed
	mineTruncated
	mineBlank
)

type loopProviderReplay struct {
	calls  []*loopMineCall
	byID   map[string]*loopMineCall
	codex  LineParser
	claude LineParser // Also normalizes agy step updates.
	acp    *acpCallEvidence
}

func newLoopProviderReplay() *loopProviderReplay {
	r := &loopProviderReplay{
		byID:   make(map[string]*loopMineCall),
		codex:  NewLineParser(ParserCodexJSONL),
		claude: NewLineParser(ParserClaudeJSONL),
	}
	r.acp = newACPCallEvidence(StartProcessOptions{OnEvent: func(ev ParsedEvent) {
		// ACP replay can infer loop labels from its local observation window.
		// Mine the underlying tool outcomes and separately logged decisions.
		if ev.Tool != nil && ev.Tool.Loop != nil && ev.Tool.Loop.Pattern() != "" {
			ev.Tool.Loop = nil
		}
		r.observe(ev)
	}})
	return r
}

func (r *loopProviderReplay) readLine(line string) loopMineLine {
	line = strings.TrimSpace(line)
	if line == "" {
		return mineBlank
	}
	if line == "[coordinator] log file size limit reached; further output truncated" ||
		strings.HasSuffix(line, " [truncated]") {
		return mineTruncated
	}
	stream, prefixed := StreamStdout, false
	if payload, ok := strings.CutPrefix(line, "[out] "); ok {
		line, prefixed = payload, true
	} else if payload, ok := strings.CutPrefix(line, "[err] "); ok {
		line, stream, prefixed = payload, StreamStderr, true
	} else if line == "[out]" || line == "[err]" {
		return mineBlank
	}
	line = strings.TrimSpace(line)
	if payload, ok := strings.CutPrefix(line, "[acp:gatekeeper] "); ok {
		return r.readGatekeeper(payload)
	}
	if strings.HasPrefix(line, "[acp:transport] ") {
		r.observe(ParsedEvent{Kind: EventError})
		return mineObserved
	}
	if prefixed && !strings.HasPrefix(line, "{") && !json.Valid([]byte(line)) {
		return mineIgnored
	}
	var obj map[string]any
	if json.Unmarshal([]byte(line), &obj) != nil || obj == nil {
		return mineMalformed
	}
	return r.readObject(obj, stream, line)
}

func (r *loopProviderReplay) readObject(obj map[string]any, stream StreamKind, line string) loopMineLine {
	if stringField(obj, "method") == acp.MethodSessionUpdate {
		return r.readACP(obj["params"])
	}
	if _, ok := obj["sessionUpdate"]; ok {
		return r.readACP(acp.SessionUpdate{SessionID: stringField(obj, "sessionId"), Update: json.RawMessage(line)})
	}
	if _, ok := obj["update"]; ok {
		return r.readACP(obj)
	}
	var parser LineParser
	switch strings.ToLower(stringField(obj, "type")) {
	case "item.started", "item.updated", "item.completed", "turn.failed", "error":
		parser = r.codex
	case "assistant", "user", "stream_event", "step_update", "result":
		parser = r.claude
	default:
		if mapField(obj, "step_update") != nil || mapField(obj, "result") != nil {
			parser = r.claude
		}
	}
	if parser == nil {
		return mineIgnored
	}
	observed := false
	for _, event := range ParseLineEvents(parser, stream, line) {
		if r.observe(event) {
			observed = true
		}
	}
	if observed {
		return mineObserved
	}
	return mineIgnored
}

func (r *loopProviderReplay) readACP(payload any) loopMineLine {
	update, ok := payload.(acp.SessionUpdate)
	if !ok {
		wire, err := json.Marshal(payload)
		if err != nil || json.Unmarshal(wire, &update) != nil {
			return mineMalformed
		}
	}
	var detail struct {
		SessionUpdate string `json:"sessionUpdate"`
	}
	if json.Unmarshal(update.Update, &detail) != nil || strings.TrimSpace(detail.SessionUpdate) == "" {
		return mineMalformed
	}
	switch strings.ToLower(strings.TrimSpace(detail.SessionUpdate)) {
	case "tool_call", "tool_call_update":
		var tool struct {
			acp.SessionUpdateDetail
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(update.Update, &tool) != nil {
			return mineMalformed
		}
		r.acp.onUpdate(update)
		return mineObserved
	default:
		return mineIgnored
	}
}

func (r *loopProviderReplay) readGatekeeper(payload string) loopMineLine {
	// The logger writes these fields before any free-form path or command text.
	fields := strings.Fields(payload)
	if len(fields) < 3 {
		return mineMalformed
	}
	decision, decisionOK := strings.CutPrefix(fields[0], "decision=")
	reason, reasonOK := strings.CutPrefix(fields[1], "reason=")
	tool, toolOK := strings.CutPrefix(fields[2], "tool=")
	if !decisionOK || !reasonOK || !toolOK {
		return mineMalformed
	}
	switch decision {
	case acp.PermissionKindAllowOnce, acp.PermissionKindAllowAlways:
		return mineIgnored
	case acp.PermissionKindRejectOnce, acp.PermissionKindRejectAlways:
		entry := acp.AuditEntry{Decision: decision, Reason: reason, ToolKind: tool}
		if len(fields) > 3 {
			entry.ToolCallID, _ = strings.CutPrefix(fields[3], "call=")
		}
		r.acp.onDecision(entry)
		return mineObserved
	default:
		return mineMalformed
	}
}
