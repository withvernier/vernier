import { describe, expect, it } from "bun:test";
import {
  buildChiefStreamUrl,
  clearTurnCancelling,
  createInitialChiefStreamState,
  markTurnCancelling,
  parseChiefStreamEvent,
  reconcileSettledTurns,
  reduceChiefStreamState,
} from "@/features/coordinator/chief-stream-reducer";

describe("buildChiefStreamUrl and parseChiefStreamEvent", () => {
  it("builds stream URLs with optional turn_id and after_seq query params", () => {
    expect(buildChiefStreamUrl()).toBe("/api/coordinator/chief/stream");
    expect(buildChiefStreamUrl({ turnId: 0, afterSeq: -1 })).toBe("/api/coordinator/chief/stream");
    expect(buildChiefStreamUrl({ turnId: 42 })).toBe("/api/coordinator/chief/stream?turn_id=42");
    expect(buildChiefStreamUrl({ turnId: 42, afterSeq: 15 })).toBe(
      "/api/coordinator/chief/stream?turn_id=42&after_seq=15",
    );
  });

  it("parses valid events with fallbackType and rejects malformed or unknown inputs", () => {
    expect(
      parseChiefStreamEvent(
        JSON.stringify({ seq: 3, turn_id: 9, kind: "tool_start", tool_name: "grep", summary: "Search" }),
        "step",
      ),
    ).toEqual({
      type: "step",
      seq: 3,
      turn_id: 9,
      session_id: undefined,
      profile_id: undefined,
      kind: "tool_start",
      tool_name: "grep",
      summary: "Search",
      delta: undefined,
      is_error: undefined,
      input_tokens: undefined,
      output_tokens: undefined,
      model: undefined,
      status: undefined,
      turn_summary: undefined,
      error_message: undefined,
      ts: undefined,
    });

    // Invalid step kind is sanitized to undefined
    const badKind = parseChiefStreamEvent(JSON.stringify({ type: "step", kind: "bogus" }));
    expect(badKind?.type).toBe("step");
    expect(badKind?.kind).toBeUndefined();

    expect(parseChiefStreamEvent("")).toBeNull();
    expect(parseChiefStreamEvent(null)).toBeNull();
    expect(parseChiefStreamEvent("{invalid")).toBeNull();
    expect(parseChiefStreamEvent(JSON.stringify({ type: "unknown_event" }))).toBeNull();
  });
});

describe("reduceChiefStreamState", () => {
  it("deduplicates out-of-order and repeated seq events per turn", () => {
    let state = createInitialChiefStreamState();
    state = reduceChiefStreamState(
      state,
      { type: "turn_start", turn_id: 10, seq: 1, session_id: 2, profile_id: "codex" },
      1000,
    );
    state = reduceChiefStreamState(
      state,
      { type: "text_delta", turn_id: 10, seq: 3, delta: "Hello" },
      1010,
    );
    // Duplicate seq=3 and stale seq=2 must be ignored
    const afterDup = reduceChiefStreamState(
      state,
      { type: "text_delta", turn_id: 10, seq: 3, delta: " DUP" },
      1020,
    );
    const afterStale = reduceChiefStreamState(
      afterDup,
      { type: "text_delta", turn_id: 10, seq: 2, delta: " STALE" },
      1030,
    );
    expect(afterDup).toBe(state);
    expect(afterStale).toBe(state);

    // Next monotonic seq=4 appends normally
    state = reduceChiefStreamState(
      afterStale,
      { type: "text_delta", turn_id: 10, seq: 4, delta: " world" },
      1040,
    );
    expect(state.turns[10].streamedText).toBe("Hello world");
    expect(state.lastSeqByTurn[10]).toBe(4);
  });

  it("handles reconnect replay snapshots without duplicating thinking or streamed text", () => {
    let state = createInitialChiefStreamState();
    state = reduceChiefStreamState(state, { type: "turn_start", turn_id: 7, seq: 1 }, 2000);
    state = reduceChiefStreamState(
      state,
      { type: "step", kind: "thinking", turn_id: 7, seq: 2, delta: "Analyzing " },
      2010,
    );
    // Reconnect on an existing turn enables replayingTurnId
    state = reduceChiefStreamState(state, { type: "connected", turn_id: 7 }, 2020);
    expect(state.connected).toBe(true);
    expect(state.replayingTurnId).toBe(7);

    // Replay snapshot starting with existing prefix replaces instead of doubling
    state = reduceChiefStreamState(
      state,
      { type: "step", kind: "thinking", turn_id: 7, seq: 3, delta: "Analyzing queue" },
      2030,
    );
    expect(state.turns[7].steps[0].rawText).toBe("Analyzing queue");
    expect(state.replayingTurnId).toBeNull();

    // Same snapshot dedup for text_delta on another reconnect
    state = reduceChiefStreamState(
      state,
      { type: "text_delta", turn_id: 7, seq: 4, delta: "Plan:" },
      2040,
    );
    state = reduceChiefStreamState(state, { type: "connected", turn_id: 7 }, 2050);
    expect(state.replayingTurnId).toBe(7);
    state = reduceChiefStreamState(
      state,
      { type: "text_delta", turn_id: 7, seq: 5, delta: "Plan: run checks" },
      2060,
    );
    expect(state.turns[7].streamedText).toBe("Plan: run checks");
    expect(state.replayingTurnId).toBeNull();
  });

  it("tracks thinking, tool_start/tool_end, progress, cards_generating, usage, and turn_end transitions", () => {
    let state = createInitialChiefStreamState();
    state = reduceChiefStreamState(
      state,
      { type: "turn_start", turn_id: 20, seq: 1, ts: "2026-12-20T10:00:00Z" },
      3000,
    );
    state = reduceChiefStreamState(
      state,
      { type: "step", kind: "thinking", turn_id: 20, seq: 2, delta: "Checking state", ts: "2026-12-20T10:00:01Z" },
      3001,
    );
    expect(state.turns[20].phase).toBe("thinking");

    // tool_start closes running thinking step and enters tools phase
    state = reduceChiefStreamState(
      state,
      { type: "step", kind: "tool_start", turn_id: 20, seq: 3, tool_name: "git_status", summary: "Inspect tree", ts: "2026-12-20T10:00:02Z" },
      3002,
    );
    expect(state.turns[20].phase).toBe("tools");
    expect(state.turns[20].steps[0].status).toBe("done");
    expect(state.turns[20].steps[1].status).toBe("running");

    // tool_end matches running tool and returns to thinking
    state = reduceChiefStreamState(
      state,
      { type: "step", kind: "tool_end", turn_id: 20, seq: 4, tool_name: "git_status", summary: "Clean tree", ts: "2026-12-20T10:00:03Z" },
      3003,
    );
    expect(state.turns[20].steps[1].status).toBe("done");
    expect(state.turns[20].steps[1].summary).toBe("Clean tree");
    expect(state.turns[20].phase).toBe("thinking");

    // Unmatched tool_end with is_error appends error tool step
    state = reduceChiefStreamState(
      state,
      { type: "step", kind: "tool_end", turn_id: 20, seq: 5, tool_name: "lint", summary: "exit 1", is_error: true },
      3004,
    );
    expect(state.turns[20].steps[2].status).toBe("error");

    // Progress step and cards_generating
    state = reduceChiefStreamState(
      state,
      { type: "step", kind: "progress", turn_id: 20, seq: 6, summary: "Prepared 2 actions" },
      3005,
    );
    state = reduceChiefStreamState(
      state,
      { type: "step", kind: "cards_generating", turn_id: 20, seq: 7, summary: "Drafting cards" },
      3006,
    );
    expect(state.turns[20].phase).toBe("cards_generating");

    // Usage updates incrementally
    state = reduceChiefStreamState(
      state,
      { type: "usage", turn_id: 20, seq: 8, input_tokens: 1200, output_tokens: 300, model: "gpt-5" },
      3007,
    );
    expect(state.turns[20].usage).toEqual({ inputTokens: 1200, outputTokens: 300, model: "gpt-5" });

    // turn_end finalizes running steps, sets summary, clears activeTurnId
    state = reduceChiefStreamState(
      state,
      {
        type: "turn_end",
        turn_id: 20,
        seq: 9,
        status: "completed",
        turn_summary: "All tasks evaluated.",
        ts: "2026-12-20T10:00:10Z",
      },
      3010,
    );
    expect(state.activeTurnId).toBeNull();
    expect(state.turns[20].phase).toBe("done");
    expect(state.turns[20].status).toBe("completed");
    expect(state.turns[20].streamedText).toBe("All tasks evaluated.");
    expect(state.turns[20].steps.every((s) => s.status !== "running")).toBe(true);
  });

  it("supports cancelling phase preservation and reconciles settled turns from poll snapshots", () => {
    let state = createInitialChiefStreamState();
    state = reduceChiefStreamState(state, { type: "turn_start", turn_id: 30, seq: 1 }, 4000);
    state = reduceChiefStreamState(
      state,
      { type: "step", kind: "thinking", turn_id: 30, seq: 2, delta: "Working" },
      4001,
    );

    // Mark cancelling via activeTurnId fallback (turnId = 0)
    state = markTurnCancelling(state, 0);
    expect(state.turns[30].phase).toBe("cancelling");

    // Subsequent text_delta keeps cancelling phase until turn_end
    state = reduceChiefStreamState(
      state,
      { type: "text_delta", turn_id: 30, seq: 3, delta: "partial" },
      4002,
    );
    expect(state.turns[30].phase).toBe("cancelling");

    // Reconcile settled turns closes running turn and ignores running/unknown entries
    const same = reconcileSettledTurns(state, [
      { id: 30, status: "running" },
      { id: 999, status: "completed" },
    ]);
    expect(same).toBe(state);

    const settled = reconcileSettledTurns(state, [{ id: 30, status: "canceled" }]);
    expect(settled.activeTurnId).toBeNull();
    expect(settled.turns[30].phase).toBe("done");
    expect(settled.turns[30].status).toBe("cancelled");
    expect(settled.turns[30].steps.every((s) => s.status === "done")).toBe(true);

    // markTurnCancelling on an already done turn is a no-op
    expect(markTurnCancelling(settled, 30)).toBe(settled);
  });

  it("ignores events without a valid turn_id when no active turn exists", () => {
    const initial = createInitialChiefStreamState();
    expect(reduceChiefStreamState(initial, { type: "text_delta", delta: "orphan" })).toBe(initial);
  });

  it("clearTurnCancelling restores the active phase across all branches and is a no-op when not cancelling", () => {
    // 1. thinking fallback (no running cards_generating/tool, no streamedText)
    let thinkingState = createInitialChiefStreamState();
    thinkingState = reduceChiefStreamState(
      thinkingState,
      { type: "turn_start", turn_id: 40, seq: 1 },
      5000,
    );
    // No-op when not cancelling
    expect(clearTurnCancelling(thinkingState, 40)).toBe(thinkingState);
    expect(clearTurnCancelling(thinkingState, 999)).toBe(thinkingState);
    expect(clearTurnCancelling(createInitialChiefStreamState(), 0)).toEqual(
      createInitialChiefStreamState(),
    );

    const cancellingThinking = markTurnCancelling(thinkingState, 40);
    expect(cancellingThinking.turns[40].phase).toBe("cancelling");
    // Supports activeTurnId fallback via turnId = 0
    const restoredThinking = clearTurnCancelling(cancellingThinking, 0);
    expect(restoredThinking.turns[40].phase).toBe("thinking");

    // 2. streaming fallback (streamedText present, no running tools/cards_generating)
    let streamingState = reduceChiefStreamState(
      thinkingState,
      { type: "text_delta", turn_id: 40, seq: 2, delta: "Partial answer" },
      5001,
    );
    streamingState = markTurnCancelling(streamingState, 40);
    expect(streamingState.turns[40].phase).toBe("cancelling");
    expect(clearTurnCancelling(streamingState, 40).turns[40].phase).toBe("streaming");

    // 3. tools phase takes priority over streamedText when a tool step is running
    let toolsState = reduceChiefStreamState(
      streamingState,
      { type: "step", kind: "tool_start", turn_id: 40, seq: 3, tool_name: "vrn_check", summary: "run" },
      5002,
    );
    expect(toolsState.turns[40].phase).toBe("cancelling");
    expect(clearTurnCancelling(toolsState, 40).turns[40].phase).toBe("tools");

    // 4. cards_generating takes priority over running tool and streamedText
    const cardsState = reduceChiefStreamState(
      toolsState,
      { type: "step", kind: "cards_generating", turn_id: 40, seq: 4, summary: "Drafting cards" },
      5003,
    );
    expect(cardsState.turns[40].phase).toBe("cancelling");
    expect(clearTurnCancelling(cardsState, 40).turns[40].phase).toBe("cards_generating");

    // 5. done turn is a no-op
    const doneState = reduceChiefStreamState(
      cardsState,
      { type: "turn_end", turn_id: 40, seq: 5, status: "completed" },
      5004,
    );
    expect(clearTurnCancelling(doneState, 40)).toBe(doneState);
  });
});
