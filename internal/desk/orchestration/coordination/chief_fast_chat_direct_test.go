package coordination_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/orchestration/coordination"
)

func TestChiefFastChatDirectSSESuccessStreamsToHubAndBypassesCLI(t *testing.T) {
	f := newChiefFixture(t)
	sess := seedFastChatSessionWithTurn(t, f, "main-direct-cli-sess")

	// Mock real OpenAI-compatible HTTPS/loopback SSE server consumed by coordinator.LLMClient.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-test-direct-key" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		chunks := []string{
			`data: {"model":"gpt-4.1-mini","choices":[{"delta":{"content":"Очередь чиста: "}}]}`,
			`data: {"model":"gpt-4.1-mini","choices":[{"delta":{"content":"в работе VRN-1298 R2."}}]}`,
			`data: {"model":"gpt-4.1-mini","choices":[{"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":140,"completion_tokens":28}}`,
			`data: [DONE]`,
		}
		for _, line := range chunks {
			_, _ = fmt.Fprintf(w, "%s\n\n", line)
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	defer srv.Close()

	cliExec := &stubChiefExecutor{fn: func(_ context.Context, _ coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		t.Error("CLI executor must not be called when Direct Fast Chat succeeds")
		return coordinator.ChiefExecResult{Output: "cli-fallback"}, nil
	}}
	f.app.coordination().SetCoordinatorChiefExecutor(cliExec)

	eng := f.app.coordination().ChiefEngine()
	if err := eng.SetDirectFastChatLLMConfig(coordinator.LLMClientConfig{
		Provider:          coordinator.LLMProviderOpenAI,
		APIKey:            "sk-test-direct-key",
		Model:             "gpt-4.1-mini",
		BaseURL:           srv.URL,
		AllowInsecureHTTP: true,
		RequestTimeout:    5 * time.Second,
	}); err != nil {
		t.Fatalf("SetDirectFastChatLLMConfig: %v", err)
	}
	defer eng.SetDirectFastChatLLMClient("", nil)

	resp, err := eng.Wake(t.Context(), coordination.CoordinatorChiefWakeRequest{
		Instruction:   "что сейчас в работе?",
		IncludeIntake: false,
		Force:         true,
	})
	if err != nil {
		t.Fatalf("Wake(direct fast chat): %v", err)
	}
	if resp.Turn.Status != coordinator.TurnStatusCompleted {
		t.Fatalf("Turn.Status = %q, want completed", resp.Turn.Status)
	}
	if resp.Turn.TurnSummary != "Очередь чиста: в работе VRN-1298 R2." {
		t.Fatalf("Turn.TurnSummary = %q", resp.Turn.TurnSummary)
	}
	if resp.Session.ID != sess.ID || resp.Session.CliSessionID != "main-direct-cli-sess" {
		t.Fatalf("direct fast chat mutated session: %+v", resp.Session)
	}
	if len(cliExec.snapshotReqs()) != 0 {
		t.Fatalf("expected 0 CLI calls, got %d", len(cliExec.snapshotReqs()))
	}

	// Verify OnDelta events were recorded and replayed via HandleCoordinatorChiefStream SSE.
	streamCtx, cancelStream := context.WithTimeout(t.Context(), 80*time.Millisecond)
	defer cancelStream()
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/coordinator/chief/stream?turn_id=%d", resp.Turn.ID), nil).WithContext(streamCtx)
	f.app.coordination().HandleCoordinatorChiefStream(rec, httpReq)
	sseBody := rec.Body.String()
	if !strings.Contains(sseBody, `"type":"text_delta"`) || !strings.Contains(sseBody, "Очередь чиста: в работе VRN-1298 R2.") {
		t.Fatalf("missing streamed text_delta event in SSE replay: %s", sseBody)
	}
	if !strings.Contains(sseBody, `"type":"turn_end"`) || !strings.Contains(sseBody, `"status":"completed"`) {
		t.Fatalf("missing turn_end completed event in SSE replay: %s", sseBody)
	}

	var telTokensIn, telTokensOut int64
	if err := f.app.db.QueryRow(t.Context(),
		`SELECT tokens_in, tokens_out FROM ctx_next.run_telemetry WHERE actor_kind = 'chief' AND runner_profile = 'direct-openai/gpt-4.1-mini' AND status = 'completed'`,
	).Scan(&telTokensIn, &telTokensOut); err != nil {
		t.Fatalf("query direct fast chat telemetry: %v", err)
	}
	if telTokensIn != 140 || telTokensOut != 28 {
		t.Fatalf("telemetry tokens = (%d, %d), want (140, 28)", telTokensIn, telTokensOut)
	}
}

func TestChiefFastChatDirectFallsBackToCLIOnProviderError(t *testing.T) {
	f := newChiefFixture(t)
	_ = seedFastChatSessionWithTurn(t, f, "main-fallback-cli-sess")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "upstream overloaded", http.StatusTooManyRequests)
	}))
	defer srv.Close()

	cliExec := &stubChiefExecutor{fn: func(_ context.Context, _ coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		return coordinator.ChiefExecResult{
			Output: "Ответ через CLI fallback: всё под контролем.",
		}, nil
	}}
	f.app.coordination().SetCoordinatorChiefExecutor(cliExec)

	eng := f.app.coordination().ChiefEngine()
	if err := eng.SetDirectFastChatLLMConfig(coordinator.LLMClientConfig{
		Provider:          coordinator.LLMProviderAnthropic,
		APIKey:            "sk-ant-fallback-test",
		Model:             "claude-haiku-4-5",
		BaseURL:           srv.URL,
		AllowInsecureHTTP: true,
		RequestTimeout:    5 * time.Second,
	}); err != nil {
		t.Fatalf("SetDirectFastChatLLMConfig: %v", err)
	}
	defer eng.SetDirectFastChatLLMClient("", nil)

	resp, err := eng.Wake(t.Context(), coordination.CoordinatorChiefWakeRequest{
		Instruction: "что со сменой?",
	})
	if err != nil {
		t.Fatalf("Wake(fallback to CLI): %v", err)
	}
	if resp.Turn.Status != coordinator.TurnStatusCompleted || resp.Turn.TurnSummary != "Ответ через CLI fallback: всё под контролем." {
		t.Fatalf("unexpected fallback turn: %+v", resp.Turn)
	}
	if len(cliExec.snapshotReqs()) != 1 {
		t.Fatalf("expected 1 CLI fallback call, got %d", len(cliExec.snapshotReqs()))
	}

	// Ensure the failed direct attempt was finalized (zero stuck running turns).
	var runningCount int
	if err := f.app.db.QueryRow(t.Context(), `SELECT COUNT(*) FROM ctx_next.coordinator_turn WHERE status = 'running'`).Scan(&runningCount); err != nil {
		t.Fatalf("query running turns: %v", err)
	}
	if runningCount != 0 {
		t.Fatalf("found %d stuck running turns after direct fallback", runningCount)
	}
}

func TestChiefFastChatDirectConfigLookupAndCancel(t *testing.T) {
	t.Run("lookup matches chief profile preference", func(t *testing.T) {
		env := map[string]string{
			"ANTHROPIC_API_KEY": "sk-ant-1",
			"OPENAI_API_KEY":    "sk-oai-1",
			"GEMINI_API_KEY":    "AIza-gem-1",
		}
		lookup := func(k string) (string, bool) {
			v, ok := env[k]
			return v, ok
		}
		for _, tc := range []struct {
			profile string
			want    coordinator.LLMProvider
		}{
			{"claude-sonnet", coordinator.LLMProviderAnthropic},
			{"codex-fast", coordinator.LLMProviderOpenAI},
			{"agy-medium", coordinator.LLMProviderGemini},
			{"", coordinator.LLMProviderAnthropic},
		} {
			cfg, ok := coordination.ResolveDirectFastChatConfigFromLookup(lookup, tc.profile)
			if !ok || cfg.Provider != tc.want || cfg.APIKey == "" || cfg.Model == "" {
				t.Fatalf("lookup(%q) = (%+v, %v), want provider %q", tc.profile, cfg, ok, tc.want)
			}
		}
		if _, ok := coordination.ResolveDirectFastChatConfigFromLookup(func(string) (string, bool) { return "", false }, "agy"); ok {
			t.Fatal("expected ok=false when no API keys configured")
		}
	})

	t.Run("cancelled direct stream does not fall back to CLI", func(t *testing.T) {
		f := newChiefFixture(t)
		_ = seedFastChatSessionWithTurn(t, f, "main-cancel-cli-sess")
		cliExec := &stubChiefExecutor{fn: func(_ context.Context, _ coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
			t.Error("CLI executor must not run after explicit cancellation")
			return coordinator.ChiefExecResult{Output: "unexpected"}, nil
		}}
		f.app.coordination().SetCoordinatorChiefExecutor(cliExec)

		eng := f.app.coordination().ChiefEngine()
		eng.SetDirectFastChatLLMClient("direct-cancel", directFastChatClientFunc(func(ctx context.Context, _ coordinator.LLMRequest) (coordinator.LLMResponse, error) {
			<-ctx.Done()
			return coordinator.LLMResponse{}, ctx.Err()
		}))
		defer eng.SetDirectFastChatLLMClient("", nil)

		cancelCtx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := eng.Wake(cancelCtx, coordination.CoordinatorChiefWakeRequest{Instruction: "привет?"}); err == nil {
			t.Fatal("expected cancellation error")
		}
		if len(cliExec.snapshotReqs()) != 0 {
			t.Fatalf("expected 0 CLI fallback calls after cancel, got %d", len(cliExec.snapshotReqs()))
		}
	})
}

type directFastChatClientFunc func(ctx context.Context, req coordinator.LLMRequest) (coordinator.LLMResponse, error)

func (fn directFastChatClientFunc) Complete(ctx context.Context, req coordinator.LLMRequest) (coordinator.LLMResponse, error) {
	return fn(ctx, req)
}
