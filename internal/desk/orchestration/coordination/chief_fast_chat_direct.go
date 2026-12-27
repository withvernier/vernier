package coordination

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/pgops"
)

const (
	defaultDirectAnthropicModel = "claude-haiku-4-5"
	defaultDirectOpenAIModel    = "gpt-4.1-mini"
	defaultDirectGeminiModel    = "gemini-2.5-flash"
)

// DirectFastChatClient abstracts coordinator.LLMClient for Tier-1 HTTPS SSE Fast Chat.
type DirectFastChatClient interface {
	Complete(ctx context.Context, req coordinator.LLMRequest) (coordinator.LLMResponse, error)
}

type directFastChatEntry struct {
	profileID string
	client    DirectFastChatClient
}

var directFastChatRegistry sync.Map // map[*ChiefEngine]directFastChatEntry

// SetDirectFastChatLLMConfig validates and binds a direct HTTPS SSE LLM client to ChiefEngine.
// Passing an empty Provider clears the explicit override.
func (e *ChiefEngine) SetDirectFastChatLLMConfig(cfg coordinator.LLMClientConfig) error {
	if e == nil {
		return errors.New("chief engine is nil")
	}
	if strings.TrimSpace(string(cfg.Provider)) == "" {
		directFastChatRegistry.Delete(e)
		return nil
	}
	client, err := coordinator.NewLLMClient(cfg)
	if err != nil {
		return err
	}
	profileID := formatDirectFastChatProfileID(cfg.Provider, cfg.Model)
	directFastChatRegistry.Store(e, directFastChatEntry{profileID: profileID, client: client})
	return nil
}

// SetDirectFastChatLLMClient binds a custom DirectFastChatClient (or clears it when client is nil).
func (e *ChiefEngine) SetDirectFastChatLLMClient(profileID string, client DirectFastChatClient) {
	if e == nil {
		return
	}
	if client == nil {
		directFastChatRegistry.Delete(e)
		return
	}
	pid := strings.TrimSpace(profileID)
	if pid == "" {
		pid = "direct-llm"
	}
	directFastChatRegistry.Store(e, directFastChatEntry{profileID: pid, client: client})
}

func formatDirectFastChatProfileID(provider coordinator.LLMProvider, model string) string {
	p := strings.ToLower(strings.TrimSpace(string(provider)))
	m := strings.TrimSpace(model)
	if m == "" {
		return "direct-" + p
	}
	return fmt.Sprintf("direct-%s/%s", p, m)
}

// ResolveDirectFastChatConfigFromLookup derives a Tier-1 direct HTTPS SSE LLMClientConfig
// from provider API keys and preferred Chief profile without mutating process state.
func ResolveDirectFastChatConfigFromLookup(lookup func(string) (string, bool), chiefProfile string) (coordinator.LLMClientConfig, bool) {
	if lookup == nil {
		return coordinator.LLMClientConfig{}, false
	}
	get := func(key string) string {
		v, ok := lookup(key)
		if !ok {
			return ""
		}
		return strings.TrimSpace(v)
	}
	type candidate struct {
		provider coordinator.LLMProvider
		keyVar   string
		modelVar string
		defModel string
	}
	anthropic := candidate{coordinator.LLMProviderAnthropic, "ANTHROPIC_API_KEY", "VRN_FAST_CHAT_ANTHROPIC_MODEL", defaultDirectAnthropicModel}
	openai := candidate{coordinator.LLMProviderOpenAI, "OPENAI_API_KEY", "VRN_FAST_CHAT_OPENAI_MODEL", defaultDirectOpenAIModel}
	gemini := candidate{coordinator.LLMProviderGemini, "GEMINI_API_KEY", "VRN_FAST_CHAT_GEMINI_MODEL", defaultDirectGeminiModel}

	cur := strings.ToLower(strings.TrimSpace(chiefProfile))
	var order []candidate
	switch {
	case strings.HasPrefix(cur, "claude"):
		order = []candidate{anthropic, openai, gemini}
	case strings.HasPrefix(cur, "codex"), strings.HasPrefix(cur, "openai"), strings.HasPrefix(cur, "gpt"):
		order = []candidate{openai, anthropic, gemini}
	case strings.HasPrefix(cur, "agy"), strings.HasPrefix(cur, "gemini"):
		order = []candidate{gemini, anthropic, openai}
	default:
		order = []candidate{anthropic, openai, gemini}
	}

	for _, c := range order {
		apiKey := get(c.keyVar)
		if apiKey == "" {
			continue
		}
		model := get(c.modelVar)
		if model == "" {
			model = c.defModel
		}
		return coordinator.LLMClientConfig{
			Provider:       c.provider,
			APIKey:         apiKey,
			Model:          model,
			RequestTimeout: coordinator.DefaultChiefFastChatTimeout,
		}, true
	}
	return coordinator.LLMClientConfig{}, false
}

func (e *ChiefEngine) resolveDirectFastChatClient(chiefProfile string) (string, DirectFastChatClient, bool) {
	if e == nil {
		return "", nil, false
	}
	if raw, ok := directFastChatRegistry.Load(e); ok {
		entry := raw.(directFastChatEntry)
		if entry.client != nil {
			return entry.profileID, entry.client, true
		}
	}
	// Only auto-probe host API keys when running the real CLI executor so mocked
	// CLI unit tests never depend on developer shell environment variables.
	if _, isCLI := e.resolveExecutor().(coordinator.ChiefCLIExecutor); !isCLI {
		return "", nil, false
	}
	cfg, ok := ResolveDirectFastChatConfigFromLookup(os.LookupEnv, chiefProfile)
	if !ok {
		return "", nil, false
	}
	client, err := coordinator.NewLLMClient(cfg)
	if err != nil {
		pgops.LogNonFatalErr("chief.fast_chat_direct.new_client", err)
		return "", nil, false
	}
	return formatDirectFastChatProfileID(cfg.Provider, cfg.Model), client, true
}

func (e *ChiefEngine) tryExecuteDirectFastChat(
	ctx context.Context, q *dbgen.Queries, snap ChiefStateSnapshot, sess dbgen.CoordinatorSession,
	batch coordinator.CoalescedBatch, instr string, pktRaw []byte, prompt string,
) (dbgen.CoordinatorTurn, bool, error) {
	directProfileID, client, ok := e.resolveDirectFastChatClient(snap.ChiefSettings.ChiefProfile)
	if !ok || client == nil {
		return dbgen.CoordinatorTurn{}, false, nil
	}

	kindsJSON, kErr := json.Marshal(batch.TriggerKinds)
	pgops.LogNonFatalErr("chief.fast_chat_direct.marshal_trigger_kinds", kErr)

	turn, err := q.CoordinatorChiefInsertTurn(ctx, dbgen.CoordinatorChiefInsertTurnParams{
		SessionID:           sess.ID,
		TriggerBatchID:      batch.BatchID,
		TriggerKinds:        kindsJSON,
		TriggerRev:          batch.TriggerRev,
		InputDigest:         snap.StateDigest,
		PacketBytes:         int32(len(pktRaw)),
		OperatorInstruction: coord.TruncateOperatorInstruction(instr),
	})
	if err != nil {
		return dbgen.CoordinatorTurn{}, false, nil
	}

	turnCtx, cancelTurn := context.WithCancel(ctx)
	defer cancelTurn()

	hub := e.streamHub()
	hub.BeginTurn(turn.ID, sess.ID, directProfileID, cancelTurn)

	startedAt := time.Now()
	resp, llmErr := client.Complete(turnCtx, coordinator.LLMRequest{
		Prompt:  prompt,
		Timeout: coordinator.DefaultChiefFastChatTimeout,
		OnDelta: func(delta string) {
			if delta == "" {
				return
			}
			hub.ObserveEvent(turn.ID, coordinator.ParsedEvent{
				Kind:   coordinator.EventDelta,
				Stream: coordinator.StreamStdout,
				Delta:  delta,
			})
		},
	})
	execRes := coordinator.ChiefExecResult{
		Output:    resp.Text,
		RawOutput: resp.Text,
		Usage: coordinator.TokenUsage{
			Model:        resp.Model,
			InputTokens:  resp.Usage.InputTokens,
			OutputTokens: resp.Usage.OutputTokens,
			CachedTokens: resp.Usage.CachedTokens,
		},
	}
	rawBlobSHA := e.storeRawOutputBestEffort(ctx, q, resp.Text)

	if IsChiefTurnCancelled(turnCtx, llmErr) {
		st, errMsg := chiefTurnFailureStatusAndMessage(llmErr, true, false)
		e.recordChiefTurnTelemetry(ctx, fastChatActorKind, directProfileID, st, execRes, llmErr, time.Since(startedAt))
		_, fErr := q.CoordinatorChiefFinishTurn(ctx, dbgen.CoordinatorChiefFinishTurnParams{
			ID:                  turn.ID,
			Status:              st,
			ErrorMessage:        errMsg,
			RawOutputBlobSha256: rawBlobSHA,
		})
		pgops.LogNonFatalErr("chief.fast_chat_direct.finish_cancelled", fErr)
		hub.FinishTurn(turn.ID, st, "", errMsg)
		return dbgen.CoordinatorTurn{}, true, deskkit.Problem(errMsg)
	}

	replyText := extractFastChatReply(resp.Text)
	if llmErr != nil || replyText == "" {
		st, errMsg := chiefTurnFailureStatusAndMessage(llmErr, false, errors.Is(llmErr, context.DeadlineExceeded))
		telErr := llmErr
		if strings.TrimSpace(errMsg) == "" {
			errMsg = "пустой ответ в режиме Direct Fast Chat"
		}
		if telErr == nil {
			telErr = errors.New(errMsg)
		}
		e.recordChiefTurnTelemetry(ctx, fastChatActorKind, directProfileID, st, execRes, telErr, time.Since(startedAt))
		_, fErr := q.CoordinatorChiefFinishTurn(ctx, dbgen.CoordinatorChiefFinishTurnParams{
			ID:                  turn.ID,
			Status:              st,
			ErrorMessage:        errMsg,
			RawOutputBlobSha256: rawBlobSHA,
		})
		pgops.LogNonFatalErr("chief.fast_chat_direct.finish_fallback", fErr)
		hub.FinishTurn(turn.ID, st, "", errMsg)
		return dbgen.CoordinatorTurn{}, false, nil
	}

	e.recordChiefTurnTelemetry(ctx, fastChatActorKind, directProfileID, coordinator.TurnStatusCompleted, execRes, nil, time.Since(startedAt))
	finished, err := q.CoordinatorChiefFinishTurn(ctx, dbgen.CoordinatorChiefFinishTurnParams{
		ID:                  turn.ID,
		Status:              coordinator.TurnStatusCompleted,
		TurnSummary:         replyText,
		RawOutputBlobSha256: rawBlobSHA,
	})
	if err != nil {
		hub.FinishTurn(turn.ID, coordinator.TurnStatusFailed, "", err.Error())
		return turn, true, err
	}
	hub.FinishTurn(turn.ID, coordinator.TurnStatusCompleted, replyText, "")
	e.app.PublishEvent(StreamEvent{Rev: snap.Rev, Kind: "coordinator_turn", Request: finished.ID, Private: true})
	return finished, true, nil
}
